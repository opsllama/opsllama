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
	"os"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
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
	// OTelEndpoint is the OTLP gRPC endpoint (e.g. "localhost:4317").
	// If empty, OTel exporters are replaced with no-op providers.
	OTelEndpoint string
	// Insecure disables TLS for the OTLP gRPC connection.
	// Set true for local/dev collectors; leave false (default) for production.
	Insecure bool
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

	tp, traceShutdown := buildTracerProvider(ctx, cfg.OTelEndpoint, cfg.Insecure, res, logger)
	mp, metricShutdown := buildMeterProvider(ctx, cfg.OTelEndpoint, cfg.Insecure, res, logger)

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

// buildTracerProvider creates an OTLP gRPC trace exporter and wires it into
// a TracerProvider. On exporter failure, falls back to the global TracerProvider
// so the rest of the run still gets a valid tracer.
func buildTracerProvider(
	ctx context.Context, endpoint string, insecure bool, res *resource.Resource, logger *slog.Logger,
) (trace.TracerProvider, []func(context.Context) error) {
	opts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(endpoint)}
	if insecure {
		opts = append(opts, otlptracegrpc.WithInsecure())
	}
	exp, err := otlptracegrpc.New(ctx, opts...)
	if err != nil {
		logger.Warn("otel: failed to create trace exporter; traces disabled", "error", err)
		return otel.GetTracerProvider(), nil
	}
	sdkTP := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	otel.SetTracerProvider(sdkTP)
	return sdkTP, []func(context.Context) error{sdkTP.Shutdown}
}

// buildMeterProvider mirrors buildTracerProvider for metrics.
func buildMeterProvider(
	ctx context.Context, endpoint string, insecure bool, res *resource.Resource, logger *slog.Logger,
) (metric.MeterProvider, []func(context.Context) error) {
	opts := []otlpmetricgrpc.Option{otlpmetricgrpc.WithEndpoint(endpoint)}
	if insecure {
		opts = append(opts, otlpmetricgrpc.WithInsecure())
	}
	exp, err := otlpmetricgrpc.New(ctx, opts...)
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
