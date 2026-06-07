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
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/ollama"
)

func TestPing_ErrUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			http.Error(w, `{"error":"connection reset"}`, http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.0.0-test"}`))
	}))
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	err = client.Ping(context.Background())
	require.Error(t, err)
	require.ErrorIs(t, err, ollama.ErrUnreachable)
	assert.Contains(t, err.Error(), "ollama: server unreachable")
	unwrapped := errors.Unwrap(err)
	require.Error(t, unwrapped, "underlying List error must remain in the unwrap chain")
}

func TestCheckToolCapability_ErrModelNotFound(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.0.0-test"}`))
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "model 'missing' not found"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("missing", ollama.Options{})
	require.NoError(t, err)

	err = client.CheckToolCapability(context.Background())
	require.Error(t, err)
	require.ErrorIs(t, err, ollama.ErrModelNotFound)
	assert.Equal(t, `ollama: show model "missing": model 'missing' not found`, err.Error())
}

func TestCheckToolCapability_ShowErrorWithoutModelNotFound(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.0.0-test"}`))
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "upstream failure"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	err = client.CheckToolCapability(context.Background())
	require.Error(t, err)
	require.NotErrorIs(t, err, ollama.ErrModelNotFound)
	assert.Contains(t, err.Error(), `ollama: show model "test-model"`)
}

func TestCheckToolCapability_Generic404NotModelNotFound(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.0.0-test"}`))
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "404 page not found"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("test-model", ollama.Options{})
	require.NoError(t, err)

	err = client.CheckToolCapability(context.Background())
	require.Error(t, err)
	require.NotErrorIs(t, err, ollama.ErrModelNotFound)
}

func TestCheckToolCapability_ModelNotFoundMessageFallback(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.0.0-test"}`))
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "model 'ghost' not found"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("ghost", ollama.Options{})
	require.NoError(t, err)

	err = client.CheckToolCapability(context.Background())
	require.Error(t, err)
	require.ErrorIs(t, err, ollama.ErrModelNotFound)
}

func TestCheckToolCapability_ErrNoToolSupport(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.0.0-test"}`))
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"capabilities": []string{"completion"}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	t.Setenv("OLLAMA_HOST", srv.URL)
	client, err := ollama.New("plain-model", ollama.Options{})
	require.NoError(t, err)

	err = client.CheckToolCapability(context.Background())
	require.Error(t, err)
	require.ErrorIs(t, err, ollama.ErrNoToolSupport)
	assert.Equal(t, `ollama: model "plain-model" does not support tool calling (capabilities: [completion])`, err.Error())
}
