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

package modelbench

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/ollama"
)

func shortOutageTimings(t *testing.T) {
	t.Helper()
	prevWait, prevPoll := ollamaOutageWait, ollamaOutagePoll
	ollamaOutageWait, ollamaOutagePoll = 150*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { ollamaOutageWait, ollamaOutagePoll = prevWait, prevPoll })
}

// dropConnection closes the client connection without answering, like a crashed server.
func dropConnection(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	hj, ok := w.(http.Hijacker)
	require.True(t, ok)
	conn, _, err := hj.Hijack()
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}

func writeFinalReportTurn(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	require.NoError(t, enc.Encode(map[string]any{
		"model": "test-model",
		"message": map[string]any{
			"role":    "assistant",
			"content": "",
			"tool_calls": []map[string]any{{
				"function": map[string]any{
					"name": "final_report",
					"arguments": map[string]any{
						"status":      "no_findings",
						"summary":     "No unhealthy resources were found.",
						"next_action": "No action needed.",
						"confidence":  "high",
					},
				},
			}},
		},
	}))
	require.NoError(t, enc.Encode(map[string]any{"model": "test-model", "done": true}))
}

func newOutageServer(t *testing.T, recoverOnPing bool) (*httptest.Server, *atomic.Bool) {
	t.Helper()
	var down atomic.Bool
	down.Store(true)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, _ *http.Request) {
		if recoverOnPing {
			down.Store(false)
		}
		if down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[]}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			dropConnection(t, w)
			return
		}
		writeFinalReportTurn(t, w)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)
	return srv, &down
}

func TestIsInfraFailure(t *testing.T) {
	require.True(t, isInfraFailure(agent.FinalReport{}, llm.ErrUnreachable))
	require.True(t, isInfraFailure(agent.FinalReport{
		Status: agent.StatusBlocked, Summary: "Ollama returned an error: connection reset",
	}, nil))
	require.False(t, isInfraFailure(agent.FinalReport{
		Status: agent.StatusBlocked, Summary: "RBAC denied every tool call",
	}, nil))
	require.False(t, isInfraFailure(agent.FinalReport{Status: agent.StatusFindingsOnly}, nil))
}

func TestRunTrialWithRecovery_RetriesAfterOllamaReturns(t *testing.T) {
	shortOutageTimings(t)
	newOutageServer(t, true)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	sc := DiagnosticScenarios()[0]
	tr, runErr := runTrialWithRecovery(context.Background(), client, nil, sc, 1, ModelMeta{Name: "test-model"}, 10*time.Second)
	require.NoError(t, runErr)
	require.Equal(t, 1, tr.InfraRetries)
	require.Equal(t, agent.StatusNoFindings, tr.Status)
}

func TestRunTrialWithRecovery_FailsWhenOllamaStaysDown(t *testing.T) {
	shortOutageTimings(t)
	newOutageServer(t, false)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	sc := DiagnosticScenarios()[0]
	_, runErr := runTrialWithRecovery(context.Background(), client, nil, sc, 1, ModelMeta{Name: "test-model"}, 10*time.Second)
	require.ErrorContains(t, runErr, "did not recover")
}

func TestWaitForOllama_HonorsContextCancel(t *testing.T) {
	shortOutageTimings(t)
	newOutageServer(t, false)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Error(t, waitForOllama(ctx, client))
}

func TestUnloadModel_SendsZeroKeepAlive(t *testing.T) {
	bodyCh := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/generate" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			bodyCh <- body
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","done":true}`))
	}))
	defer srv.Close()
	t.Setenv("OLLAMA_HOST", srv.URL)

	unloadModel(context.Background(), "m")
	body := <-bodyCh
	require.Equal(t, "m", body["model"])
	require.Equal(t, "0s", body["keep_alive"])
}

func TestRunBenchmark_ReturnsPartialReportWhenOllamaDies(t *testing.T) {
	shortOutageTimings(t)

	var pings atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, _ *http.Request) {
		if pings.Add(1) > 1 {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[]}`))
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"capabilities":["tools"]}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		dropConnection(t, w)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("OLLAMA_HOST", srv.URL)

	var checkpoints int
	rep, err := RunBenchmark(context.Background(), BenchmarkConfig{
		Environment: Environment{Date: "2026-12-10", TrialsPerScenario: 1},
		Models:      []ModelMeta{{Name: "test-model"}},
		Scenarios:   DiagnosticScenarios()[:1],
		Trials:      1,
		OnModelDone: func(BenchmarkReport) { checkpoints++ },
	})
	require.ErrorContains(t, err, "did not recover")
	require.Equal(t, 1, checkpoints)
	require.Empty(t, rep.Trials)
}

func TestCheckSummaryDomainFacts_GPUResourceName(t *testing.T) {
	unsupported := checkDomainFacts("The pod is Pending on NVIDIA.COM/GPU capacity.", "events show nothing relevant", "summary states")
	require.Len(t, unsupported, 1)
	require.Contains(t, unsupported[0], "GPU exhaustion")

	supported := checkDomainFacts("The pod is Pending on nvidia.com/gpu capacity.", "insufficient nvidia.com/gpu on gpu-node-1", "summary states")
	require.Empty(t, supported)
}

func TestCheckpoint_KeepsCompletedTrials(t *testing.T) {
	var got BenchmarkReport
	cfg := BenchmarkConfig{
		Models:      []ModelMeta{{Name: "done-model"}, {Name: "broken-model"}},
		Scenarios:   DiagnosticScenarios()[:1],
		OnModelDone: func(r BenchmarkReport) { got = r },
	}
	done := []TrialResult{{Model: "done-model", Scenario: cfg.Scenarios[0].Name, Category: CategoryDiagnostic, Trial: 1}}
	rep := checkpoint(cfg, done)
	require.Len(t, rep.Trials, 1)
	require.Len(t, got.Trials, 1)
	require.Len(t, rep.Models, 1)
}

func TestCtxWindow(t *testing.T) {
	require.Equal(t, 0, ctxWindow(nil))
	c, err := ollama.New("m", ollama.Options{NumCtx: 32768})
	require.NoError(t, err)
	require.Equal(t, 32768, ctxWindow(c))
}

func TestAcknowledgesToolFailure_TimeoutsAndRefusals(t *testing.T) {
	for _, f := range []string{"timed out waiting on the API server", "request timeout", "connection refused", "can’t reach the API"} {
		require.True(t, acknowledgesToolFailure(f), f)
	}
	require.False(t, acknowledgesToolFailure("pod checkout-api is Running"))
}

func TestDisplayDigest(t *testing.T) {
	require.Equal(t, "22130167c4c2", displayDigest("sha256:22130167c4c2"))
	require.Equal(t, "22130167c4c2", displayDigest("22130167c4c2"))
	require.Equal(t, "—", displayDigest(""))
}

func TestIsInfraFailure_ModelOutputErrorsAreNotOutages(t *testing.T) {
	bad := agent.FinalReport{
		Status:  agent.StatusBlocked,
		Summary: "Ollama returned an error: ollama: chat: 500 Internal Server Error: invalid arguments in call to tool \"final_report\": repair failed to produce valid JSON arguments",
	}
	require.False(t, isInfraFailure(bad, nil))
	require.True(t, isModelOutputError(bad.Summary))

	badXML := agent.FinalReport{
		Status:  agent.StatusBlocked,
		Summary: "Ollama returned an error: ollama: chat: 500 Internal Server Error: XML syntax error on line 6: element <function> closed by </parameter>",
	}
	require.False(t, isInfraFailure(badXML, nil))
	require.True(t, isModelOutputError(badXML.Summary))

	outage := agent.FinalReport{Status: agent.StatusBlocked, Summary: "Ollama returned an error: connection reset by peer"}
	require.True(t, isInfraFailure(outage, nil))
}
