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

package agent_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/audit"
	"github.com/opsllama/opsllama/internal/testfakes"
	"github.com/opsllama/opsllama/internal/tools"
)

// TestLoop_AuditFileRecordsEveryToolCall runs the loop with a real audit
// writer and checks that the --audit-file gets one JSONL record per tool
// call, with the target and outcome but without arguments or output.
func TestLoop_AuditFileRecordsEveryToolCall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	w, err := audit.NewWriter(path)
	require.NoError(t, err)

	reg := tools.NewRegistry()
	reg.Register(stubTool{
		name: "read_pod",
		execute: func(context.Context, any, tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "pod is healthy", Data: json.RawMessage(`{"log":"payload-must-not-be-audited"}`)}, nil
		},
	})
	reg.Register(stubTool{
		name: "list_nodes",
		execute: func(context.Context, any, tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{Outcome: tools.OutcomeBlocked, Summary: "permission denied", Error: "nodes is forbidden"}, nil
		},
	})
	reg.Register(agent.FinalReportTool{})

	deps := buildDeps()
	deps.Audit = w
	deps.RunID = "run-123"

	_, err = runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "read_pod", Arguments: map[string]any{
			"namespace": "payments", "name": "api-0", "secret_arg": "argument-must-not-be-audited",
		}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "list_nodes", Arguments: map[string]any{"cluster": "prod"}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, deps, minBudget())
	require.NoError(t, err)
	require.NoError(t, w.Close())

	raw, err := os.ReadFile(path) //nolint:gosec // path is a t.TempDir() file created by this test
	require.NoError(t, err)
	require.NotContains(t, string(raw), "payload-must-not-be-audited")
	require.NotContains(t, string(raw), "argument-must-not-be-audited")

	var calls []audit.Event
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		var ev audit.Event
		require.NoError(t, json.Unmarshal(sc.Bytes(), &ev), "each line must be one JSON event")
		if ev.Action == "tool_call" {
			calls = append(calls, ev)
		}
	}
	require.NoError(t, sc.Err())

	byTool := map[string]audit.Event{}
	for _, ev := range calls {
		byTool[ev.Tool] = ev
	}
	require.Contains(t, byTool, "read_pod")
	require.Contains(t, byTool, "list_nodes")

	pod := byTool["read_pod"]
	require.Equal(t, "ok", pod.Outcome)
	require.Equal(t, "payments", pod.Namespace)
	require.Equal(t, "api-0", pod.Name)
	require.Equal(t, "test", pod.Cluster, "falls back to the run's target cluster")
	require.Equal(t, "run-123", pod.RunID)
	require.Empty(t, pod.Error)
	require.False(t, pod.Timestamp.IsZero())

	nodes := byTool["list_nodes"]
	require.Equal(t, "blocked", nodes.Outcome)
	require.Equal(t, "prod", nodes.Cluster)
	require.Equal(t, "nodes is forbidden", nodes.Error)
}

// A long error is capped in the audit event without splitting a multi-byte
// character at the cut.
func TestLoop_AuditToolCallCapsLongErrors(t *testing.T) {
	capture := &testfakes.CaptureAudit{}
	longErr := strings.Repeat("a", 255) + "é" + strings.Repeat("b", 500)

	reg := tools.NewRegistry()
	reg.Register(stubTool{
		name: "failing_tool",
		execute: func(context.Context, any, tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{Outcome: tools.OutcomeError, Summary: "failed", Error: longErr}, nil
		},
	})
	reg.Register(agent.FinalReportTool{})

	deps := buildDeps()
	deps.Audit = capture
	_, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "failing_tool", Arguments: map[string]any{}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, deps, minBudget())
	require.NoError(t, err)

	var got *audit.Event
	for _, ev := range capture.Events {
		if ev.Tool == "failing_tool" {
			got = &ev
		}
	}
	require.NotNil(t, got, "failing_tool must be audited")
	require.True(t, utf8.ValidString(got.Error), "capped error must stay valid UTF-8")
	require.True(t, strings.HasSuffix(got.Error, "…"))
	require.LessOrEqual(t, len(got.Error), 256+len("…"))
	require.NotContains(t, got.Error, "b", "text past the cap is dropped")
}

// With no audit emitter configured, tool calls still run normally.
func TestLoop_NoAuditEmitterStillRunsTools(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("echo"))
	reg.Register(agent.FinalReportTool{})

	deps := buildDeps()
	deps.Audit = nil
	report, err := runLoop(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "echo", Arguments: map[string]any{"x": 1}}}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: goodFinalReport()}}},
	}, reg, deps, minBudget())
	require.NoError(t, err)
	require.Equal(t, agent.StatusNoFindings, report.Status)
}
