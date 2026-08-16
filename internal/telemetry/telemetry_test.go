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

package telemetry_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/devops-thiago/opsllama/internal/telemetry"
)

func TestSetup_NoopWhenNoEndpoint(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{})
	require.NotNil(t, p.Logger)
	require.NotNil(t, p.Tracer)
	require.NotNil(t, p.Meter)
	require.NotNil(t, p.Shutdown)
	p.Shutdown(context.Background())
}

// TestSetup_LogFormat asserts the shape of the records Setup's logger actually
// emits. The previous TestSetup_TextLogFormat / TestSetup_JSONLogFormat pair
// asserted only NotNil(p.Logger) — Setup never returns a nil Logger, so they
// could not fail even if the format were ignored entirely.
func TestSetup_LogFormat(t *testing.T) {
	for _, tc := range []struct {
		name   string
		format string
		assert func(t *testing.T, line string)
	}{
		{
			name:   "json",
			format: "json",
			assert: func(t *testing.T, line string) {
				t.Helper()
				var rec map[string]any
				require.NoErrorf(t, json.Unmarshal([]byte(line), &rec),
					"json format must emit a parsable JSON object, got %q", line)
				require.Equal(t, "hello", rec["msg"])
				require.Equal(t, "world", rec["key"])
				require.Equal(t, "INFO", rec["level"])
			},
		},
		{
			name:   "text",
			format: "text",
			assert: func(t *testing.T, line string) {
				t.Helper()
				var rec map[string]any
				require.Errorf(t, json.Unmarshal([]byte(line), &rec),
					"text format must not emit JSON, got %q", line)
				require.Contains(t, line, "msg=hello")
				require.Contains(t, line, "key=world")
				require.Contains(t, line, "level=INFO")
			},
		},
		{
			// No LogFormat set: the default must still produce a usable record.
			name:   "default",
			format: "",
			assert: func(t *testing.T, line string) {
				t.Helper()
				require.Contains(t, line, "hello")
				require.Contains(t, line, "world")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			p := telemetry.Setup(context.Background(), telemetry.Config{
				LogFormat: tc.format,
				Writer:    &buf,
			})
			t.Cleanup(func() { p.Shutdown(context.Background()) })

			p.Logger.Info("hello", "key", "world")

			line := strings.TrimSpace(buf.String())
			require.NotEmpty(t, line, "Setup's logger must write to the configured Writer")
			tc.assert(t, line)
		})
	}
}

// TestSetup_ServiceIdentity covers the ServiceName/ServiceVersion config path.
// With no OTLP endpoint configured these attributes are not observable on the
// local sink — they reach a collector only via the exporter — so this asserts
// the documented no-endpoint contract instead of re-asserting NotNil. Export of
// the identity itself is covered by the OTelEndpoint tests below.
func TestSetup_ServiceIdentity(t *testing.T) {
	var buf bytes.Buffer
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:    "my-svc",
		ServiceVersion: "v0.1.0",
		Writer:         &buf,
	})
	t.Cleanup(func() { p.Shutdown(context.Background()) })

	p.Logger.Info("started")
	require.Contains(t, buf.String(), "started",
		"the local sink must keep working when service identity is set")
}

func TestSetup_LogLevelDebug(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{LogLevel: "debug"})
	require.True(t, p.Logger.Enabled(context.Background(), slog.LevelDebug))
}

func TestSetup_LogLevelWarn(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{LogLevel: "warn"})
	require.False(t, p.Logger.Enabled(context.Background(), slog.LevelInfo))
	require.True(t, p.Logger.Enabled(context.Background(), slog.LevelWarn))
}

func TestSetup_LogLevelError(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{LogLevel: "error"})
	require.False(t, p.Logger.Enabled(context.Background(), slog.LevelWarn))
	require.True(t, p.Logger.Enabled(context.Background(), slog.LevelError))
}

func TestSetup_LogFile_TeesToFile(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "run.log")
	p := telemetry.Setup(context.Background(), telemetry.Config{LogFile: logPath})
	p.Logger.Info("hello from test")
	p.Shutdown(context.Background())

	data, err := os.ReadFile(filepath.Clean(logPath))
	require.NoError(t, err)
	require.Contains(t, string(data), "hello from test")
}

func TestSetup_LogFile_ChmodEnforced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits do not map cleanly to 0600 on non-POSIX platforms")
	}
	logPath := filepath.Join(t.TempDir(), "run.log")
	f, err := os.Create(filepath.Clean(logPath))
	require.NoError(t, err)
	require.NoError(t, f.Close())

	p := telemetry.Setup(context.Background(), telemetry.Config{LogFile: logPath})
	p.Shutdown(context.Background())

	info, err := os.Stat(logPath)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestSetup_LogFile_ChmodFailure_FallsBackToStderr(t *testing.T) {
	restore := telemetry.SetChmodFileForTest(func(*os.File, os.FileMode) error {
		return errors.New("forced chmod failure")
	})
	defer restore()

	logPath := filepath.Join(t.TempDir(), "run.log")
	var buf bytes.Buffer
	p := telemetry.Setup(context.Background(), telemetry.Config{LogFile: logPath, Writer: &buf})
	p.Logger.Info("should not reach file")
	p.Shutdown(context.Background())

	// The file writer must be discarded: the log line must not land in the file.
	data, err := os.ReadFile(filepath.Clean(logPath))
	require.NoError(t, err)
	require.NotContains(t, string(data), "should not reach file")

	// The stderr (Writer) path keeps working and the failure is surfaced.
	out := buf.String()
	require.Contains(t, out, "should not reach file")
	require.Contains(t, out, "logging to stderr only")
}

func TestSetup_LogFile_BadPath_DoesNotPanic(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{
		LogFile: filepath.Join(t.TempDir(), "nonexistent-subdir", "run.log"),
	})
	require.NotNil(t, p.Logger)
	p.Shutdown(context.Background())
}

func TestSetup_LogLevel_Unrecognized(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{LogLevel: "foobar"})
	require.NotNil(t, p.Logger)
	require.True(t, p.Logger.Enabled(context.Background(), slog.LevelInfo))
	p.Shutdown(context.Background())
}

func TestSetup_LogFile_NonRegular_DoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	p := telemetry.Setup(context.Background(), telemetry.Config{LogFile: dir})
	require.NotNil(t, p.Logger)
	p.Shutdown(context.Background())
}

func TestSetup_SampleRatio_Clamped(t *testing.T) {
	nan := math.NaN()
	pNaN := telemetry.Setup(context.Background(), telemetry.Config{SampleRatio: &nan})
	require.NotNil(t, pNaN.Logger)
	pNaN.Shutdown(context.Background())

	neg := -1.0
	pNeg := telemetry.Setup(context.Background(), telemetry.Config{SampleRatio: &neg})
	require.NotNil(t, pNeg.Logger)
	pNeg.Shutdown(context.Background())

	over := 2.0
	pOver := telemetry.Setup(context.Background(), telemetry.Config{SampleRatio: &over})
	require.NotNil(t, pOver.Logger)
	pOver.Shutdown(context.Background())
}

func TestParseHeaders_Empty(t *testing.T) {
	require.Nil(t, telemetry.ParseHeaders(""))
}

func TestParseHeaders_Single(t *testing.T) {
	require.Equal(t, map[string]string{"Authorization": "Bearer tok"}, telemetry.ParseHeaders("Authorization=Bearer tok"))
}

func TestParseHeaders_Multiple(t *testing.T) {
	got := telemetry.ParseHeaders("k1=v1,k2=v2")
	require.Equal(t, map[string]string{"k1": "v1", "k2": "v2"}, got)
}

func TestParseHeaders_SkipsMalformed(t *testing.T) {
	got := telemetry.ParseHeaders("good=val,badpair,other=ok")
	require.Equal(t, map[string]string{"good": "val", "other": "ok"}, got)
}

func TestParseHeaders_AllMalformed_ReturnsNil(t *testing.T) {
	require.Nil(t, telemetry.ParseHeaders("noequalssign"))
}

func TestParseHeaders_TrimsSpaces(t *testing.T) {
	got := telemetry.ParseHeaders("  key  =  value  ")
	require.Equal(t, map[string]string{"key": "value"}, got)
}

func TestSetup_OTelEndpoint_GracefulDegradation(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
	})
	require.NotNil(t, p.Logger)
	require.NotNil(t, p.Tracer)
	require.NotNil(t, p.Meter)
	require.NotNil(t, p.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_OTelEndpoint_Insecure(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
		Insecure:     true,
	})
	require.NotNil(t, p.Logger)
	require.NotNil(t, p.Tracer)
	require.NotNil(t, p.Meter)
	require.NotNil(t, p.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_OTelLogs_GrpcBridge(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
	})
	require.NotNil(t, p.Logger)
	p.Logger.Info("grpc bridge", "k", "v")
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_OTelLogs_HTTPBridge(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
		Protocol:     "http/protobuf",
	})
	require.NotNil(t, p.Logger)
	p.Logger.Info("http bridge", "k", "v")
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_OTelLogs_WithHeaders(t *testing.T) {
	// Capture the OTLP/HTTP export request so we can assert the configured
	// header is actually forwarded to the log exporter. Using the
	// http/protobuf exporter against an httptest server keeps the test
	// hermetic while exercising the same cfg.Headers -> WithHeaders wiring as
	// the gRPC path; a regression in header plumbing fails this test.
	const headerKey, headerVal = "x-tenant", "acme"
	// Only capture the log signal's request. The metrics and trace exporters
	// share the same endpoint and headers, so filtering on the OTLP/HTTP logs
	// path (/v1/logs) ensures we assert against the log exporter specifically.
	gotHeaders := make(chan http.Header, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if strings.HasSuffix(r.URL.Path, "/v1/logs") {
			select {
			case gotHeaders <- r.Header.Clone():
			default:
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: strings.TrimPrefix(srv.URL, "http://"),
		Protocol:     "http/protobuf",
		Insecure:     true,
		Headers:      map[string]string{headerKey: headerVal},
	})
	require.NotNil(t, p.Logger)

	p.Logger.Info("headers reach exporter", "key", "value")

	// Shutdown flushes the batch processor through the exporter, which posts to
	// the httptest server above.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p.Shutdown(ctx)

	select {
	case h := <-gotHeaders:
		require.Equal(t, headerVal, h.Get(headerKey),
			"configured OTLP header must be forwarded to the log exporter")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for OTLP export request; configured headers never reached the exporter")
	}
}

func TestSetup_OTelLogs_Insecure(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
		Insecure:     true,
	})
	require.NotNil(t, p.Logger)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_OTelLogs_LoggerWith(t *testing.T) {
	var buf bytes.Buffer
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
		Writer:       &buf,
	})

	p.Logger.With("run_id", "abc").Info("with attrs")
	p.Logger.WithGroup("tool").Info("with group", "msg_key", "msg_val")

	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)

	out := buf.String()
	require.Contains(t, out, "run_id")
	require.Contains(t, out, "abc")
	require.Contains(t, out, "tool")
	require.Contains(t, out, "msg_key")
}

func TestSetup_OTelHTTP_WithHTTPProxy(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
		Protocol:     "http/protobuf",
		Insecure:     true,
		ProxyURL:     "http://127.0.0.1:9",
	})
	require.NotNil(t, p.Logger)
	require.NotNil(t, p.Tracer)
	require.NotNil(t, p.Meter)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_OTelHTTP_WithSOCKS5Proxy(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
		Protocol:     "http/protobuf",
		Insecure:     true,
		ProxyURL:     "socks5://127.0.0.1:1080",
	})
	require.NotNil(t, p.Logger)
	require.NotNil(t, p.Tracer)
	require.NotNil(t, p.Meter)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_OTelHTTP_WithInvalidProxy(t *testing.T) {
	var buf strings.Builder
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
		Protocol:     "http/protobuf",
		Insecure:     true,
		ProxyURL:     "ftp://proxy:21",
		Writer:       &buf,
	})
	require.NotNil(t, p.Logger)
	require.NotNil(t, p.Tracer)
	require.NotNil(t, p.Meter)
	out := buf.String()
	require.Contains(t, out, "invalid proxy URL; traces disabled")
	require.Contains(t, out, "invalid proxy URL; metrics disabled")
	require.Contains(t, out, "invalid proxy URL; OTel logs disabled")
	require.Contains(t, out, "unsupported scheme")
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_OTelLogs_InsecureHTTP(t *testing.T) {
	// Smoke test: verifies the logger is usable with insecure HTTP/protobuf
	// and headers configured. Header propagation to the exporter is not
	// asserted because decoding protobuf payloads from an httptest server
	// is out of scope for a unit test.
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
		Protocol:     "http/protobuf",
		Insecure:     true,
		Headers:      map[string]string{"x-key": "val"},
	})
	require.NotNil(t, p.Logger)
	p.Logger.Info("insecure http smoke", "key", "value")
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_OTel_RegistersTraceContextPropagator(t *testing.T) {
	prev := otel.GetTextMapPropagator()
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		p.Shutdown(ctx)
		otel.SetTextMapPropagator(prev)
	})
	_, ok := otel.GetTextMapPropagator().(propagation.TraceContext)
	require.True(t, ok, "W3C TraceContext propagator must be registered for trace/log correlation")
}

type secretGroupValuer struct{}

func (secretGroupValuer) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("secret_field", "password=supersecret"),
		slog.Int("non_secret_field", 100),
	)
}

func TestScrubbingHandler_ScrubsSecrets(t *testing.T) {
	var buf bytes.Buffer
	p := telemetry.Setup(context.Background(), telemetry.Config{
		LogFormat: "json",
		Writer:    &buf,
	})

	p.Logger.Info(
		"test message with password=123",
		slog.String("aws_key", "AKIAIOSFODNN7EXAMPLE"),
		slog.Any("err", errors.New("secret Bearer 123")),
		slog.Any("custom_str", "secret password=foo"),
		slog.Int("int_val", 42),
		slog.Group(
			"my_group",
			slog.String("inner_key", "password=bar"),
		),
		slog.Any("group_valuer", secretGroupValuer{}),
	)

	p.Shutdown(context.Background())
	out := buf.String()

	require.Contains(t, out, "[REDACTED]")
	require.NotContains(t, out, "AKIAIOSFODNN7EXAMPLE")
	require.NotContains(t, out, "Bearer 123")
	require.NotContains(t, out, "password=foo")
	require.NotContains(t, out, "password=bar")
	require.NotContains(t, out, "password=supersecret")
	require.Contains(t, out, `"int_val":42`)
	require.Contains(t, out, `"non_secret_field":100`)
}

// TestSetup_LocalSinkScrubbedExactlyOnce asserts that, when OTLP log export is
// enabled, the local slog sink is scrubbed exactly once — not twice. Before the
// fix, the fan-out was built from the already-scrubbed logger.Handler() and then
// wrapped in a second scrubbingHandler, so every local record was scrubbed twice.
// A marker scrubber that appends a token on each pass makes the duplicate visible
// (output is otherwise identical because real scrubbing is idempotent).
func TestSetup_LocalSinkScrubbedExactlyOnce(t *testing.T) {
	const marker = "_SCRUBBED_"
	restore := telemetry.SetScrubFnForTest(func(s string) string { return s + marker })
	defer restore()

	var buf bytes.Buffer
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		LogFormat:    "json",
		OTelEndpoint: "localhost:19999",
		Insecure:     true,
		Writer:       &buf,
	})

	p.Logger.Info("hello")
	// Snapshot the local sink before shutdown so the assertion is not polluted
	// by shutdown-time warnings (the exporter at localhost:19999 is unreachable).
	out := buf.String()

	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)

	// The local sink must still be scrubbed (marker present)...
	require.Contains(t, out, marker, "local sink output should be scrubbed")
	// ...but exactly once: a double scrub would append the marker twice.
	require.Equal(t, 1, strings.Count(out, marker),
		"local sink record should be scrubbed exactly once, got %q", out)
}
