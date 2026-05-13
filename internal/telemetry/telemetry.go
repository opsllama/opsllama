// Copyright 2026 Thiago Gonzaga
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package telemetry initialises the slog handler stack and OpenTelemetry
// providers for a run. All setup errors are logged once and never abort the
// main process — a degraded run with no telemetry is strictly better than a
// run that fails to start.
package telemetry

import (
	"context"
	"log/slog"
	"math"
	"os"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/devops-thiago/opsllama/internal/build"
)

// Config controls telemetry initialisation.
type Config struct {
	// ServiceName is the OTel service.name resource attribute.
	ServiceName string
	// ServiceVersion is the OTel service.version attribute.
	ServiceVersion string
	// LogFormat is "json" (default) or "text".
	LogFormat string
	// OTelEndpoint is the OTLP endpoint (e.g. "localhost:4317" for gRPC or
	// "localhost:4318" for http/protobuf). If empty, OTel exporters are
	// replaced with no-op providers.
	OTelEndpoint string
	// Insecure disables TLS for the OTLP connection.
	// Set true for local/dev collectors; leave false (default) for production.
	Insecure bool
	// Protocol selects the OTLP wire protocol: "grpc" (default) or "http/protobuf".
	Protocol string
	// Headers are additional key/value pairs sent with every OTLP request,
	// useful for vendor API keys (e.g. Honeycomb, Grafana Cloud).
	Headers map[string]string
	// SampleRatio is the fraction of traces to sample.
	// nil → default (1.0, always sample).
	// Non-nil values are clamped to [0, 1] by withDefaults:
	//   NaN / +Inf / > 1  → 1.0 (always sample)
	//   -Inf / < 0        → 0.0 (never sample)
	SampleRatio *float64
}

// Providers holds the initialised telemetry providers.
type Providers struct {
	Logger   *slog.Logger
	Tracer   trace.Tracer
	Meter    metric.Meter
	Shutdown func(ctx context.Context)
}

// Setup initialises the slog handler and, if OTelEndpoint is non-empty,
// the OTel SDK providers. It never returns an error; failures are logged
// to stderr and a noop provider is substituted.
func Setup(ctx context.Context, cfg Config) Providers {
	cfg = cfg.withDefaults()
	logger := newLogger(cfg.LogFormat)
	res := buildResource(ctx, cfg, logger)

	if cfg.OTelEndpoint == "" {
		return noopProviders(cfg.ServiceName, logger)
	}

	if cfg.Protocol != "grpc" && cfg.Protocol != "http/protobuf" {
		logger.Warn("otel: unknown protocol; falling back to grpc", "protocol", cfg.Protocol)
		cfg.Protocol = "grpc"
	}

	tp, traceShutdown := buildTracerProvider(ctx, cfg, res, logger)
	mp, metricShutdown := buildMeterProvider(ctx, cfg, res, logger)

	shutdowns := append([]func(context.Context) error{}, traceShutdown...)
	shutdowns = append(shutdowns, metricShutdown...)

	return Providers{
		Logger:   logger,
		Tracer:   tp.Tracer(cfg.ServiceName),
		Meter:    mp.Meter(cfg.ServiceName),
		Shutdown: makeShutdown(shutdowns, logger),
	}
}

// withDefaults fills empty fields with sensible defaults so call sites can
// pass a partial Config.
func (c Config) withDefaults() Config {
	if c.ServiceName == "" {
		c.ServiceName = "opsllama"
	}
	if c.ServiceVersion == "" {
		c.ServiceVersion = build.Version
	}
	if c.Protocol == "" {
		c.Protocol = "grpc"
	}
	// nil = unset → default to 1.0 (always sample).
	if c.SampleRatio == nil {
		one := 1.0
		c.SampleRatio = &one
	}
	// Clamp non-finite and out-of-range values to the nearest bound in [0, 1]:
	//   NaN or +Inf → 1.0 (upper bound / always sample)
	//   -Inf or < 0 → 0.0 (lower bound / never sample)
	//   > 1         → 1.0
	r := *c.SampleRatio
	switch {
	case math.IsNaN(r) || math.IsInf(r, 1) || r > 1:
		r = 1.0
	case math.IsInf(r, -1) || r < 0:
		r = 0.0
	}
	c.SampleRatio = &r
	return c
}

// newLogger creates the slog logger and installs it as the default handler.
func newLogger(format string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	var handler slog.Handler
	if format == "text" {
		handler = slog.NewTextHandler(os.Stderr, opts)
	} else {
		handler = slog.NewJSONHandler(os.Stderr, opts)
	}
	logger := slog.New(handler)
	slog.SetDefault(logger)
	return logger
}

// buildResource returns an OTel resource describing this service. Falls back
// to the default resource if attribute construction fails.
func buildResource(ctx context.Context, cfg Config, logger *slog.Logger) *resource.Resource {
	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName(cfg.ServiceName),
			semconv.ServiceVersion(cfg.ServiceVersion),
		),
	)
	if err != nil {
		logger.Warn("otel: failed to build resource; using default", "error", err)
		return resource.Default()
	}
	return res
}

// noopProviders returns Providers wired to global no-op tracers/meters,
// used when OTelEndpoint is empty.
func noopProviders(serviceName string, logger *slog.Logger) Providers {
	return Providers{
		Logger: logger,
		Tracer: otel.GetTracerProvider().Tracer(serviceName),
		Meter:  otel.GetMeterProvider().Meter(serviceName),
		Shutdown: func(_ context.Context) {
			// No-op: no exporters were started, so there is nothing to flush.
		},
	}
}

// buildTracerProvider creates an OTLP trace exporter (gRPC or HTTP/protobuf)
// and wires it into a TracerProvider. On exporter failure, falls back to the
// global TracerProvider so the rest of the run still gets a valid tracer.
func buildTracerProvider(
	ctx context.Context, cfg Config, res *resource.Resource, logger *slog.Logger,
) (trace.TracerProvider, []func(context.Context) error) {
	var (
		exp sdktrace.SpanExporter
		err error
	)
	if cfg.Protocol == "http/protobuf" {
		opts := []otlptracehttp.Option{otlptracehttp.WithEndpoint(cfg.OTelEndpoint)}
		if cfg.Insecure {
			opts = append(opts, otlptracehttp.WithInsecure())
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlptracehttp.WithHeaders(cfg.Headers))
		}
		exp, err = otlptracehttp.New(ctx, opts...)
	} else {
		opts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(cfg.OTelEndpoint)}
		if cfg.Insecure {
			opts = append(opts, otlptracegrpc.WithInsecure())
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlptracegrpc.WithHeaders(cfg.Headers))
		}
		exp, err = otlptracegrpc.New(ctx, opts...)
	}
	if err != nil {
		logger.Warn("otel: failed to create trace exporter; traces disabled", "error", err)
		return otel.GetTracerProvider(), nil
	}
	sampler := sdktrace.ParentBased(sdktrace.TraceIDRatioBased(*cfg.SampleRatio))
	sdkTP := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sampler),
	)
	otel.SetTracerProvider(sdkTP)
	return sdkTP, []func(context.Context) error{sdkTP.Shutdown}
}

// buildMeterProvider mirrors buildTracerProvider for metrics.
func buildMeterProvider(
	ctx context.Context, cfg Config, res *resource.Resource, logger *slog.Logger,
) (metric.MeterProvider, []func(context.Context) error) {
	var (
		exp sdkmetric.Exporter
		err error
	)
	if cfg.Protocol == "http/protobuf" {
		opts := []otlpmetrichttp.Option{otlpmetrichttp.WithEndpoint(cfg.OTelEndpoint)}
		if cfg.Insecure {
			opts = append(opts, otlpmetrichttp.WithInsecure())
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlpmetrichttp.WithHeaders(cfg.Headers))
		}
		exp, err = otlpmetrichttp.New(ctx, opts...)
	} else {
		opts := []otlpmetricgrpc.Option{otlpmetricgrpc.WithEndpoint(cfg.OTelEndpoint)}
		if cfg.Insecure {
			opts = append(opts, otlpmetricgrpc.WithInsecure())
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlpmetricgrpc.WithHeaders(cfg.Headers))
		}
		exp, err = otlpmetricgrpc.New(ctx, opts...)
	}
	if err != nil {
		logger.Warn("otel: failed to create metric exporter; metrics disabled", "error", err)
		return otel.GetMeterProvider(), nil
	}
	sdkMP := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp)),
		sdkmetric.WithResource(res),
	)
	otel.SetMeterProvider(sdkMP)
	return sdkMP, []func(context.Context) error{sdkMP.Shutdown}
}

// ParseHeaders splits a "key1=val1,key2=val2" string into a map. Malformed
// pairs (missing "=") are silently skipped. An empty input returns nil.
func ParseHeaders(raw string) map[string]string {
	if raw == "" {
		return nil
	}
	out := make(map[string]string)
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		k, v, ok := strings.Cut(pair, "=")
		if !ok || strings.TrimSpace(k) == "" {
			continue
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// makeShutdown returns a function that flushes every registered shutdown,
// logging (but not aborting on) failures.
func makeShutdown(shutdowns []func(context.Context) error, logger *slog.Logger) func(context.Context) {
	return func(ctx context.Context) {
		for _, fn := range shutdowns {
			if err := fn(ctx); err != nil {
				logger.Warn("otel: shutdown error", "error", err)
			}
		}
	}
}
