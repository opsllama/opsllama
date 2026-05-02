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

	"github.com/thiago-gonzaga/sre-agent/internal/build"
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
	if cfg.ServiceName == "" {
		cfg.ServiceName = "sre-agent"
	}
	if cfg.ServiceVersion == "" {
		cfg.ServiceVersion = build.Version
	}

	// ── slog ──────────────────────────────────────────────────────────────────
	var handler slog.Handler
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	if cfg.LogFormat == "text" {
		handler = slog.NewTextHandler(os.Stderr, opts)
	} else {
		handler = slog.NewJSONHandler(os.Stderr, opts)
	}
	logger := slog.New(handler)
	slog.SetDefault(logger)

	// ── OTel resource ─────────────────────────────────────────────────────────
	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName(cfg.ServiceName),
			semconv.ServiceVersion(cfg.ServiceVersion),
		),
	)
	if err != nil {
		logger.Warn("otel: failed to build resource; using default", "error", err)
		res = resource.Default()
	}

	if cfg.OTelEndpoint == "" {
		// No-op providers — metrics/traces are silently discarded.
		return Providers{
			Logger:   logger,
			Tracer:   otel.GetTracerProvider().Tracer(cfg.ServiceName),
			Meter:    otel.GetMeterProvider().Meter(cfg.ServiceName),
			Shutdown: func(_ context.Context) {},
		}
	}

	// ── Trace exporter ────────────────────────────────────────────────────────
	var shutdowns []func(context.Context) error

	traceExp, traceErr := otlptracegrpc.New(ctx,
		otlptracegrpc.WithEndpoint(cfg.OTelEndpoint),
		otlptracegrpc.WithInsecure(),
	)
	if traceErr != nil {
		logger.Warn("otel: failed to create trace exporter; traces disabled", "error", traceErr)
	}

	var tp trace.TracerProvider
	if traceExp != nil {
		sdkTP := sdktrace.NewTracerProvider(
			sdktrace.WithBatcher(traceExp),
			sdktrace.WithResource(res),
			sdktrace.WithSampler(sdktrace.AlwaysSample()),
		)
		otel.SetTracerProvider(sdkTP)
		tp = sdkTP
		shutdowns = append(shutdowns, sdkTP.Shutdown)
	} else {
		tp = otel.GetTracerProvider()
	}

	// ── Metric exporter ───────────────────────────────────────────────────────
	metricExp, metricErr := otlpmetricgrpc.New(ctx,
		otlpmetricgrpc.WithEndpoint(cfg.OTelEndpoint),
		otlpmetricgrpc.WithInsecure(),
	)
	if metricErr != nil {
		logger.Warn("otel: failed to create metric exporter; metrics disabled", "error", metricErr)
	}

	var mp metric.MeterProvider
	if metricExp != nil {
		sdkMP := sdkmetric.NewMeterProvider(
			sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExp)),
			sdkmetric.WithResource(res),
		)
		otel.SetMeterProvider(sdkMP)
		mp = sdkMP
		shutdowns = append(shutdowns, sdkMP.Shutdown)
	} else {
		mp = otel.GetMeterProvider()
	}

	shutdown := func(ctx context.Context) {
		for _, fn := range shutdowns {
			if err := fn(ctx); err != nil {
				logger.Warn("otel: shutdown error", "error", err)
			}
		}
	}

	return Providers{
		Logger:   logger,
		Tracer:   tp.Tracer(cfg.ServiceName),
		Meter:    mp.Meter(cfg.ServiceName),
		Shutdown: shutdown,
	}
}
