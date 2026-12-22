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

package ollama_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ollamaapi "github.com/ollama/ollama/api"
	// assert (not require) is required for assertions made inside spawned
	// goroutines: require calls FailNow, which is runtime.Goexit and must only
	// run on the test goroutine. See TestChat_ToolSchemaMemoization_Concurrent.
	"github.com/stretchr/testify/assert" //nolint:depguard
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/ollama"
	"github.com/opsllama/opsllama/internal/testfakes"
	"github.com/opsllama/opsllama/internal/tools"
)

func newTestClient(t *testing.T, turns []testfakes.OllamaTurn) *ollama.Client {
	t.Helper()
	srv := testfakes.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)
	return client
}

// ─── New ─────────────────────────────────────────────────────────────────────

func TestNew_CreatesClient(t *testing.T) {
	client := newTestClient(t, nil)
	require.NotNil(t, client)
	require.Equal(t, "test-model", client.Model())
}

// ─── Ping ────────────────────────────────────────────────────────────────────

func TestPing_ReachableServer(t *testing.T) {
	client := newTestClient(t, nil)
	err := client.Ping(context.Background())
	require.NoError(t, err)
}

// ─── CheckToolCapability ─────────────────────────────────────────────────────

func TestCheckToolCapability_ModelSupportsTools(t *testing.T) {
	client := newTestClient(t, nil)
	// FakeOllamaServer always returns {"capabilities":["tools"]} from /api/show
	err := client.CheckToolCapability(context.Background())
	require.NoError(t, err)
}

// ─── Chat ────────────────────────────────────────────────────────────────────

func TestChat_PlainTextResponse(t *testing.T) {
	turns := []testfakes.OllamaTurn{
		{Content: "I found no issues.", PromptTokens: 50, EvalTokens: 10},
	}
	client := newTestClient(t, turns)
	reg := tools.NewRegistry()
	msgs := []ollamaapi.Message{{Role: "user", Content: "Check pods"}}

	result, err := client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	require.Equal(t, "I found no issues.", result.Message.Content)
	require.Equal(t, 50, result.Usage.PromptEvalCount)
	require.Equal(t, 10, result.Usage.EvalCount)
}

func TestChat_StreamingRolePreservation(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		// Stream first chunk with role
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","content":"hello"}}` + "\n"))
		// Stream second chunk with empty role and done
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"","content":" world!"},"done":true,"prompt_eval_count":10,"eval_count":5}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	reg := tools.NewRegistry()
	msgs := []ollamaapi.Message{{Role: "user", Content: "Check pods"}}

	result, err := client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	require.Equal(t, "assistant", result.Message.Role, "assembled role must be assistant")
	require.Equal(t, "hello world!", result.Message.Content)
	require.Equal(t, 10, result.Usage.PromptEvalCount)
	require.Equal(t, 5, result.Usage.EvalCount)
}

func TestChat_ToolCallResponse(t *testing.T) {
	turns := []testfakes.OllamaTurn{
		{
			ToolCalls: []testfakes.OllamaToolCall{
				{Name: "k8s_list_unhealthy_pods", Arguments: map[string]any{"namespace": "default"}},
			},
			PromptTokens: 100,
			EvalTokens:   5,
		},
	}
	client := newTestClient(t, turns)
	reg := tools.NewRegistry()
	msgs := []ollamaapi.Message{{Role: "user", Content: "Diagnose pods"}}

	result, err := client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	require.Len(t, result.Message.ToolCalls, 1)
	require.Equal(t, "k8s_list_unhealthy_pods", result.Message.ToolCalls[0].Function.Name)
}

func TestChat_FinalTurnKeepsThinking(t *testing.T) {
	thinking := "<think>reasoning</think>answer"
	turns := []testfakes.OllamaTurn{{Content: thinking}}
	client := newTestClient(t, turns)
	reg := tools.NewRegistry()
	msgs := []ollamaapi.Message{{Role: "user", Content: "summarise"}}

	// isFinalTurn=true → thinking NOT stripped
	result, err := client.Chat(context.Background(), msgs, reg, true)
	require.NoError(t, err)
	require.Equal(t, thinking, result.Message.Content)
}

func TestChat_ToolTurnStripsThinking(t *testing.T) {
	turns := []testfakes.OllamaTurn{{Content: "<think>internal</think>actual answer"}}
	client := newTestClient(t, turns)
	reg := tools.NewRegistry()
	msgs := []ollamaapi.Message{{Role: "user", Content: "Check it"}}

	// isFinalTurn=false → thinking stripped
	result, err := client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	require.Equal(t, "actual answer", result.Message.Content)
	require.NotContains(t, result.Message.Content, "<think>")
}

func TestChat_EnableThinkingAllTurns(t *testing.T) {
	turns := []testfakes.OllamaTurn{{Content: "<think>reason</think>answer"}}
	srv := testfakes.NewFakeOllamaServer(t, turns)
	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{EnableThinkingAllTurns: true})
	require.NoError(t, err)

	reg := tools.NewRegistry()
	msgs := []ollamaapi.Message{{Role: "user", Content: "Check it"}}
	result, err := client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	// thinking is NOT stripped when EnableThinkingAllTurns=true
	require.Contains(t, result.Message.Content, "<think>")
}

// ─── AppendAssistantAndToolResults ───────────────────────────────────────────

func TestAppendAssistantAndToolResults_AppendsTool(t *testing.T) {
	msgs := []ollamaapi.Message{{Role: "user", Content: "check pods"}}
	assistant := ollamaapi.Message{Role: "assistant", Content: "calling tool"}
	results := []ollama.ToolResult{
		{Envelope: tools.Envelope{Outcome: tools.OutcomeOK, Summary: "0 unhealthy"}},
	}
	out := ollama.AppendAssistantAndToolResults(msgs, assistant, results, false, false)
	require.Len(t, out, 3) // user + assistant + tool
	require.Equal(t, "assistant", out[1].Role)
	require.Equal(t, "tool", out[2].Role)
	require.Contains(t, out[2].Content, `"outcome":"ok"`)
}

func TestAppendAssistantAndToolResults_FinalTurnPreservesThinking(t *testing.T) {
	msgs := []ollamaapi.Message{}
	assistant := ollamaapi.Message{Role: "assistant", Content: "<think>reasoning</think>answer"}
	out := ollama.AppendAssistantAndToolResults(msgs, assistant, nil, true, false)
	require.Len(t, out, 1)
	require.Contains(t, out[0].Content, "<think>")
}

func TestAppendAssistantAndToolResults_ToolTurnStripsThinking(t *testing.T) {
	msgs := []ollamaapi.Message{}
	assistant := ollamaapi.Message{Role: "assistant", Content: "<think>reasoning</think>action"}
	out := ollama.AppendAssistantAndToolResults(msgs, assistant, nil, false, false)
	require.Len(t, out, 1)
	require.Equal(t, "action", out[0].Content)
	require.NotContains(t, out[0].Content, "<think>")
}

func TestAppendAssistantAndToolResults_EnableThinkingAllTurns_ToolTurnPreservesThinking(t *testing.T) {
	msgs := []ollamaapi.Message{}
	assistant := ollamaapi.Message{Role: "assistant", Content: "<think>reasoning</think>action"}
	out := ollama.AppendAssistantAndToolResults(msgs, assistant, nil, false, true)
	require.Len(t, out, 1)
	require.Contains(t, out[0].Content, "<think>")
	require.Contains(t, out[0].Content, "action")
}

// ─── stripThinking edge cases (exercised via Chat/AppendAssistantAndToolResults) ──

func TestChat_StripThinking_UnclosedTag(t *testing.T) {
	// <think> without </think> — should strip from <think> to end of string.
	turns := []testfakes.OllamaTurn{{Content: "prefix<think>dangling"}}
	client := newTestClient(t, turns)
	reg := tools.NewRegistry()
	result, err := client.Chat(context.Background(), []ollamaapi.Message{{Role: "user", Content: "x"}}, reg, false)
	require.NoError(t, err)
	require.Equal(t, "prefix", result.Message.Content)
}

func TestChat_StripThinking_MultipleBlocks(t *testing.T) {
	turns := []testfakes.OllamaTurn{{Content: "<think>a</think>mid<think>b</think>end"}}
	client := newTestClient(t, turns)
	reg := tools.NewRegistry()
	result, err := client.Chat(context.Background(), []ollamaapi.Message{{Role: "user", Content: "x"}}, reg, false)
	require.NoError(t, err)
	require.Equal(t, "midend", result.Message.Content)
}

func TestChat_StripThinking_NoThinking(t *testing.T) {
	turns := []testfakes.OllamaTurn{{Content: "plain answer"}}
	client := newTestClient(t, turns)
	reg := tools.NewRegistry()
	result, err := client.Chat(context.Background(), []ollamaapi.Message{{Role: "user", Content: "x"}}, reg, false)
	require.NoError(t, err)
	require.Equal(t, "plain answer", result.Message.Content)
}

// ─── Inference options ────────────────────────────────────────────────────────

// newCapturingChatServer creates a minimal fake Ollama server that captures each
// /api/chat request body. It returns the server URL and a getter function that
// retrieves the last captured body. The getter is safe to call from the test
// goroutine after Chat() returns; internal synchronization prevents data races.
func newCapturingChatServer(t *testing.T) (string, func() []byte) {
	t.Helper()
	var mu sync.Mutex
	var captured []byte

	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.0.0-test"})
	})
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{}})
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"capabilities": []string{"tools"}})
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("newCapturingChatServer: decode request body: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		b, err := json.Marshal(body)
		if err != nil {
			t.Errorf("newCapturingChatServer: marshal captured body: %v", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		mu.Lock()
		captured = b
		mu.Unlock()

		w.Header().Set("Content-Type", "application/x-ndjson")
		chunk := map[string]any{"model": "test-model", "message": map[string]any{"role": "assistant", "content": "ok"}}
		b, _ = json.Marshal(chunk)
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n"))
		done := map[string]any{"model": "test-model", "done": true, "prompt_eval_count": 1, "eval_count": 1}
		b, _ = json.Marshal(done)
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL, func() []byte {
		mu.Lock()
		defer mu.Unlock()
		return captured
	}
}

func float64Ptr(v float64) *float64 { return &v }
func intPtr(v int) *int             { return &v }

func TestChat_InferenceOptionsSetInRequest(t *testing.T) {
	srvURL, getBody := newCapturingChatServer(t)
	t.Setenv("OLLAMA_HOST", srvURL)

	client, err := ollama.New("test-model", ollama.Options{
		NumCtx:        8192,
		NumPredict:    2048,
		Temperature:   float64Ptr(0.2),
		TopK:          intPtr(20),
		TopP:          float64Ptr(0.8),
		RepeatPenalty: float64Ptr(1.3),
		Seed:          42,
	})
	require.NoError(t, err)

	_, err = client.Chat(context.Background(), []ollamaapi.Message{{Role: "user", Content: "test"}}, tools.NewRegistry(), true)
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, json.Unmarshal(getBody(), &body))
	require.NotContains(t, body, "think", "final turn should leave top-level think unset")
	opts, ok := body["options"].(map[string]any)
	require.True(t, ok, "expected options in request body")
	require.InDelta(t, float64(8192), opts["num_ctx"], 0.0001)
	require.InDelta(t, float64(2048), opts["num_predict"], 0.0001)
	require.InDelta(t, 0.2, opts["temperature"], 0.0001)
	require.InDelta(t, float64(20), opts["top_k"], 0.0001)
	require.InDelta(t, 0.8, opts["top_p"], 0.0001)
	require.InDelta(t, 1.3, opts["repeat_penalty"], 0.0001)
	require.InDelta(t, float64(42), opts["seed"], 0.0001)

	// Non-final tool turn must set top-level think=false (not under options).
	_, err = client.Chat(context.Background(), []ollamaapi.Message{{Role: "user", Content: "test"}}, tools.NewRegistry(), false)
	require.NoError(t, err)
	var toolTurnBody map[string]any
	require.NoError(t, json.Unmarshal(getBody(), &toolTurnBody))
	require.Equal(t, false, toolTurnBody["think"])
	toolOpts, _ := toolTurnBody["options"].(map[string]any)
	require.NotContains(t, toolOpts, "think")
}

func TestChat_ZeroTemperatureIsIncluded(t *testing.T) {
	// temperature=0 (greedy decoding) must reach the server even though it is the
	// zero-value of float64.  Using a nil pointer means "server default"; a
	// pointer-to-zero means "explicitly greedy".
	srvURL, getBody := newCapturingChatServer(t)
	t.Setenv("OLLAMA_HOST", srvURL)

	client, err := ollama.New("test-model", ollama.Options{Temperature: float64Ptr(0)})
	require.NoError(t, err)

	_, err = client.Chat(context.Background(), []ollamaapi.Message{{Role: "user", Content: "x"}}, tools.NewRegistry(), true)
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, json.Unmarshal(getBody(), &body))
	opts, ok := body["options"].(map[string]any)
	require.True(t, ok, "expected options in request body")
	require.InDelta(t, float64(0), opts["temperature"], 0.0001, "temperature=0 must be sent for greedy decoding")
}

func TestChat_NilInferenceOptionsOmitted(t *testing.T) {
	// Options{} has nil pointers for Temperature/TopK/TopP/RepeatPenalty — those
	// keys must be absent from the request so the Ollama server uses its own
	// defaults.  NumCtx=0 and Seed=0 are also omitted by convention.
	srvURL, getBody := newCapturingChatServer(t)
	t.Setenv("OLLAMA_HOST", srvURL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	_, err = client.Chat(context.Background(), []ollamaapi.Message{{Role: "user", Content: "test"}}, tools.NewRegistry(), true)
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, json.Unmarshal(getBody(), &body))
	opts, _ := body["options"].(map[string]any)
	require.NotContains(t, opts, "num_ctx")
	require.NotContains(t, opts, "num_predict")
	require.NotContains(t, opts, "temperature")
	require.NotContains(t, opts, "top_k")
	require.NotContains(t, opts, "top_p")
	require.NotContains(t, opts, "repeat_penalty")
	require.NotContains(t, opts, "seed")
	require.NotContains(t, opts, "think")
	require.NotContains(t, body, "think")
}

// ─── buildTools (exercised via Chat which calls buildTools) ───────────────────

func TestChat_WithToolRegistry(t *testing.T) {
	turns := []testfakes.OllamaTurn{{Content: "ok"}}
	client := newTestClient(t, turns)
	reg := tools.NewRegistry()

	// Register a stub tool with a schema — buildTools must not panic.
	reg.Register(stubTool("my_tool"))

	msgs := []ollamaapi.Message{{Role: "user", Content: "test"}}
	_, err := client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
}

type trackingTool struct {
	name        string
	schemaCalls *int32
	delaySchema time.Duration
}

func (t trackingTool) Name() string        { return t.name }
func (t trackingTool) Description() string { return "tracking " + t.name }
func (t trackingTool) Schema() json.RawMessage {
	atomic.AddInt32(t.schemaCalls, 1)
	if t.delaySchema > 0 {
		time.Sleep(t.delaySchema)
	}
	return json.RawMessage(`{"type":"object"}`)
}
func (t trackingTool) Validate(_ json.RawMessage) (any, *tools.Envelope) { return struct{}{}, nil }
func (t trackingTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{Outcome: tools.OutcomeOK}, nil
}

func TestChat_ToolSchemaMemoization(t *testing.T) {
	turns := []testfakes.OllamaTurn{
		{Content: "ok 1"},
		{Content: "ok 2"},
	}
	client := newTestClient(t, turns)
	reg := tools.NewRegistry()

	var schemaCalls int32
	reg.Register(trackingTool{name: "my_tool", schemaCalls: &schemaCalls})

	msgs := []ollamaapi.Message{{Role: "user", Content: "test"}}

	// First Chat call: should call Schema() once to parse and build schemas
	_, err := client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	require.Equal(t, int32(1), atomic.LoadInt32(&schemaCalls))

	// Second Chat call: should hit the cache and NOT call Schema() again
	_, err = client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	require.Equal(t, int32(1), atomic.LoadInt32(&schemaCalls))
}

func TestChat_ToolSchemaMemoization_Concurrent(t *testing.T) {
	turns := make([]testfakes.OllamaTurn, 10)
	for i := 0; i < 10; i++ {
		turns[i] = testfakes.OllamaTurn{Content: "ok"}
	}
	client := newTestClient(t, turns)
	reg := tools.NewRegistry()

	var schemaCalls int32
	reg.Register(trackingTool{
		name:        "my_tool",
		schemaCalls: &schemaCalls,
		delaySchema: 50 * time.Millisecond,
	})

	msgs := []ollamaapi.Message{{Role: "user", Content: "test"}}

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := client.Chat(context.Background(), msgs, reg, false)
			assert.NoError(t, err)
		}()
	}
	wg.Wait()

	// Should still only have called Schema() exactly once!
	require.Equal(t, int32(1), atomic.LoadInt32(&schemaCalls))
}

func toolNamesFromRequest(t *testing.T, raw []byte) []string {
	t.Helper()
	var req struct {
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(raw, &req))
	names := make([]string, 0, len(req.Tools))
	for _, tool := range req.Tools {
		names = append(names, tool.Function.Name)
	}
	return names
}

func TestChat_ToolSchemaCacheInvalidatedOnRegister(t *testing.T) {
	srvURL, getBody := newCapturingChatServer(t)
	t.Setenv("OLLAMA_HOST", srvURL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	reg := tools.NewRegistry()
	msgs := []ollamaapi.Message{{Role: "user", Content: "test"}}

	// Empty registry is cached with count 0.
	_, err = client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	require.Empty(t, toolNamesFromRequest(t, getBody()))

	// Register first tool: cache must invalidate and send tool_a.
	var schemaCallsA int32
	reg.Register(trackingTool{name: "tool_a", schemaCalls: &schemaCallsA})
	_, err = client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	require.Equal(t, []string{"tool_a"}, toolNamesFromRequest(t, getBody()))
	require.Equal(t, int32(1), atomic.LoadInt32(&schemaCallsA))

	// Unchanged registry: cache hit must not rebuild schemas.
	_, err = client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	require.Equal(t, []string{"tool_a"}, toolNamesFromRequest(t, getBody()))
	require.Equal(t, int32(1), atomic.LoadInt32(&schemaCallsA))

	// Register second tool: cache must invalidate and send both tools.
	var schemaCallsB int32
	reg.Register(trackingTool{name: "tool_b", schemaCalls: &schemaCallsB})
	_, err = client.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	require.Equal(t, []string{"tool_a", "tool_b"}, toolNamesFromRequest(t, getBody()))
	require.Equal(t, int32(2), atomic.LoadInt32(&schemaCallsA))
	require.Equal(t, int32(1), atomic.LoadInt32(&schemaCallsB))

	// Unchanged registry again: concurrent callers must hit cache and observe both tools.
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, chatErr := client.Chat(context.Background(), msgs, reg, false)
			assert.NoError(t, chatErr)
		}()
	}
	wg.Wait()
	require.Equal(t, []string{"tool_a", "tool_b"}, toolNamesFromRequest(t, getBody()))
	require.Equal(t, int32(2), atomic.LoadInt32(&schemaCallsA))
	require.Equal(t, int32(1), atomic.LoadInt32(&schemaCallsB))
}

func TestChat_NilRegistry(t *testing.T) {
	turns := []testfakes.OllamaTurn{{Content: "ok"}}
	client := newTestClient(t, turns)
	_, err := client.Chat(context.Background(), []ollamaapi.Message{{Role: "user", Content: "test"}}, nil, true)
	require.NoError(t, err)
}

func TestChatWithOptions_IncrementalToolDispatch(t *testing.T) {
	dispatched := make(chan struct{}, 1)
	releaseDone := make(chan struct{})

	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		flush := func() {
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"slow_tool","arguments":{}}}]}}` + "\n"))
		flush()
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"slow_tool","arguments":{"namespace":"default"}}}]}}` + "\n"))
		flush()
		select {
		case <-dispatched:
		case <-time.After(2 * time.Second):
			http.Error(w, "incremental dispatch did not occur", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"model":"test-model","done":true,"prompt_eval_count":5,"eval_count":3}` + "\n"))
		flush()
		close(releaseDone)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	_, err = client.ChatWithOptions(
		context.Background(),
		[]ollamaapi.Message{{Role: "user", Content: "go"}},
		tools.NewRegistry(),
		false,
		ollama.ChatOptions{
			// assert, not require: OnToolCall is invoked from the async
			// dispatch worker goroutine (see newAsyncToolDispatch), where
			// require's FailNow would runtime.Goexit off the test goroutine
			// and mask the failure.
			OnToolCall: func(_ context.Context, tc ollamaapi.ToolCall) error {
				assert.Equal(t, "slow_tool", tc.Function.Name)
				v, ok := tc.Function.Arguments.Get("namespace")
				assert.True(t, ok)
				assert.Equal(t, "default", v)
				dispatched <- struct{}{}
				return nil
			},
		},
	)
	require.NoError(t, err)
	select {
	case <-releaseDone:
	case <-time.After(2 * time.Second):
		t.Fatal("done chunk must be sent only after incremental dispatch")
	}
}

func TestChatWithOptions_NonStreamingFallback(t *testing.T) {
	mux := http.NewServeMux()
	var streamAttempts atomic.Int32
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request body: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		stream, _ := body["stream"].(bool)
		if stream {
			streamAttempts.Add(1)
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = w.Write([]byte(`not valid json` + "\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "test-model",
			"message": map[string]any{
				"role":    "assistant",
				"content": "fallback ok",
			},
			"done":              true,
			"prompt_eval_count": 2,
			"eval_count":        1,
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	result, err := client.ChatWithOptions(
		context.Background(),
		[]ollamaapi.Message{{Role: "user", Content: "go"}},
		nil,
		false,
		ollama.ChatOptions{},
	)
	require.NoError(t, err)
	require.Equal(t, "fallback ok", result.Message.Content)
	require.Equal(t, int32(1), streamAttempts.Load())
}

func TestChatWithOptions_NoStreamFallbackWhenToolHandlerSet(t *testing.T) {
	var streamAttempts atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] == true {
			streamAttempts.Add(1)
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = w.Write([]byte(`not valid json` + "\n"))
			return
		}
		t.Error("non-streaming retry must not run when OnToolCall is set")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	_, err = client.ChatWithOptions(
		context.Background(),
		[]ollamaapi.Message{{Role: "user", Content: "go"}},
		nil,
		false,
		ollama.ChatOptions{
			OnToolCall: func(_ context.Context, _ ollamaapi.ToolCall) error { return nil },
		},
	)
	require.Error(t, err)
	require.Equal(t, int32(1), streamAttempts.Load())
}

func TestChatWithOptions_DispatchErrorAborts(t *testing.T) {
	turns := []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "fail_tool", Arguments: map[string]any{}}}},
	}
	client := newTestClient(t, turns)
	reg := tools.NewRegistry()

	_, err := client.ChatWithOptions(
		context.Background(),
		[]ollamaapi.Message{{Role: "user", Content: "go"}},
		reg,
		false,
		ollama.ChatOptions{
			OnToolCall: func(_ context.Context, _ ollamaapi.ToolCall) error {
				return context.Canceled
			},
		},
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "tool dispatch")
}

func TestChatWithOptions_OnStreamChunkWithoutToolHandler(t *testing.T) {
	var chunks atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","content":"hi"}}` + "\n"))
		_, _ = w.Write([]byte(`{"model":"test-model","done":true,"prompt_eval_count":1,"eval_count":1}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	_, err = client.ChatWithOptions(
		context.Background(),
		[]ollamaapi.Message{{Role: "user", Content: "go"}},
		nil,
		false,
		ollama.ChatOptions{
			OnStreamChunk: func() error {
				chunks.Add(1)
				return nil
			},
		},
	)
	require.NoError(t, err)
	require.Equal(t, int32(1), chunks.Load())
}

func TestChatWithOptions_StreamHookErrorAborts(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","content":"hi"}}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	_, err = client.ChatWithOptions(
		context.Background(),
		[]ollamaapi.Message{{Role: "user", Content: "go"}},
		nil,
		false,
		ollama.ChatOptions{
			OnStreamChunk: func() error { return context.Canceled },
		},
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "chat")
}

// ─── Close ────────────────────────────────────────────────────────────────────

func TestClose_ReleasesIdleConnections(t *testing.T) {
	var newConns, closedConns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[]}`))
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			newConns.Add(1)
		case http.StateClosed:
			closedConns.Add(1)
		case http.StateActive, http.StateIdle, http.StateHijacked:
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	require.NoError(t, client.Ping(context.Background()))
	require.Equal(t, int32(1), newConns.Load())
	require.Equal(t, int32(0), closedConns.Load())

	client.Close()
	require.Eventually(t, func() bool {
		return closedConns.Load() >= 1
	}, 2*time.Second, 10*time.Millisecond)

	// Close is idempotent, nil-safe, and allows subsequent requests on a new connection.
	client.Close()
	var nilClient *ollama.Client
	nilClient.Close()

	require.NoError(t, client.Ping(context.Background()))
	require.GreaterOrEqual(t, newConns.Load(), int32(2))
	client.Close()
}

type trackingRoundTripper struct {
	base           http.RoundTripper
	closeIdleCalls atomic.Int32
}

func (tr *trackingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return tr.base.RoundTrip(req)
}

func (tr *trackingRoundTripper) CloseIdleConnections() {
	tr.closeIdleCalls.Add(1)
}

func TestClose_SharedTransportFallbackDoesNotCloseIdleConnections(t *testing.T) {
	orig := http.DefaultTransport
	wrapped := &trackingRoundTripper{base: orig}
	http.DefaultTransport = wrapped
	t.Cleanup(func() {
		http.DefaultTransport = orig
	})

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	client.Close()
	require.Equal(t, int32(0), wrapped.closeIdleCalls.Load())
}

// ─── stub tool ────────────────────────────────────────────────────────────────

type stubtool struct{ name string }

func stubTool(name string) tools.Tool { return stubtool{name} }

func (s stubtool) Name() string                                      { return s.name }
func (s stubtool) Description() string                               { return "stub for " + s.name }
func (s stubtool) Schema() json.RawMessage                           { return json.RawMessage(`{"type":"object"}`) }
func (s stubtool) Validate(_ json.RawMessage) (any, *tools.Envelope) { return struct{}{}, nil }
func (s stubtool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{Outcome: tools.OutcomeOK}, nil
}
