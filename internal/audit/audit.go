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

package audit

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"
)

// Event is an audit record emitted for every autonomous operational action.
// Log payloads are never stored; only identity/outcome metadata is recorded.
type Event struct {
	Timestamp  time.Time `json:"timestamp"`
	Action     string    `json:"action"`
	Cluster    string    `json:"cluster,omitempty"`
	Namespace  string    `json:"namespace,omitempty"`
	Kind       string    `json:"kind,omitempty"`
	Name       string    `json:"name,omitempty"`
	Outcome    string    `json:"outcome"`
	Error      string    `json:"error,omitempty"`
	PromptHash string    `json:"prompt_hash,omitempty"`
	RunID      string    `json:"run_id,omitempty"`
	TraceID    string    `json:"trace_id,omitempty"`
	SpanID     string    `json:"span_id,omitempty"`
}

// WorkloadKey identifies the target workload for audit events.
type WorkloadKey struct {
	Cluster   string
	Namespace string
	Kind      string
	Name      string
}

var (
	_ Emitter = (*Writer)(nil)
	_ Emitter = Nop{}

	marshalJSON   = json.Marshal
	openAuditFile = openAuditFileImpl
	// OnWriterCreated is a package-level hook for tests to intercept created Writers.
	OnWriterCreated func(*Writer)
	// CloseErrForTest is a package-level hook for tests to force close errors.
	CloseErrForTest error
)

// SetMarshalJSONForTest allows tests in other packages to override the json marshal function.
func SetMarshalJSONForTest(f func(any) ([]byte, error)) {
	if f == nil {
		marshalJSON = json.Marshal
	} else {
		marshalJSON = f
	}
}

// Writer emits audit events as JSONL to stderr and optionally to a file.
type Writer struct {
	mu      sync.Mutex
	stderr  io.Writer
	file    *os.File
	closed  bool
	dropped int64
}

// NewWriter opens an audit writer. fileOut may be empty to skip file output.
func NewWriter(fileOut string) (*Writer, error) {
	w := &Writer{stderr: os.Stderr}
	if fileOut != "" {
		f, err := openAuditFile(fileOut)
		if err != nil {
			return nil, err
		}
		fi, statErr := f.Stat()
		if statErr != nil {
			// Safe to discard Close error because we are already returning the initialization error.
			_ = f.Close()
			return nil, fmt.Errorf("audit: stat %q: %w", fileOut, statErr)
		}
		if !fi.Mode().IsRegular() {
			// Safe to discard Close error because we are already returning the initialization error.
			_ = f.Close()
			return nil, fmt.Errorf("audit: %q is not a regular file", fileOut)
		}
		w.file = f
	}
	if OnWriterCreated != nil {
		OnWriterCreated(w)
	}
	return w, nil
}

// Emit writes an audit event synchronously. It is safe to call from
// multiple goroutines. ev must not be nil.
func (w *Writer) Emit(ev *Event) {
	if ev == nil {
		panic("audit: Emit received nil event")
	}
	// Copy the event to prevent mutation side-effects on the caller's struct;
	evCopy := *ev
	evCopy.Timestamp = time.Now().UTC()
	line, err := marshalJSON(evCopy)
	if err != nil {
		w.mu.Lock()
		w.dropped++
		droppedCount := w.dropped
		w.mu.Unlock()

		if droppedCount == 1 || (droppedCount%100 == 0) {
			slog.Warn("audit: marshal failure", "error", err, "dropped_events", droppedCount)
		}
		return
	}
	line = append(line, '\n')
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	_, _ = w.stderr.Write(line)
	if w.file != nil {
		_, err = w.file.Write(line)
		if err != nil {
			w.dropped++
			droppedCount := w.dropped
			w.mu.Unlock()

			if droppedCount == 1 || (droppedCount%100 == 0) {
				slog.Warn("audit: file write failure", "error", err, "dropped_events", droppedCount)
			}
			return
		}
	}
	w.mu.Unlock()
}

// DroppedEvents returns the count of dropped audit events due to marshal or write failures.
func (w *Writer) DroppedEvents() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dropped
}

// Close flushes and closes the file sink if one is open.
// It is safe to call concurrently with Emit.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if CloseErrForTest != nil {
		return CloseErrForTest
	}
	if w.file != nil {
		return w.file.Close()
	}
	return nil
}

// Emitter is the interface accepted by any component that needs to emit
// audit events without taking a hard dependency on *Writer.
type Emitter interface {
	// Emit writes an audit event. ev must not be nil.
	Emit(ev *Event)
}

// Nop is a no-op writer for tests.
type Nop struct{}

// Emit discards the audit event. Nop exists so callers can depend on
// audit.Emitter without nil checks when auditing is disabled (e.g. in tests).
// ev must not be nil.
func (Nop) Emit(ev *Event) {
	if ev == nil {
		panic("audit: Emit received nil event")
	}
}

// Close is a no-op and always returns nil.
func (Nop) Close() error { return nil }
