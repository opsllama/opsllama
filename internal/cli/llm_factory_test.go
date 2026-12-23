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

package cli

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/config"
	"github.com/opsllama/opsllama/internal/llm/openaicompat"
)

func TestNewLLMClient_Backends(t *testing.T) {
	cVLLM, err := newLLMClient(&config.Config{
		Backend: config.BackendVLLM,
		LLMHost: "http://127.0.0.1:8000",
		Model:   "Qwen/Qwen3-8B",
	})
	require.NoError(t, err)
	defer cVLLM.Close()
	require.Equal(t, "vllm", cVLLM.Backend())

	cLlama, err := newLLMClient(&config.Config{
		Backend: config.BackendLlamaCpp,
		LLMHost: "http://127.0.0.1:8080",
		Model:   "qwen3.5",
	})
	require.NoError(t, err)
	defer cLlama.Close()
	require.Equal(t, "llamacpp", cLlama.Backend())

	_, err = newLLMClient(&config.Config{
		Backend: config.BackendVLLM,
		LLMHost: "https://api.openai.com",
		Model:   "gpt-4o",
	})
	require.ErrorIs(t, err, openaicompat.ErrBlockedCommercialHost)

	cOllama, err := newLLMClient(&config.Config{
		Backend: config.BackendOllama,
		Model:   "qwen3.5:4b",
	})
	require.NoError(t, err)
	defer cOllama.Close()
	require.Equal(t, "ollama", cOllama.Backend())

	_, err = newLLMClient(&config.Config{
		Backend: "unknown",
		Model:   "m",
	})
	require.ErrorContains(t, err, "unsupported --backend")
}

func TestConnectLLMClient_VLLM(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"Qwen/Qwen3-8B","max_model_len":32768}]}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	logger := slog.New(slog.DiscardHandler)
	c, err := connectLLMClient(context.Background(), &config.Config{
		Backend: config.BackendVLLM,
		LLMHost: srv.URL,
		Model:   "Qwen/Qwen3-8B",
	}, logger)
	require.NoError(t, err)
	defer c.Close()

	_, err = connectLLMClient(context.Background(), &config.Config{
		Backend: config.BackendVLLM,
		LLMHost: srv.URL,
		Model:   "missing-model",
	}, logger)
	require.Error(t, err)

	_, err = connectLLMClient(context.Background(), &config.Config{
		Backend: config.BackendVLLM,
		LLMHost: "https://api.openai.com",
		Model:   "gpt-4o",
	}, logger)
	require.ErrorIs(t, err, openaicompat.ErrBlockedCommercialHost)
}

func TestWarnIfExternalLLMHost(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	warnIfExternalLLMHost(config.BackendVLLM, "", logger)
	warnIfExternalLLMHost(config.BackendVLLM, "http://localhost:8000", logger)
	warnIfExternalLLMHost(config.BackendVLLM, "http://127.0.0.1:8000", logger)
	warnIfExternalLLMHost(config.BackendVLLM, "http://[::1]:8000", logger)
	warnIfExternalLLMHost(config.BackendVLLM, "http://vllm.local:8000", nil)
	warnIfExternalLLMHost(config.BackendVLLM, "http://[::1]:namedport", logger)
	require.Empty(t, buf.String())

	warnIfExternalLLMHost(config.BackendVLLM, "vllm.internal:8000", logger)
	require.Contains(t, buf.String(), "non-local LLM host")
	require.Contains(t, buf.String(), `"backend":"vllm"`)
	require.Contains(t, buf.String(), "vllm.internal:8000")

	buf.Reset()
	warnIfExternalLLMHost(config.BackendOllama, "http://10.0.0.5:11434", logger)
	require.Contains(t, buf.String(), "non-local Ollama host")
}
