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
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/devops-thiago/opsllama/internal/build"
	"github.com/devops-thiago/opsllama/internal/httpproxy"
	"github.com/devops-thiago/opsllama/internal/sanitize"
)

const (
	protocolGRPC         = "grpc"
	protocolHTTPProtobuf = "http/protobuf"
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
	ProxyURL       string
	SampleRatio    *float64
	// Writer overrides the default stderr output for the local slog handler.
	// When LogFile is also set, Writer replaces stderr in the multi-writer
	// so output goes to Writer and the file. Intended for tests.
	Writer io.Writer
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
	logger, baseHandler, logCleanup := newLogger(cfg)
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

	if cfg.Protocol != protocolGRPC && cfg.Protocol != protocolHTTPProtobuf {
		logger.Warn("otel: unknown protocol; falling back to grpc", "protocol", cfg.Protocol)
		cfg.Protocol = protocolGRPC
	}

	lp, logShutdown := buildLogProvider(ctx, cfg, res, logger)
	if lp != nil {
		// Fan out from the unscrubbed base handler and apply scrubbingHandler
		// once at the outermost level, so each record is scrubbed exactly once
		// per sink. Using logger.Handler() here (already a scrubbingHandler from
		// newLogger) would scrub the local sink twice.
		bridged := fanoutHandler{
			primary:    []slog.Handler{baseHandler},
			bestEffort: []slog.Handler{otelslog.NewHandler(cfg.ServiceName, otelslog.WithLoggerProvider(lp))},
		}
		logger = slog.New(scrubbingHandler{next: bridged})
		slog.SetDefault(logger)
	}

	tp, traceShutdown := buildTracerProvider(ctx, cfg, res, logger)
	mp, metricShutdown := buildMeterProvider(ctx, cfg, res, logger)

	shutdowns := append([]func(context.Context) error{}, traceShutdown...)
	shutdowns = append(shutdowns, metricShutdown...)
	shutdowns = append(shutdowns, logShutdown...)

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
		c.Protocol = protocolGRPC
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

func parseLogLevel(raw string) (slog.Level, string) {
	switch strings.ToLower(raw) {
	case "", "info":
		return slog.LevelInfo, ""
	case "debug":
		return slog.LevelDebug, ""
	case "warn":
		return slog.LevelWarn, ""
	case "error":
		return slog.LevelError, ""
	default:
		return slog.LevelInfo, raw
	}
}

func buildSlogHandler(format string, w io.Writer, opts *slog.HandlerOptions) slog.Handler {
	if strings.ToLower(format) == "text" {
		return slog.NewTextHandler(w, opts)
	}
	return slog.NewJSONHandler(w, opts)
}

// chmodFile enforces the log file mode. It is a package-level indirection so
// tests can exercise the chmod-failure fallback path.
var chmodFile = (*os.File).Chmod

// openLogFileWriterFallback appends cfg.LogFile to base when set. Returns the combined writer,
// an updated cleanup func, and any non-fatal open/chmod errors for logging.
func openLogFileWriterFallback(cfg Config, base io.Writer, cleanup func()) (io.Writer, func(), error, error) {
	if cfg.LogFile == "" {
		return base, cleanup, nil, nil
	}
	var fileOpenErr error
	if fi, err := os.Lstat(cfg.LogFile); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			fileOpenErr = errors.New("log file path is a symlink; use a regular file path")
		} else if !fi.Mode().IsRegular() {
			fileOpenErr = errors.New("log file path is not a regular file")
		}
	}
	if fileOpenErr != nil {
		return base, cleanup, fileOpenErr, nil
	}
	f, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // G304: user-configured path, pre-validated if the file exists
	if err != nil {
		return base, cleanup, err, nil
	}
	if chmodErr := chmodFile(f, 0o600); chmodErr != nil {
		// Safe to discard Close error because we are returning the chmod initialization error.
		_ = f.Close()
		return base, cleanup, nil, chmodErr
	}
	newCleanup := func() {
		cleanup()
		// Safe to discard Close error on log file cleanup during application shutdown.
		_ = f.Close()
	}
	return io.MultiWriter(base, f), newCleanup, nil, nil
}

// newLogger builds the local slog logger and returns, in addition to the
// scrubbed logger and its cleanup func, the unscrubbed base handler. Setup uses
// the base handler when constructing the OTLP fan-out so that scrubbing is
// applied exactly once at the outer level rather than twice on the local sink.
func newLogger(cfg Config) (*slog.Logger, slog.Handler, func()) {
	lvl, unknownLevel := parseLogLevel(cfg.LogLevel)
	opts := &slog.HandlerOptions{Level: lvl}

	w := io.Writer(os.Stderr)
	if cfg.Writer != nil {
		w = cfg.Writer
	}
	prev := slog.Default()
	cleanup := func() { slog.SetDefault(prev) }

	var fileOpenErr, chmodErr error
	w, cleanup, fileOpenErr, chmodErr = openLogFileWriter(cfg, w, cleanup)

	baseHandler := buildSlogHandler(cfg.LogFormat, w, opts)
	logger := slog.New(scrubbingHandler{next: baseHandler})
	slog.SetDefault(logger)
	if fileOpenErr != nil {
		logger.Error("log-file: failed to open; logging to stderr only",
			"path", cfg.LogFile, "error", fileOpenErr)
	}
	if chmodErr != nil {
		logger.Error("log-file: chmod 0600 failed; logging to stderr only",
			"path", cfg.LogFile, "error", chmodErr)
	}
	if unknownLevel != "" {
		logger.Warn("log-level: unrecognized value; defaulting to info", "value", unknownLevel)
	}
	return logger, baseHandler, cleanup
}

func buildResource(ctx context.Context, cfg Config, logger *slog.Logger) *resource.Resource {
	res, err := resource.New(
		ctx,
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
		Logger: logger,
		Tracer: otel.GetTracerProvider().Tracer(serviceName),
		Meter:  otel.GetMeterProvider().Meter(serviceName),
		Shutdown: func(_ context.Context) {
			// No-op: no exporters were started, so there is nothing to flush.
		},
	}
}

func disabledTracerProvider() trace.TracerProvider {
	tp := nooptrace.NewTracerProvider()
	otel.SetTracerProvider(tp)
	return tp
}

func disabledMeterProvider() metric.MeterProvider {
	mp := noopmetric.NewMeterProvider()
	otel.SetMeterProvider(mp)
	return mp
}

func buildTracerProvider(
	ctx context.Context, cfg Config, res *resource.Resource, logger *slog.Logger,
) (trace.TracerProvider, []func(context.Context) error) {
	var (
		exp sdktrace.SpanExporter
		err error
	)
	if cfg.Protocol == protocolHTTPProtobuf {
		opts := []otlptracehttp.Option{otlptracehttp.WithEndpoint(cfg.OTelEndpoint)}
		if cfg.Insecure {
			opts = append(opts, otlptracehttp.WithInsecure())
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlptracehttp.WithHeaders(cfg.Headers))
		}
		opts, err = appendOTLPTraceHTTPProxy(opts, cfg.ProxyURL)
		if err != nil {
			logger.Warn("otel: invalid proxy URL; traces disabled", "error", err)
			return disabledTracerProvider(), nil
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
		if dialOpts, dialErr := grpcDialOptions(cfg.ProxyURL); dialErr != nil {
			logger.Warn("otel: invalid proxy URL; traces disabled", "error", dialErr)
			return disabledTracerProvider(), nil
		} else if len(dialOpts) > 0 {
			opts = append(opts, otlptracegrpc.WithDialOption(dialOpts...))
		}
		exp, err = otlptracegrpc.New(ctx, opts...)
	}
	if err != nil {
		logger.Warn("otel: failed to create trace exporter; traces disabled", "error", err)
		return disabledTracerProvider(), nil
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
	if cfg.Protocol == protocolHTTPProtobuf {
		opts := []otlpmetrichttp.Option{otlpmetrichttp.WithEndpoint(cfg.OTelEndpoint)}
		if cfg.Insecure {
			opts = append(opts, otlpmetrichttp.WithInsecure())
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlpmetrichttp.WithHeaders(cfg.Headers))
		}
		opts, err = appendOTLPMetricHTTPProxy(opts, cfg.ProxyURL)
		if err != nil {
			logger.Warn("otel: invalid proxy URL; metrics disabled", "error", err)
			return disabledMeterProvider(), nil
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
		if dialOpts, dialErr := grpcDialOptions(cfg.ProxyURL); dialErr != nil {
			logger.Warn("otel: invalid proxy URL; metrics disabled", "error", dialErr)
			return disabledMeterProvider(), nil
		} else if len(dialOpts) > 0 {
			opts = append(opts, otlpmetricgrpc.WithDialOption(dialOpts...))
		}
		exp, err = otlpmetricgrpc.New(ctx, opts...)
	}
	if err != nil {
		logger.Warn("otel: failed to create metric exporter; metrics disabled", "error", err)
		return disabledMeterProvider(), nil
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

func buildLogProvider(
	ctx context.Context, cfg Config, res *resource.Resource, logger *slog.Logger,
) (*sdklog.LoggerProvider, []func(context.Context) error) {
	var (
		exp sdklog.Exporter
		err error
	)
	if cfg.Protocol == protocolHTTPProtobuf {
		opts := []otlploghttp.Option{otlploghttp.WithEndpoint(cfg.OTelEndpoint)}
		if cfg.Insecure {
			opts = append(opts, otlploghttp.WithInsecure())
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlploghttp.WithHeaders(cfg.Headers))
		}
		opts, err = appendOTLPLogHTTPProxy(opts, cfg.ProxyURL)
		if err != nil {
			logger.Warn("otel: invalid proxy URL; OTel logs disabled", "error", err)
			return nil, nil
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
		if dialOpts, dialErr := grpcDialOptions(cfg.ProxyURL); dialErr != nil {
			logger.Warn("otel: invalid proxy URL; OTel logs disabled", "error", dialErr)
			return nil, nil
		} else if len(dialOpts) > 0 {
			opts = append(opts, otlploggrpc.WithDialOption(dialOpts...))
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

// fanoutHandler dispatches each record to a set of primary handlers (local
// stderr/file logging) and a set of best-effort handlers (downstream OTLP
// exporters). Only errors from primary handlers are propagated to the caller;
// best-effort handler errors are swallowed so that an unreachable OTLP exporter
// does not produce per-record stderr noise. The OTel SDK reports exporter
// failures through its own error handler, so they are not lost.
type fanoutHandler struct {
	primary    []slog.Handler
	bestEffort []slog.Handler
}

func (f fanoutHandler) Enabled(ctx context.Context, l slog.Level) bool {
	for _, h := range f.primary {
		if h.Enabled(ctx, l) {
			return true
		}
	}
	for _, h := range f.bestEffort {
		if h.Enabled(ctx, l) {
			return true
		}
	}
	return false
}

func (f fanoutHandler) Handle(ctx context.Context, r slog.Record) error {
	var first error
	for _, h := range f.primary {
		if !h.Enabled(ctx, r.Level) {
			continue
		}
		if err := h.Handle(ctx, r); err != nil && first == nil {
			first = err
		}
	}
	for _, h := range f.bestEffort {
		if !h.Enabled(ctx, r.Level) {
			continue
		}
		// Best-effort: ignore errors (e.g. unreachable OTLP exporter) to avoid
		// per-record stderr noise. Failures are surfaced by the OTel SDK itself.
		_ = h.Handle(ctx, r)
	}
	return first
}

func (f fanoutHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return fanoutHandler{
		primary:    withAttrs(f.primary, attrs),
		bestEffort: withAttrs(f.bestEffort, attrs),
	}
}

func (f fanoutHandler) WithGroup(name string) slog.Handler {
	return fanoutHandler{
		primary:    withGroup(f.primary, name),
		bestEffort: withGroup(f.bestEffort, name),
	}
}

func withAttrs(hs []slog.Handler, attrs []slog.Attr) []slog.Handler {
	out := make([]slog.Handler, len(hs))
	for i, h := range hs {
		out[i] = h.WithAttrs(attrs)
	}
	return out
}

func withGroup(hs []slog.Handler, name string) []slog.Handler {
	out := make([]slog.Handler, len(hs))
	for i, h := range hs {
		out[i] = h.WithGroup(name)
	}
	return out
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

// scrubFn redacts secrets from a string. It is a package-level indirection over
// sanitize.ScrubRedact so tests can substitute a counting/marker scrubber to
// assert how many times each record is scrubbed.
var scrubFn = sanitize.ScrubRedact

type scrubbingHandler struct {
	next slog.Handler
}

func (h scrubbingHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.next.Enabled(ctx, l)
}

func (h scrubbingHandler) Handle(ctx context.Context, r slog.Record) error {
	r.Message = scrubFn(r.Message)

	newRecord := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		newRecord.AddAttrs(scrubAttr(a))
		return true
	})
	return h.next.Handle(ctx, newRecord)
}

func (h scrubbingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	scrubbed := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		scrubbed[i] = scrubAttr(a)
	}
	return scrubbingHandler{next: h.next.WithAttrs(scrubbed)}
}

func (h scrubbingHandler) WithGroup(name string) slog.Handler {
	return scrubbingHandler{next: h.next.WithGroup(name)}
}

func scrubVal(val slog.Value) slog.Value {
	val = val.Resolve()
	switch val.Kind() {
	case slog.KindString:
		return slog.StringValue(scrubFn(val.String()))
	case slog.KindAny:
		if err, ok := val.Any().(error); ok {
			return slog.StringValue(scrubFn(err.Error()))
		}
		// Note: a plain string is never KindAny (slog normalizes it to
		// KindString, handled above), so there is no string case here.
		return val
	default:
		return val
	}
}

func scrubAttr(a slog.Attr) slog.Attr {
	resolved := a.Value.Resolve()
	if resolved.Kind() == slog.KindGroup {
		attrs := resolved.Group()
		scrubbed := make([]slog.Attr, len(attrs))
		for i, attr := range attrs {
			scrubbed[i] = scrubAttr(attr)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(scrubbed...)}
	}
	return slog.Attr{
		Key:   a.Key,
		Value: scrubVal(resolved),
	}
}

func appendOTLPTraceHTTPProxy(opts []otlptracehttp.Option, proxyURL string) ([]otlptracehttp.Option, error) {
	if strings.TrimSpace(proxyURL) == "" {
		return opts, nil
	}
	pf, err := httpproxy.ProxyFunc(proxyURL)
	if err == nil {
		return append(opts, otlptracehttp.WithProxy(pf)), nil
	}
	client, cerr := httpproxy.NewClient(proxyURL)
	if cerr != nil {
		return nil, cerr
	}
	return append(opts, otlptracehttp.WithHTTPClient(client)), nil
}

func appendOTLPMetricHTTPProxy(opts []otlpmetrichttp.Option, proxyURL string) ([]otlpmetrichttp.Option, error) {
	if strings.TrimSpace(proxyURL) == "" {
		return opts, nil
	}
	pf, err := httpproxy.ProxyFunc(proxyURL)
	if err == nil {
		return append(opts, otlpmetrichttp.WithProxy(pf)), nil
	}
	client, cerr := httpproxy.NewClient(proxyURL)
	if cerr != nil {
		return nil, cerr
	}
	return append(opts, otlpmetrichttp.WithHTTPClient(client)), nil
}

func appendOTLPLogHTTPProxy(opts []otlploghttp.Option, proxyURL string) ([]otlploghttp.Option, error) {
	if strings.TrimSpace(proxyURL) == "" {
		return opts, nil
	}
	pf, err := httpproxy.ProxyFunc(proxyURL)
	if err == nil {
		return append(opts, otlploghttp.WithProxy(pf)), nil
	}
	client, cerr := httpproxy.NewClient(proxyURL)
	if cerr != nil {
		return nil, cerr
	}
	return append(opts, otlploghttp.WithHTTPClient(client)), nil
}
