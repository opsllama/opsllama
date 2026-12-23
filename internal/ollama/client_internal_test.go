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

package ollama

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	// assert (not require) is required for assertions made inside spawned
	// goroutines: require calls FailNow, which is runtime.Goexit and must only
	// run on the test goroutine. See TestClient_GetTools_Concurrency.
	"github.com/stretchr/testify/assert" //nolint:depguard
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/tools"
)

func TestChatStream_IngestErrorAfterHandlerFailure(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"echo","arguments":{"k":"v"}}}]}}` + "\n"))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		time.Sleep(100 * time.Millisecond)
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":1,"name":"echo","arguments":{"k":"v2"}}}]}}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	_, err = client.chatStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		tools.NewRegistry(),
		false,
		llm.ChatOptions{
			OnToolCall: func(_ context.Context, _ llm.ToolCall) error {
				return context.Canceled
			},
		},
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "tool dispatch")
}

func TestChatNonStream_TwoToolIngestError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "test-model",
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{
					{"function": map[string]any{"index": 0, "name": "echo", "arguments": map[string]any{"a": 1}}},
					{"function": map[string]any{"index": 1, "name": "echo", "arguments": map[string]any{"b": 2}}},
				},
			},
			"done": true,
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	_, err = client.chatNonStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		nil,
		false,
		llm.ChatOptions{
			OnToolCall: func(_ context.Context, _ llm.ToolCall) error {
				return context.Canceled
			},
		},
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "tool dispatch")
}

func TestChatStream_StreamErrorAfterAsyncDispatchFailure(t *testing.T) {
	var hookCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"echo","arguments":{"k":"v"}}}]}}` + "\n"))
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","content":"more"}}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	_, err = client.chatStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		tools.NewRegistry(),
		false,
		llm.ChatOptions{
			OnToolCall: func(_ context.Context, _ llm.ToolCall) error {
				return context.Canceled
			},
			OnStreamChunk: func() error {
				if hookCalls.Add(1) > 1 {
					return context.Canceled
				}
				return nil
			},
		},
	)
	require.Error(t, err)
}

func TestChatWithOptions_FallbackToNonStream(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["stream"] == true {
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

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	result, err := client.ChatWithOptions(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		nil,
		false,
		llm.ChatOptions{},
	)
	require.NoError(t, err)
	require.Equal(t, "fallback ok", result.Message.Content)
}

func TestChatStream_WithoutHandlerReassemblesToolCalls(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"name":"echo","arguments":{"k":"v"}}}]}}` + "\n"))
		_, _ = w.Write([]byte(`{"model":"test-model","done":true,"prompt_eval_count":1,"eval_count":1}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	result, err := client.chatStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		tools.NewRegistry(),
		false,
		llm.ChatOptions{},
	)
	require.NoError(t, err)
	require.Len(t, result.Message.ToolCalls, 1)
	require.Equal(t, "echo", result.Message.ToolCalls[0].Name)
}

func TestChatStream_WithoutHandlerReassemblesMultiChunkToolCalls(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"echo"}}]}}` + "\n"))
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"arguments":{"k":"v"}}}]}}` + "\n"))
		_, _ = w.Write([]byte(`{"model":"test-model","done":true,"prompt_eval_count":1,"eval_count":1}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	result, err := client.chatStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		tools.NewRegistry(),
		true,
		llm.ChatOptions{},
	)
	require.NoError(t, err)
	require.Len(t, result.Message.ToolCalls, 1)
	require.Equal(t, "echo", result.Message.ToolCalls[0].Name)
	var args map[string]any
	require.NoError(t, json.Unmarshal(result.Message.ToolCalls[0].Arguments, &args))
	require.Equal(t, "v", args["k"])
}

func TestChatNonStream_IngestError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "test-model",
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{{
					"function": map[string]any{
						"name":      "echo",
						"arguments": map[string]any{},
					},
				}},
			},
			"done": true,
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	_, err = client.chatNonStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		nil,
		false,
		llm.ChatOptions{
			OnToolCall: func(_ context.Context, _ llm.ToolCall) error {
				return context.Canceled
			},
		},
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "tool dispatch")
}

func TestChatNonStream_DispatchesTools(t *testing.T) {
	var dispatched atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if stream, ok := body["stream"].(bool); !ok || stream {
			t.Errorf("expected non-stream request, got %#v", body["stream"])
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "test-model",
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{{
					"function": map[string]any{
						"name":      "echo",
						"arguments": map[string]any{"k": "v"},
					},
				}},
			},
			"done":              true,
			"prompt_eval_count": 3,
			"eval_count":        2,
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	result, err := client.chatNonStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		tools.NewRegistry(),
		false,
		llm.ChatOptions{
			// assert, not require: OnToolCall is invoked from the async
			// dispatch worker goroutine (see newAsyncToolDispatch), where
			// require's FailNow would runtime.Goexit off the test goroutine
			// and mask the failure.
			OnToolCall: func(_ context.Context, tc llm.ToolCall) error {
				assert.Equal(t, "echo", tc.Name)
				dispatched.Add(1)
				return nil
			},
		},
	)
	require.NoError(t, err)
	require.Equal(t, int32(1), dispatched.Load())
	require.Len(t, result.Message.ToolCalls, 1)
}

func TestChatStream_DoneFlushErrorAfterHandlerFailure(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"echo","arguments":{"k":"v"}}}]}}` + "\n"))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		time.Sleep(100 * time.Millisecond)
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":1,"name":"ping","arguments":{}}}]}}` + "\n"))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		_, _ = w.Write([]byte(`{"model":"test-model","done":true,"prompt_eval_count":1,"eval_count":1}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	_, err = client.chatStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		tools.NewRegistry(),
		false,
		llm.ChatOptions{
			OnToolCall: func(_ context.Context, _ llm.ToolCall) error {
				return context.Canceled
			},
		},
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "tool dispatch")
}

func TestChatStream_IngestFailsOnDoneFlush(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"ping","arguments":{}}}]}}` + "\n"))
		_, _ = w.Write([]byte(`{"model":"test-model","done":true,"prompt_eval_count":1,"eval_count":1}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	_, err = client.chatStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		tools.NewRegistry(),
		false,
		llm.ChatOptions{
			OnToolCall: func(_ context.Context, _ llm.ToolCall) error {
				return context.Canceled
			},
		},
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "tool dispatch")
}

func TestChatStream_DoneChunkFlushesZeroArgTool(t *testing.T) {
	var dispatched atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"ping","arguments":{}}}]}}` + "\n"))
		_, _ = w.Write([]byte(`{"model":"test-model","done":true,"prompt_eval_count":1,"eval_count":1}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	_, err = client.chatStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		tools.NewRegistry(),
		false,
		llm.ChatOptions{
			OnToolCall: func(_ context.Context, tc llm.ToolCall) error {
				if tc.Name == "ping" {
					dispatched.Add(1)
				}
				return nil
			},
		},
	)
	require.NoError(t, err)
	require.Equal(t, int32(1), dispatched.Load())
}

func TestChatNonStream_ChatError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	_, err = client.chatNonStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		nil,
		false,
		llm.ChatOptions{},
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "non-streaming")
}

func TestChatStream_StreamHookErrorWithToolHandler(t *testing.T) {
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

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	_, err = client.chatStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		nil,
		false,
		llm.ChatOptions{
			OnToolCall: func(_ context.Context, _ llm.ToolCall) error { return nil },
			OnStreamChunk: func() error {
				return context.Canceled
			},
		},
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "chat")
}

func TestChatStream_DispatchErrorDuringStream(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"function":{"index":0,"name":"echo","arguments":{"k":"v"}}}]}}` + "\n"))
		_, _ = w.Write([]byte(`{"model":"test-model","done":true}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	_, err = client.chatStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		tools.NewRegistry(),
		false,
		llm.ChatOptions{
			OnToolCall: func(_ context.Context, _ llm.ToolCall) error {
				return context.Canceled
			},
		},
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "tool dispatch")
}

func TestChatNonStream_DispatchWaitError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version": "0.0.0-test"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "test-model",
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{{
					"function": map[string]any{
						"name":      "echo",
						"arguments": map[string]any{},
					},
				}},
			},
			"done": true,
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	client, err := New("test-model", Options{})
	require.NoError(t, err)

	_, err = client.chatNonStream(
		context.Background(),
		[]llm.Message{{Role: "user", Content: "go"}},
		nil,
		false,
		llm.ChatOptions{
			OnToolCall: func(_ context.Context, _ llm.ToolCall) error {
				return context.Canceled
			},
		},
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "tool dispatch")
}

type internalStubTool struct {
	name string
}

func (t *internalStubTool) Name() string                                      { return t.name }
func (t *internalStubTool) Description() string                               { return "stub " + t.name }
func (t *internalStubTool) Schema() json.RawMessage                           { return json.RawMessage(`{"type":"object"}`) }
func (t *internalStubTool) Validate(_ json.RawMessage) (any, *tools.Envelope) { return struct{}{}, nil }
func (t *internalStubTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{Outcome: tools.OutcomeOK}, nil
}

func TestBuildTools_NilRegistry(t *testing.T) {
	require.Nil(t, buildOllamaTools(nil))
	require.Nil(t, toOllamaMessages(nil))

	client, err := New("test-model", Options{})
	require.NoError(t, err)
	require.Nil(t, client.getTools(nil))
}

func TestClient_GetTools_Concurrency(t *testing.T) {
	client, err := New("test-model", Options{})
	require.NoError(t, err)

	reg := tools.NewRegistry()
	reg.Register(&internalStubTool{name: "my_tool"})

	var wg sync.WaitGroup
	const numGoroutines = 500
	start := make(chan struct{})
	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res := client.getTools(reg)
			assert.NotNil(t, res)
		}()
	}
	close(start)
	wg.Wait()
}

func TestClient_GetTools_InvalidatesOnRegister(t *testing.T) {
	client, err := New("test-model", Options{})
	require.NoError(t, err)

	reg := tools.NewRegistry()

	empty := client.getTools(reg)
	require.Empty(t, empty)

	reg.Register(&internalStubTool{name: "first_tool"})
	first := client.getTools(reg)
	require.Len(t, first, 1)
	require.Equal(t, "first_tool", first[0].Function.Name)

	// Cache hit must return the exact same backing slice (zero allocation).
	firstHit := client.getTools(reg)
	require.Len(t, firstHit, 1)
	require.Same(t, &first[0], &firstHit[0])

	reg.Register(&internalStubTool{name: "second_tool"})
	second := client.getTools(reg)
	require.Len(t, second, 2)
	require.Equal(t, "first_tool", second[0].Function.Name)
	require.Equal(t, "second_tool", second[1].Function.Name)

	// Concurrent callers after invalidation must all observe the rebuilt slice.
	var wg sync.WaitGroup
	const numGoroutines = 100
	start := make(chan struct{})
	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res := client.getTools(reg)
			assert.Len(t, res, 2)
			if len(res) == 2 {
				assert.Same(t, &second[0], &res[0])
			}
		}()
	}
	close(start)
	wg.Wait()
}
