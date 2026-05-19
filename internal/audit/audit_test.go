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

package audit_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/audit"
)

func TestWriter_EmitsJSONL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")

	w, err := audit.NewWriter(path)
	require.NoError(t, err)

	w.Emit(audit.Event{
		Action:    "k8s_rollout_restart",
		Cluster:   "prod",
		Namespace: "payments",
		Kind:      "Deployment",
		Name:      "checkout-api",
		Outcome:   "ok",
	})
	require.NoError(t, w.Close())

	data, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, lines, 1)

	var ev audit.Event
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &ev))
	assert.Equal(t, "k8s_rollout_restart", ev.Action)
	assert.Equal(t, "prod", ev.Cluster)
	assert.Equal(t, "ok", ev.Outcome)
	assert.False(t, ev.Timestamp.IsZero())
}

func TestEvent_CorrelationFieldsRoundTrip(t *testing.T) {
	ev := audit.Event{
		Action:  "k8s_rollout_restart",
		Outcome: "ok",
		RunID:   "run-abc123",
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:  "00f067aa0ba902b7",
	}
	b, err := json.Marshal(ev)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"run_id":"run-abc123"`)
	assert.Contains(t, string(b), `"trace_id":"4bf92f3577b34da6a3ce929d0e0e4736"`)
	assert.Contains(t, string(b), `"span_id":"00f067aa0ba902b7"`)

	var out audit.Event
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, ev.RunID, out.RunID)
	assert.Equal(t, ev.TraceID, out.TraceID)
	assert.Equal(t, ev.SpanID, out.SpanID)
}

func TestWriter_NoFile(t *testing.T) {
	// Without a file path, Write only goes to stderr — no error
	w, err := audit.NewWriter("")
	require.NoError(t, err)
	w.Emit(audit.Event{Action: "test", Outcome: "ok"})
	require.NoError(t, w.Close())
}

func TestWriter_RejectsNamedPipe(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "audit.fifo")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	_, err := audit.NewWriter(fifo)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a regular file")
}

func TestWriter_ErrorIncludesPath(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "audit.fifo")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	_, err := audit.NewWriter(fifo)
	require.Error(t, err)
	assert.Contains(t, err.Error(), fifo)
}
