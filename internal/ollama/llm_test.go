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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/ollama"
)

func TestClient_ImplementsLLMClient(t *testing.T) {
	var _ llm.Client = (*ollama.Client)(nil)
	client := newTestClient(t, nil)
	require.Equal(t, "ollama", client.Backend())
}

func TestClient_Chat_ForwardsToolCallIDAndToolName(t *testing.T) {
	srvURL, getBody := newCapturingChatServer(t)
	t.Setenv("OLLAMA_HOST", srvURL)

	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	msgs := []llm.Message{
		{Role: "user", Content: "check"},
		{
			Role: "assistant",
			ToolCalls: []llm.ToolCall{
				{ID: "call_99", Index: 0, Name: "echo", Arguments: json.RawMessage(`{"k":"v"}`)},
			},
		},
		{
			Role:       "tool",
			Content:    `{"outcome":"ok"}`,
			ToolCallID: "call_99",
			ToolName:   "echo",
		},
	}

	_, err = client.Chat(context.Background(), msgs, nil, false)
	require.NoError(t, err)

	var body struct {
		Messages []struct {
			Role       string `json:"role"`
			ToolCallID string `json:"tool_call_id"`
			ToolName   string `json:"tool_name"`
			ToolCalls  []struct {
				ID       string `json:"id"`
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(getBody(), &body))
	require.Len(t, body.Messages, 3)
	require.Len(t, body.Messages[1].ToolCalls, 1)
	require.Equal(t, "call_99", body.Messages[1].ToolCalls[0].ID)
	require.Equal(t, "echo", body.Messages[1].ToolCalls[0].Function.Name)
	require.Equal(t, "tool", body.Messages[2].Role)
	require.Equal(t, "call_99", body.Messages[2].ToolCallID)
	require.Equal(t, "echo", body.Messages[2].ToolName)
}

func TestClient_Chat_PreservesInboundToolCallID(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.6.5"}`))
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"model":"test-model","message":{"role":"assistant","tool_calls":[{"id":"call_from_server","function":{"index":0,"name":"echo"}}]},"done":true}` + "\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	res, err := client.Chat(context.Background(), []llm.Message{{Role: "user", Content: "go"}}, nil, false)
	require.NoError(t, err)
	require.Len(t, res.Message.ToolCalls, 1)
	require.Equal(t, "call_from_server", res.Message.ToolCalls[0].ID)
	require.Equal(t, "echo", res.Message.ToolCalls[0].Name)
	require.JSONEq(t, "{}", string(res.Message.ToolCalls[0].Arguments))
}

func TestClient_InspectModel_SetsToolSupport(t *testing.T) {
	cases := []struct {
		name string
		caps []string
		want llm.ToolSupport
	}{
		{name: "supports tools", caps: []string{"completion", "tools"}, want: llm.ToolSupportYes},
		{name: "no tools", caps: []string{"completion"}, want: llm.ToolSupportNo},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"capabilities": tc.caps})
			})
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			t.Setenv("OLLAMA_HOST", srv.URL)

			c, err := ollama.New("test-model", ollama.Options{})
			require.NoError(t, err)
			info, err := c.InspectModel(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.want, info.ToolSupport)
		})
	}
}

func TestErrors_MatchLLMSentinels(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"down"}`, http.StatusInternalServerError)
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req["model"] == "missing" {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "model 'missing' not found"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"capabilities": []string{"completion"}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	cMissing, err := ollama.New("missing", ollama.Options{})
	require.NoError(t, err)

	err = cMissing.Ping(context.Background())
	require.ErrorIs(t, err, llm.ErrUnreachable)
	require.ErrorIs(t, err, ollama.ErrUnreachable)

	err = cMissing.CheckToolCapability(context.Background())
	require.ErrorIs(t, err, llm.ErrModelNotFound)
	require.ErrorIs(t, err, ollama.ErrModelNotFound)

	cPlain, err := ollama.New("plain", ollama.Options{})
	require.NoError(t, err)
	err = cPlain.CheckToolCapability(context.Background())
	require.ErrorIs(t, err, llm.ErrNoToolSupport)
	require.ErrorIs(t, err, ollama.ErrNoToolSupport)
}

func TestListModels_AndUnloadModel(t *testing.T) {
	var unloadBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.6.5"}`))
	})
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"models":[{
				"name":"qwen3:8b",
				"model":"qwen3:8b",
				"digest":"sha256:abc",
				"details":{"parameter_size":"8B","quantization_level":"Q4_K_M"}
			}]
		}`))
	})
	mux.HandleFunc("/api/generate", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&unloadBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"qwen3:8b","done":true}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("OLLAMA_HOST", srv.URL)

	ver, models, err := ollama.ListModels(context.Background())
	require.NoError(t, err)
	require.Equal(t, "0.6.5", ver)
	require.Len(t, models, 1)
	require.Equal(t, "qwen3:8b", models[0].Name)
	require.Equal(t, "qwen3:8b", models[0].Model)
	require.Equal(t, "sha256:abc", models[0].Digest)
	require.Equal(t, "8B", models[0].ParameterSize)
	require.Equal(t, "Q4_K_M", models[0].Quantization)

	ollama.UnloadModel(context.Background(), "qwen3:8b")
	require.Equal(t, "qwen3:8b", unloadBody["model"])
	require.Equal(t, "0s", unloadBody["keep_alive"])

	// Empty messages slice branch in toOllamaMessages.
	c, err := ollama.New("qwen3:8b", ollama.Options{})
	require.NoError(t, err)
	require.Equal(t, 0, c.NumCtx())

	// Error paths in ListModels (version failure and list failure).
	verFailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/version" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(verFailSrv.Close)
	t.Setenv("OLLAMA_HOST", verFailSrv.URL)
	_, _, err = ollama.ListModels(context.Background())
	require.ErrorContains(t, err, "query ollama version")

	listFailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/version" {
			_, _ = w.Write([]byte(`{"version":"0.6.5"}`))
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(listFailSrv.Close)
	t.Setenv("OLLAMA_HOST", listFailSrv.URL)
	ver, _, err = ollama.ListModels(context.Background())
	require.Equal(t, "0.6.5", ver)
	require.ErrorContains(t, err, "list ollama models")
}
