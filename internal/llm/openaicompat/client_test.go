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

package openaicompat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/tools"
)

type stubTool struct {
	name string
}

func (s stubTool) Name() string        { return s.name }
func (s stubTool) Description() string { return "stub tool" }
func (s stubTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"namespace":{"type":"string"}}}`)
}
func (s stubTool) Validate(_ json.RawMessage) (any, *tools.Envelope) { return nil, nil }
func (s stubTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{}, nil
}

func TestNew_BaseURLNormalization(t *testing.T) {
	t.Parallel()

	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\ndata: [DONE]\n")
	}))
	defer srv.Close()

	suffixes := []string{"", "/", "/v1", "/v1/"}
	for _, sfx := range suffixes {
		c, err := New(Config{
			Profile: ProfileVLLM,
			BaseURL: srv.URL + sfx,
			Model:   "test-model",
		})
		require.NoError(t, err)
		defer c.Close()

		_, err = c.Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, nil, true)
		require.NoError(t, err)
	}

	require.Len(t, gotPaths, 4)
	for _, p := range gotPaths {
		require.Equal(t, "/v1/chat/completions", p)
	}
}

func TestNew_RejectsCommercialHostAndEmptyModel(t *testing.T) {
	t.Parallel()

	_, err := New(Config{
		Profile: ProfileVLLM,
		BaseURL: "https://api.openai.com",
		Model:   "gpt-4o",
	})
	require.Error(t, err)
	require.ErrorIs(t, err, ErrBlockedCommercialHost)

	_, err = New(Config{
		Profile: ProfileVLLM,
		BaseURL: "http://localhost:8000",
		Model:   "",
	})
	require.Error(t, err)

	_, err = New(Config{
		BaseURL: "http://localhost:8000",
		Model:   "m",
	})
	require.Error(t, err)
}

func TestClient_ChatRequestPayload(t *testing.T) {
	t.Parallel()

	var payloads []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		payloads = append(payloads, body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"}}]}\ndata: [DONE]\n")
	}))
	defer srv.Close()

	temp := 0.2
	topP := 0.8
	topK := 32
	rep := 1.15
	c, err := New(Config{
		Profile: ProfileLlamaCpp,
		BaseURL: srv.URL,
		Model:   "qwen3.5",
		Options: llm.Options{
			NumPredict:    1024,
			Temperature:   &temp,
			TopP:          &topP,
			TopK:          &topK,
			RepeatPenalty: &rep,
			Seed:          7,
		},
	})
	require.NoError(t, err)
	defer c.Close()

	reg := tools.NewRegistry()
	reg.Register(stubTool{name: "list_pods"})

	msgs := []llm.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "check"},
		{
			Role: "assistant",
			ToolCalls: []llm.ToolCall{
				{ID: "call_1", Name: "list_pods", Arguments: json.RawMessage(`{"namespace":"default"}`)},
			},
		},
		{Role: "tool", ToolCallID: "call_1", ToolName: "list_pods", Content: `{"ok":true}`},
	}

	// Tool turn (thinking disabled).
	_, err = c.Chat(context.Background(), msgs, reg, false)
	require.NoError(t, err)
	// Final turn (thinking enabled -> chat_template_kwargs omitted).
	_, err = c.Chat(context.Background(), msgs, reg, true)
	require.NoError(t, err)

	require.Len(t, payloads, 2)
	toolTurn := payloads[0]
	require.Equal(t, "qwen3.5", toolTurn["model"])
	require.Equal(t, true, toolTurn["stream"])
	require.Equal(t, map[string]any{"include_usage": true}, toolTurn["stream_options"])
	require.Equal(t, map[string]any{"enable_thinking": false}, toolTurn["chat_template_kwargs"])
	require.InDelta(t, 1024, toolTurn["max_tokens"], 0)
	require.InDelta(t, 0.2, toolTurn["temperature"], 0.001)
	require.InDelta(t, 0.8, toolTurn["top_p"], 0.001)
	require.InDelta(t, 32, toolTurn["top_k"], 0)
	require.InDelta(t, 1.15, toolTurn["repeat_penalty"], 0.001)
	require.InDelta(t, 7, toolTurn["seed"], 0)

	// Verify strict message formatting.
	wireMsgs, ok := toolTurn["messages"].([]any)
	require.True(t, ok)
	require.Len(t, wireMsgs, 4)

	asstMsg := wireMsgs[2].(map[string]any)
	_, hasContent := asstMsg["content"]
	require.False(t, hasContent)
	tcs := asstMsg["tool_calls"].([]any)
	tc0 := tcs[0].(map[string]any)
	require.Equal(t, "call_1", tc0["id"])
	require.Equal(t, "function", tc0["type"])
	fn0 := tc0["function"].(map[string]any)
	require.Equal(t, "list_pods", fn0["name"])
	argStr, isStr := fn0["arguments"].(string)
	require.True(t, isStr, "arguments must be a JSON-encoded string")
	require.JSONEq(t, `{"namespace":"default"}`, argStr)

	toolMsg := wireMsgs[3].(map[string]any)
	require.Equal(t, "tool", toolMsg["role"])
	require.Equal(t, "call_1", toolMsg["tool_call_id"])
	require.Equal(t, "list_pods", toolMsg["name"])

	// Verify no "strict": true on tool schemas.
	wireTools := toolTurn["tools"].([]any)
	fnSchema := wireTools[0].(map[string]any)["function"].(map[string]any)
	_, hasStrict := fnSchema["strict"]
	require.False(t, hasStrict)

	// Final turn omits chat_template_kwargs.
	_, hasKwargs := payloads[1]["chat_template_kwargs"]
	require.False(t, hasKwargs)
}

func TestClient_AuthHeaderAndErrorScrubbing(t *testing.T) {
	t.Parallel()

	const secret = "sk-local-super-secret-999" //nolint:gosec // G101: synthetic test token for error scrubbing verification.
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "upstream rejected token "+secret)
	}))
	defer srv.Close()

	c, err := New(Config{
		Profile: ProfileVLLM,
		BaseURL: srv.URL,
		Model:   "m",
		APIKey:  secret,
	})
	require.NoError(t, err)
	defer c.Close()

	_, err = c.Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, nil, true)
	require.Error(t, err)
	require.Equal(t, "Bearer "+secret, gotAuth)
	require.NotContains(t, err.Error(), secret)
	require.Contains(t, err.Error(), "[REDACTED]")
}

func TestClient_NonStreamFallbackOnStreamOptions400(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if body["stream"] == true {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"unknown field stream_options"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"fallback ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":3}}`)
	}))
	defer srv.Close()

	c, err := New(Config{
		Profile: ProfileVLLM,
		BaseURL: srv.URL,
		Model:   "m",
	})
	require.NoError(t, err)
	defer c.Close()

	// OnToolCall == nil -> falls back cleanly to non-streaming.
	res, err := c.Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, nil, true)
	require.NoError(t, err)
	require.Equal(t, "fallback ok", res.Message.Content)
	require.Equal(t, 10, res.Usage.PromptEvalCount)
	require.Equal(t, 3, res.Usage.EvalCount)

	// OnToolCall != nil -> MUST NOT fall back.
	_, err = c.ChatWithOptions(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, nil, true, llm.ChatOptions{
		OnToolCall: func(_ context.Context, _ llm.ToolCall) error { return nil },
	})
	require.Error(t, err)
	require.Contains(t, strings.ToLower(err.Error()), "stream_options")
}

func TestClient_VLLM_PingVersionInspectCheckTool(t *testing.T) {
	t.Parallel()

	versionStatus := http.StatusOK
	modelID := "Qwen/Qwen3-8B"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"`+modelID+`","max_model_len":32768}]}`)
		case "/version":
			w.WriteHeader(versionStatus)
			if versionStatus == http.StatusOK {
				_, _ = io.WriteString(w, `{"version":"0.8.5"}`)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Profile: ProfileVLLM, BaseURL: srv.URL, Model: modelID})
	require.NoError(t, err)
	defer c.Close()

	require.Equal(t, "vllm", c.Backend())
	require.Equal(t, modelID, c.Model())
	require.NoError(t, c.Ping(context.Background()))

	ver, err := c.Version(context.Background())
	require.NoError(t, err)
	require.Equal(t, "0.8.5", ver)

	info, err := c.InspectModel(context.Background())
	require.NoError(t, err)
	require.Equal(t, 32768, info.ServingContextLength)
	require.Equal(t, llm.ToolSupportUnknown, info.ToolSupport)
	require.NoError(t, c.CheckToolCapability(context.Background()))

	// /version 404 falls back to "unknown".
	versionStatus = http.StatusNotFound
	ver, err = c.Version(context.Background())
	require.NoError(t, err)
	require.Equal(t, "unknown", ver)

	// Missing model returns llm.ErrModelNotFound.
	missing, err := New(Config{Profile: ProfileVLLM, BaseURL: srv.URL, Model: "does-not-exist"})
	require.NoError(t, err)
	defer missing.Close()
	_, err = missing.InspectModel(context.Background())
	require.ErrorIs(t, err, llm.ErrModelNotFound)

	// Unreachable returns llm.ErrUnreachable.
	srv.Close()
	err = c.Ping(context.Background())
	require.ErrorIs(t, err, llm.ErrUnreachable)
}

func TestClient_LlamaCpp_PingVersionInspectCheckTool(t *testing.T) {
	t.Parallel()

	healthStatus := http.StatusOK
	propsStatus := http.StatusOK
	propsBody := `{"default_generation_settings":{"n_ctx":16384},"chat_template_caps":{"supports_tools":true},"build_info":"b5123"}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(healthStatus)
		case "/props":
			w.WriteHeader(propsStatus)
			if propsStatus == http.StatusOK {
				_, _ = io.WriteString(w, propsBody)
			}
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"qwen3.5","meta":{"n_ctx_train":131072}}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Profile: ProfileLlamaCpp, BaseURL: srv.URL, Model: "qwen3.5"})
	require.NoError(t, err)
	defer c.Close()

	require.NoError(t, c.Ping(context.Background()))
	ver, err := c.Version(context.Background())
	require.NoError(t, err)
	require.Equal(t, "b5123", ver)

	// supports_tools: true.
	info, err := c.InspectModel(context.Background())
	require.NoError(t, err)
	require.Equal(t, 16384, info.ServingContextLength)
	require.Equal(t, 131072, info.ModelContextLength)
	require.Equal(t, llm.ToolSupportYes, info.ToolSupport)
	require.NoError(t, c.CheckToolCapability(context.Background()))

	// supports_tools: false -> CheckToolCapability returns ErrNoToolSupport.
	propsBody = `{"default_generation_settings":{"n_ctx":16384},"chat_template_caps":{"supports_tools":false},"build_info":"b5123"}`
	info, err = c.InspectModel(context.Background())
	require.NoError(t, err)
	require.Equal(t, llm.ToolSupportNo, info.ToolSupport)
	require.ErrorIs(t, c.CheckToolCapability(context.Background()), llm.ErrNoToolSupport)

	// supports_tools omitted -> ToolSupportUnknown, CheckToolCapability nil.
	propsBody = `{"default_generation_settings":{"n_ctx":16384},"build_info":"b5123"}`
	info, err = c.InspectModel(context.Background())
	require.NoError(t, err)
	require.Equal(t, llm.ToolSupportUnknown, info.ToolSupport)
	require.NoError(t, c.CheckToolCapability(context.Background()))

	// /health 404 falls back to /v1/models.
	healthStatus = http.StatusNotFound
	require.NoError(t, c.Ping(context.Background()))

	// /props 404 gracefully falls back to /v1/models.
	propsStatus = http.StatusNotFound
	info, err = c.InspectModel(context.Background())
	require.NoError(t, err)
	require.Equal(t, llm.ToolSupportUnknown, info.ToolSupport)
}

func TestClient_Close_OwnsTransport(t *testing.T) {
	t.Parallel()

	var nilClient *Client
	nilClient.Close()

	owned, err := New(Config{Profile: ProfileVLLM, BaseURL: "http://localhost:8000", Model: "m"})
	require.NoError(t, err)
	require.True(t, owned.ownsTransport)
	owned.Close()
	owned.Close()

	custom := &http.Client{}
	borrowed, err := New(Config{Profile: ProfileVLLM, BaseURL: "http://localhost:8000", Model: "m", HTTPClient: custom})
	require.NoError(t, err)
	require.False(t, borrowed.ownsTransport)
	borrowed.Close()
}

func TestClient_DefaultHostProxyAndNumCtx(t *testing.T) {
	t.Parallel()

	c, err := New(Config{
		Profile: ProfileVLLM,
		Model:   "m",
		Options: llm.Options{NumCtx: 65536},
	})
	require.NoError(t, err)
	defer c.Close()
	require.Equal(t, ProfileVLLM.DefaultHost, c.baseURL)
	require.Equal(t, 65536, c.NumCtx())

	proxied, err := New(Config{
		Profile:  ProfileLlamaCpp,
		BaseURL:  "http://127.0.0.1:8080",
		Model:    "m",
		ProxyURL: "http://127.0.0.1:3128",
	})
	require.NoError(t, err)
	defer proxied.Close()
	require.True(t, proxied.ownsTransport)

	_, err = New(Config{
		Profile:  ProfileLlamaCpp,
		BaseURL:  "http://127.0.0.1:8080",
		Model:    "m",
		ProxyURL: "ftp://bad-proxy",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "proxy client")
}

func TestClient_NonStreamToolCallsAndErrorPaths(t *testing.T) {
	t.Parallel()

	mode := "tool_ok"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["stream"] == true {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"stream not supported"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch mode {
			case "tool_ok":
				_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"<think>t</think>ok","tool_calls":[{"id":"","type":"function","function":{"name":"list_pods","arguments":""}}]}}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`)
			case "bad_tool_json":
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"list_pods","arguments":"{bad"}}]}}`)
			case "empty_choices":
				_, _ = io.WriteString(w, `{"choices":[]}`)
			case "bad_json":
				_, _ = io.WriteString(w, `{not-json`)
			case "http_500":
				w.WriteHeader(http.StatusInternalServerError)
			}
		case "/health":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/props":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{bad-props`)
		case "/v1/models":
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Profile: ProfileVLLM, BaseURL: srv.URL, Model: "m"})
	require.NoError(t, err)
	defer c.Close()

	res, err := c.Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, nil, false)
	require.NoError(t, err)
	require.Equal(t, "assistant", res.Message.Role)
	require.Equal(t, "ok", res.Message.Content)
	require.Len(t, res.Message.ToolCalls, 1)
	require.Equal(t, "call_0", res.Message.ToolCalls[0].ID)
	require.JSONEq(t, "{}", string(res.Message.ToolCalls[0].Arguments))

	for _, m := range []string{"bad_tool_json", "empty_choices", "bad_json", "http_500"} {
		mode = m
		_, err = c.Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, nil, true)
		require.Error(t, err, "mode %s should fail", m)
	}

	require.ErrorIs(t, c.Ping(context.Background()), llm.ErrUnreachable)
	_, err = c.Version(context.Background())
	require.ErrorIs(t, err, llm.ErrUnreachable)
	_, err = c.InspectModel(context.Background())
	require.ErrorIs(t, err, llm.ErrUnreachable)
	require.ErrorIs(t, c.CheckToolCapability(context.Background()), llm.ErrUnreachable)

	lc, err := New(Config{Profile: ProfileLlamaCpp, BaseURL: srv.URL, Model: "m"})
	require.NoError(t, err)
	defer lc.Close()
	require.ErrorIs(t, lc.Ping(context.Background()), llm.ErrUnreachable)
	_, err = lc.InspectModel(context.Background())
	require.ErrorIs(t, err, llm.ErrUnreachable)

	require.Nil(t, buildOpenAITools(nil))
	require.NoError(t, c.scrubErr(nil))
}

func TestClient_LlamaCpp_MissingModelAndBadModelsJSON(t *testing.T) {
	t.Parallel()

	modelsBody := `{"data":[{"id":"other-model"}]}`
	propsStatus := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			w.WriteHeader(propsStatus)
			if propsStatus == http.StatusOK {
				_, _ = io.WriteString(w, `{"default_generation_settings":{"n_ctx":8192}}`)
			}
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, modelsBody)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Profile: ProfileLlamaCpp, BaseURL: srv.URL, Model: "wanted"})
	require.NoError(t, err)
	defer c.Close()

	_, err = c.InspectModel(context.Background())
	require.ErrorIs(t, err, llm.ErrModelNotFound)

	modelsBody = `{bad-json`
	_, err = c.InspectModel(context.Background())
	require.NoError(t, err, "props succeeded so InspectModel degrades gracefully when /v1/models fails")

	propsStatus = http.StatusInternalServerError
	_, err = c.InspectModel(context.Background())
	require.Error(t, err)
}

func TestClient_TransportNonCloneableAndModelsNon200(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	c, err := New(Config{Profile: ProfileVLLM, BaseURL: srv.URL, Model: "m"})
	require.NoError(t, err)
	defer c.Close()

	_, err = c.fetchModels(context.Background())
	require.ErrorIs(t, err, llm.ErrUnreachable)

	errNoBody := &httpStatusError{statusCode: http.StatusBadGateway}
	require.Equal(t, "openaicompat: HTTP 502", errNoBody.Error())

	_, err = c.Chat(context.Background(), []llm.Message{{Role: "user", Content: "hi"}}, nil, true)
	require.Error(t, err)

	// Assistant message with both content and tool calls preserves content.
	wm := toWireMessage(llm.Message{
		Role:    "assistant",
		Content: "calling tool",
		ToolCalls: []llm.ToolCall{
			{ID: "id1", Name: "fn", Arguments: nil},
		},
	})
	require.NotNil(t, wm.Content)
	require.Equal(t, "calling tool", *wm.Content)
	require.Len(t, wm.ToolCalls, 1)
	require.JSONEq(t, "{}", wm.ToolCalls[0].Function.Arguments)

	// Non-streaming tool call without role or with empty response check.
	res, err := mapChatResponse(chatResponse{
		Choices: []struct {
			Message struct {
				Role      string         `json:"role"`
				Content   string         `json:"content"`
				ToolCalls []wireToolCall `json:"tool_calls"`
			} `json:"message"`
		}{{Message: struct {
			Role      string         `json:"role"`
			Content   string         `json:"content"`
			ToolCalls []wireToolCall `json:"tool_calls"`
		}{Content: "hi"}}},
	}, true)
	require.NoError(t, err)
	require.Equal(t, "assistant", res.Message.Role)

	// Missing function name in non-streaming tool call returns explicit error.
	_, err = mapWireToolCalls([]wireToolCall{
		{ID: "c0", Type: "function", Function: wireToolCallFunc{Name: "   ", Arguments: "{}"}},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "tool call at index 0 has missing function name")

	// chatNonStream scrubs secrets echoed in mapChatResponse errors.
	const fakeKey = "sk-nonstream-secret-token-123456" //nolint:gosec // synthetic test value
	scrubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"c0","type":"function","function":{"name":"bad-%s","arguments":"{not-json"}}]}}]}`, fakeKey)
	}))
	t.Cleanup(scrubSrv.Close)
	sc, err := New(Config{
		Profile: ProfileVLLM,
		BaseURL: scrubSrv.URL,
		Model:   "m",
		APIKey:  fakeKey,
	})
	require.NoError(t, err)
	t.Cleanup(sc.Close)
	_, err = sc.chatNonStream(context.Background(), nil, nil, false)
	require.Error(t, err)
	require.NotContains(t, err.Error(), fakeKey)

	// Invalid JSON args in mapChatResponse returns error.
	_, err = mapChatResponse(chatResponse{
		Choices: []struct {
			Message struct {
				Role      string         `json:"role"`
				Content   string         `json:"content"`
				ToolCalls []wireToolCall `json:"tool_calls"`
			} `json:"message"`
		}{{Message: struct {
			Role      string         `json:"role"`
			Content   string         `json:"content"`
			ToolCalls []wireToolCall `json:"tool_calls"`
		}{ToolCalls: []wireToolCall{{ID: "c0", Type: "function", Function: wireToolCallFunc{Name: "fn", Arguments: "{bad"}}}}}},
	}, true)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid JSON arguments")
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClient_LowLevelErrorBranches(t *testing.T) {
	// Invalid baseURL triggers newRequest / doGet / fetchModels / fetchLlamaCppProps / postChat errors.
	cBad := &Client{
		profile:    ProfileLlamaCpp,
		baseURL:    "http://[::1]:namedport",
		model:      "m",
		httpClient: &http.Client{},
		toolCache:  llm.NewSchemaCache(buildOpenAITools),
	}
	_, err := cBad.newRequest(context.Background(), http.MethodGet, "/x", nil)
	require.Error(t, err)
	_, _, err = cBad.doGet(context.Background(), "/x")
	require.Error(t, err)
	require.ErrorIs(t, cBad.Ping(context.Background()), llm.ErrUnreachable)
	_, err = cBad.fetchModels(context.Background())
	require.ErrorIs(t, err, llm.ErrUnreachable)
	_, _, err = cBad.fetchLlamaCppProps(context.Background())
	require.Error(t, err)
	resp, err := cBad.postChat(context.Background(), chatRequest{Model: "m"})
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)

	// Read error in doGet body.
	cReadErr := &Client{
		profile: ProfileVLLM,
		baseURL: "http://127.0.0.1:8000",
		model:   "m",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(errReader{err: io.ErrUnexpectedEOF}),
				}, nil
			}),
		},
		toolCache: llm.NewSchemaCache(buildOpenAITools),
	}
	_, _, err = cReadErr.doGet(context.Background(), "/v1/models")
	require.Error(t, err)

	resp, err = cReadErr.postChat(context.Background(), chatRequest{Model: "m"})
	require.NoError(t, err)
	if resp != nil {
		_ = resp.Body.Close()
	}

	cNetErr := &Client{
		profile: ProfileVLLM,
		baseURL: "http://127.0.0.1:8000",
		model:   "m",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return nil, io.EOF
			}),
		},
		toolCache: llm.NewSchemaCache(buildOpenAITools),
	}
	resp, err = cNetErr.postChat(context.Background(), chatRequest{Model: "m"})
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
}

func TestBuildHTTPClient_NonCloneableDefaultTransport(t *testing.T) {
	prev := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prev })
	http.DefaultTransport = roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return nil, io.EOF
	})
	client, owns, err := buildHTTPClient(nil, "")
	require.NoError(t, err)
	require.NotNil(t, client)
	require.False(t, owns)
}
