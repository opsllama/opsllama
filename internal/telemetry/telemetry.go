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

// Package telemetry initialises structured logging, OpenTelemetry tracing, and metrics.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"strings"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/devops-thiago/opsllama/internal/build"
)

// Config controls telemetry initialisation.
type Config struct {
	ServiceName    string
	ServiceVersion string
	LogFormat      string
	LogLevel       string
	LogFile        string
	OTelEndpoint   string
	Insecure       bool
	Protocol       string
	Headers        map[string]string
	SampleRatio    *float64
}

// Providers holds the initialised telemetry providers.
type Providers struct {
	Logger   *slog.Logger
	Tracer   trace.Tracer
	Meter    metric.Meter
	Shutdown func(ctx context.Context)
}

// Setup initialises the slog handler and, if OTelEndpoint is non-empty, the OTel SDK providers.
// It never returns an error; failures are logged to stderr and a noop provider is substituted.
func Setup(ctx context.Context, cfg Config) Providers {
	cfg = cfg.withDefaults()
	logger, logCleanup := newLogger(cfg)
	res := buildResource(ctx, cfg, logger)

	if cfg.OTelEndpoint == "" {
		p := noopProviders(cfg.ServiceName, logger)
		origShutdown := p.Shutdown
		p.Shutdown = func(ctx context.Context) {
			defer logCleanup()
			origShutdown(ctx)
		}
		return p
	}

	if cfg.Protocol != "grpc" && cfg.Protocol != "http/protobuf" {
		logger.Warn("otel: unknown protocol; falling back to grpc", "protocol", cfg.Protocol)
		cfg.Protocol = "grpc"
	}

	lp, logShutdown := buildLogProvider(ctx, cfg, res, logger)
	if lp != nil {
		bridged := fanoutHandler{hs: []slog.Handler{
			logger.Handler(),
			otelslog.NewHandler(cfg.ServiceName, otelslog.WithLoggerProvider(lp)),
		}}
		logger = slog.New(bridged)
		slog.SetDefault(logger)
	}

	tp, traceShutdown := buildTracerProvider(ctx, cfg, res, logger)
	mp, metricShutdown := buildMeterProvider(ctx, cfg, res, logger)

	shutdowns := append([]func(context.Context) error{}, logShutdown...)
	shutdowns = append(shutdowns, traceShutdown...)
	shutdowns = append(shutdowns, metricShutdown...)

	return Providers{
		Logger: logger,
		Tracer: tp.Tracer(cfg.ServiceName),
		Meter:  mp.Meter(cfg.ServiceName),
		Shutdown: func(ctx context.Context) {
			defer logCleanup()
			makeShutdown(shutdowns, logger)(ctx)
		},
	}
}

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
	if c.SampleRatio == nil {
		one := 1.0
		c.SampleRatio = &one
	}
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

func newLogger(cfg Config) (*slog.Logger, func()) {
	var lvl slog.Level
	var unknownLevel string
	switch strings.ToLower(cfg.LogLevel) {
	case "", "info":
		lvl = slog.LevelInfo
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
		unknownLevel = cfg.LogLevel
	}

	opts := &slog.HandlerOptions{Level: lvl}

	var w io.Writer = os.Stderr
	prev := slog.Default()
	cleanup := func() { slog.SetDefault(prev) }
	var fileOpenErr, chmodErr error
	if cfg.LogFile != "" {
		if fi, err := os.Lstat(cfg.LogFile); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				fileOpenErr = fmt.Errorf("log file path is a symlink; use a regular file path")
			} else if !fi.Mode().IsRegular() {
				fileOpenErr = fmt.Errorf("log file path is not a regular file")
			}
		}
		if fileOpenErr == nil {
			f, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err == nil {
				chmodErr = f.Chmod(0o600)
				w = io.MultiWriter(os.Stderr, f)
				cleanup = func() {
					slog.SetDefault(prev)
					_ = f.Close()
				}
			} else {
				fileOpenErr = err
			}
		}
	}

	var handler slog.Handler
	if strings.ToLower(cfg.LogFormat) == "text" {
		handler = slog.NewTextHandler(w, opts)
	} else {
		handler = slog.NewJSONHandler(w, opts)
	}
	logger := slog.New(handler)
	slog.SetDefault(logger)
	if fileOpenErr != nil {
		logger.Error("log-file: failed to open; logging to stderr only",
			"path", cfg.LogFile, "error", fileOpenErr)
	}
	if chmodErr != nil {
		logger.Warn("log-file: chmod 0600 failed; file may have broader permissions",
			"path", cfg.LogFile, "error", chmodErr)
	}
	if unknownLevel != "" {
		logger.Warn("log-level: unrecognized value; defaulting to info", "value", unknownLevel)
	}
	return logger, cleanup
}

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

func noopProviders(serviceName string, logger *slog.Logger) Providers {
	return Providers{
		Logger:   logger,
		Tracer:   otel.GetTracerProvider().Tracer(serviceName),
		Meter:    otel.GetMeterProvider().Meter(serviceName),
		Shutdown: func(_ context.Context) {},
	}
}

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
	otel.SetTextMapPropagator(propagation.TraceContext{})
	return sdkTP, []func(context.Context) error{sdkTP.Shutdown}
}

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

// buildLogProvider creates an OTLP log exporter and wires it into a LoggerProvider.
// On failure it returns nil so the caller falls back to local-only slog output.
func buildLogProvider(
	ctx context.Context, cfg Config, res *resource.Resource, logger *slog.Logger,
) (*sdklog.LoggerProvider, []func(context.Context) error) {
	var (
		exp sdklog.Exporter
		err error
	)
	if cfg.Protocol == "http/protobuf" {
		opts := []otlploghttp.Option{otlploghttp.WithEndpoint(cfg.OTelEndpoint)}
		if cfg.Insecure {
			opts = append(opts, otlploghttp.WithInsecure())
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlploghttp.WithHeaders(cfg.Headers))
		}
		exp, err = otlploghttp.New(ctx, opts...)
	} else {
		opts := []otlploggrpc.Option{otlploggrpc.WithEndpoint(cfg.OTelEndpoint)}
		if cfg.Insecure {
			opts = append(opts, otlploggrpc.WithInsecure())
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlploggrpc.WithHeaders(cfg.Headers))
		}
		exp, err = otlploggrpc.New(ctx, opts...)
	}
	if err != nil {
		logger.Warn("otel: failed to create log exporter; OTel logs disabled", "error", err)
		return nil, nil
	}
	sdkLP := sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(exp)),
		sdklog.WithResource(res),
	)
	return sdkLP, []func(context.Context) error{sdkLP.Shutdown}
}

// fanoutHandler forwards slog records to multiple handlers. It is used to
// write to both the local stderr handler and the OTel log bridge simultaneously.
type fanoutHandler struct{ hs []slog.Handler }

func (f fanoutHandler) Enabled(ctx context.Context, l slog.Level) bool {
	for _, h := range f.hs {
		if h.Enabled(ctx, l) {
			return true
		}
	}
	return false
}

func (f fanoutHandler) Handle(ctx context.Context, r slog.Record) error {
	var errs []error
	for _, h := range f.hs {
		if h.Enabled(ctx, r.Level) {
			if err := h.Handle(ctx, r); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func (f fanoutHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	hs := make([]slog.Handler, len(f.hs))
	for i, h := range f.hs {
		hs[i] = h.WithAttrs(attrs)
	}
	return fanoutHandler{hs: hs}
}

func (f fanoutHandler) WithGroup(name string) slog.Handler {
	hs := make([]slog.Handler, len(f.hs))
	for i, h := range f.hs {
		hs[i] = h.WithGroup(name)
	}
	return fanoutHandler{hs: hs}
}

func makeShutdown(shutdowns []func(context.Context) error, logger *slog.Logger) func(context.Context) {
	return func(ctx context.Context) {
		for _, fn := range shutdowns {
			if err := fn(ctx); err != nil {
				logger.Warn("otel: shutdown error", "error", err)
			}
		}
	}
}
