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

// Package testfakes provides test helpers for the opsllama test suite.
package testfakes

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	k8sfake "k8s.io/client-go/kubernetes/fake"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	headerContentType = "Content-Type"
	mimeJSON          = "application/json"
)

// LogRecord is a captured slog record.
type LogRecord struct {
	Level   slog.Level
	Message string
	Attrs   map[string]any
}

// captureStore is the shared backing store for a CaptureHandler tree.
// All handlers derived from the same root via WithAttrs share a single store,
// so assertions on the root CaptureHandler see records emitted by child loggers.
type captureStore struct {
	mu      sync.Mutex
	records []LogRecord
}

func (s *captureStore) append(r LogRecord) {
	s.mu.Lock()
	s.records = append(s.records, r)
	s.mu.Unlock()
}

// CaptureHandler captures slog records for test assertions.
type CaptureHandler struct {
	store *captureStore
	attrs []slog.Attr
}

// Records returns a snapshot of all captured log records, including those
// written through any logger derived via logger.With(…).
func (h *CaptureHandler) Records() []LogRecord {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	out := make([]LogRecord, len(h.store.records))
	copy(out, h.store.records)
	return out
}

// Enabled reports whether the handler handles records at the given level.
func (h *CaptureHandler) Enabled(_ context.Context, _ slog.Level) bool { return true }

// Handle stores the slog record for later inspection.
func (h *CaptureHandler) Handle(_ context.Context, r slog.Record) error {
	m := make(map[string]any, len(h.attrs))
	for _, a := range h.attrs {
		m[a.Key] = a.Value.Any()
	}
	r.Attrs(func(a slog.Attr) bool {
		m[a.Key] = a.Value.Any()
		return true
	})
	h.store.append(LogRecord{Level: r.Level, Message: r.Message, Attrs: m})
	return nil
}

// WithAttrs returns a child handler sharing the same backing store so that
// records written via logger.With(…) are visible on the root CaptureHandler.
func (h *CaptureHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &CaptureHandler{
		store: h.store,
		attrs: append(append([]slog.Attr(nil), h.attrs...), attrs...),
	}
}

// WithGroup returns the handler unchanged (groups are not tracked in the capture handler).
func (h *CaptureHandler) WithGroup(_ string) slog.Handler { return h }

// NewCaptureLogger returns a logger backed by a CaptureHandler.
func NewCaptureLogger() (*slog.Logger, *CaptureHandler) {
	h := &CaptureHandler{store: &captureStore{}}
	return slog.New(h), h
}

// CaptureAudit implements audit.Emitter and stores emitted events.
type CaptureAudit struct {
	mu     sync.Mutex
	Events []audit.Event
}

// Emit stores the audit event for later inspection. ev must not be nil.
func (a *CaptureAudit) Emit(ev *audit.Event) {
	if ev == nil {
		panic("audit: Emit received nil event")
	}
	a.mu.Lock()
	a.Events = append(a.Events, *ev)
	a.mu.Unlock()
}

// NewInMemorySpanExporter returns a span exporter that stores spans in memory.
func NewInMemorySpanExporter() *tracetest.InMemoryExporter {
	return tracetest.NewInMemoryExporter()
}

// NewInMemoryTracerProvider returns a TracerProvider backed by an in-memory
// span exporter for assertions.
func NewInMemoryTracerProvider(exp *tracetest.InMemoryExporter) *sdktrace.TracerProvider {
	return sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
}

// NewInMemoryMeterReader returns a ManualReader for metric assertions.
func NewInMemoryMeterReader() *metric.ManualReader {
	return metric.NewManualReader()
}

// CollectMetrics gathers a snapshot of current metrics from the reader.
func CollectMetrics(t *testing.T, reader *metric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	return rm
}

// MinimalDeps returns a tools.Deps with fake k8s clients and sane test defaults.
func MinimalDeps(t *testing.T) tools.Deps {
	t.Helper()
	kube := k8sfake.NewSimpleClientset()
	metrics := metricsfake.NewSimpleClientset()
	logger, _ := NewCaptureLogger()
	return tools.Deps{
		Kube:    kube,
		Metrics: metrics,
		Target:  tools.Target{Cluster: "test-cluster", Region: "us-east-1", Namespace: "default"},
		Limits:  tools.Limits{MaxToolBytes: 256 * 1024, MaxLogBytes: 64 * 1024, MaxItems: 50},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{},
		Audit:   &CaptureAudit{},
		Logger:  logger,
	}
}

// OllamaStreamPart is one NDJSON chunk in a multi-part streamed turn.
type OllamaStreamPart struct {
	Content   string
	ToolCalls []OllamaToolCall
}

// OllamaTurn describes one fake model response.
type OllamaTurn struct {
	// ToolCalls is the list of tool calls the model should emit.
	// If nil, the model emits a plain text message.
	ToolCalls []OllamaToolCall
	// StreamParts, when set, emits each part as a separate NDJSON chunk before
	// the terminal done frame. Enables incremental tool-dispatch tests.
	StreamParts []OllamaStreamPart
	// Content is the text content (used when ToolCalls is nil).
	Content string
	// PromptTokens and EvalTokens are the usage counts to report.
	PromptTokens int
	EvalTokens   int
}

// OllamaToolCall describes a single tool call from the model.
type OllamaToolCall struct {
	Index     int
	Name      string
	Arguments map[string]any
}

// FakeOllamaServer is a test HTTP server that mimics the Ollama /api/chat
// endpoint with pre-programmed response turns.
type FakeOllamaServer struct {
	*httptest.Server
	mu    sync.Mutex
	turns []OllamaTurn
	idx   int
}

// NewFakeOllamaServer creates a fake Ollama server that returns the given turns
// in sequence. After all turns are consumed, subsequent requests return an
// error response.
func NewFakeOllamaServer(t *testing.T, turns []OllamaTurn) *FakeOllamaServer {
	t.Helper()
	f := &FakeOllamaServer{turns: turns}

	mux := http.NewServeMux()
	// /api/version — for client init
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(headerContentType, mimeJSON)
		_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.0.0-test"})
	})
	// /api/tags — for Ping
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(headerContentType, mimeJSON)
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{}})
	})
	// /api/show — for CheckToolCapability
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(headerContentType, mimeJSON)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"capabilities": []string{"tools"},
		})
	})
	// /api/chat — main chat endpoint
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		var turn OllamaTurn
		if f.idx < len(f.turns) {
			turn = f.turns[f.idx]
			f.idx++
		} else {
			f.mu.Unlock()
			http.Error(w, `{"error":"no more turns programmed"}`, http.StatusInternalServerError)
			return
		}
		f.mu.Unlock()

		w.Header().Set(headerContentType, "application/x-ndjson")
		flush := func() {
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		}
		writeChunk := func(content string, toolCalls []OllamaToolCall) {
			msg := map[string]any{
				"role":    "assistant",
				"content": content,
			}
			if len(toolCalls) > 0 {
				var tcs []map[string]any
				for _, tc := range toolCalls {
					fn := map[string]any{
						"name":      tc.Name,
						"arguments": tc.Arguments,
					}
					fn["index"] = tc.Index
					tcs = append(tcs, map[string]any{"function": fn})
				}
				msg["tool_calls"] = tcs
			}
			chunk := map[string]any{
				"model":   "test-model",
				"message": msg,
			}
			b, _ := json.Marshal(chunk)
			_, _ = w.Write(b)
			_, _ = w.Write([]byte("\n"))
			flush()
		}

		if len(turn.StreamParts) > 0 {
			for _, part := range turn.StreamParts {
				writeChunk(part.Content, part.ToolCalls)
			}
		} else {
			writeChunk(turn.Content, turn.ToolCalls)
		}

		done := map[string]any{
			"model":             "test-model",
			"done":              true,
			"prompt_eval_count": turn.PromptTokens,
			"eval_count":        turn.EvalTokens,
		}
		doneBytes, _ := json.Marshal(done)
		_, _ = w.Write(doneBytes)
		_, _ = w.Write([]byte("\n"))
		flush()
	})

	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

// TurnsConsumed returns the number of turns consumed so far.
func (f *FakeOllamaServer) TurnsConsumed() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.idx
}
