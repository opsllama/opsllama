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
	"os"
	"sync"
	"syscall"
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

// Writer emits audit events as JSONL to stderr and optionally to a file.
type Writer struct {
	mu     sync.Mutex
	stderr io.Writer
	file   *os.File
	closed bool
}

// NewWriter opens an audit writer. fileOut may be empty to skip file output.
func NewWriter(fileOut string) (*Writer, error) {
	w := &Writer{stderr: os.Stderr}
	if fileOut != "" {
		fd, err := syscall.Open(fileOut, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_APPEND|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600) //nolint:gosec // G304: user-configured audit path; O_NOFOLLOW rejects symlinks atomically, O_NONBLOCK prevents FIFO hang
		if err != nil {
			return nil, fmt.Errorf("audit: open file %q: %w", fileOut, err)
		}
		f := os.NewFile(uintptr(fd), fileOut)
		if f == nil {
			_ = syscall.Close(fd)
			return nil, fmt.Errorf("audit: open file %q: invalid file descriptor", fileOut)
		}
		fi, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			return nil, fmt.Errorf("audit: stat %q: %w", fileOut, statErr)
		}
		if !fi.Mode().IsRegular() {
			_ = f.Close()
			return nil, fmt.Errorf("audit: %q is not a regular file", fileOut)
		}
		w.file = f
	}
	return w, nil
}

// Emit writes an audit event synchronously. It is safe to call from
// multiple goroutines.
func (w *Writer) Emit(ev Event) {
	ev.Timestamp = time.Now().UTC()
	line, err := json.Marshal(ev)
	if err != nil {
		return
	}
	line = append(line, '\n')
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	_, _ = w.stderr.Write(line)
	if w.file != nil {
		_, _ = w.file.Write(line)
	}
}

// Close flushes and closes the file sink if one is open.
// It is safe to call concurrently with Emit.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.file != nil {
		return w.file.Close()
	}
	return nil
}

// Emitter is the interface accepted by any component that needs to emit
// audit events without taking a hard dependency on *Writer.
type Emitter interface {
	Emit(ev Event)
}

// Nop is a no-op writer for tests.
type Nop struct{}

// Emit discards the audit event. Nop exists so callers can depend on
// audit.Emitter without nil checks when auditing is disabled (e.g. in tests).
//
//nolint:gocritic // intentional no-op; do not collapse the body.
func (Nop) Emit(_ Event) {
	// Intentionally empty: events are dropped when auditing is disabled.
}

// Close is a no-op and always returns nil.
func (Nop) Close() error { return nil }
