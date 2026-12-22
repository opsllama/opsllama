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
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClient_Version(t *testing.T) {
	t.Run("returns server version", func(t *testing.T) {
		var gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"0.6.5"}`))
		}))
		t.Cleanup(srv.Close)
		t.Setenv("OLLAMA_HOST", srv.URL)

		c, err := New("qwen3.8:27b", Options{})
		require.NoError(t, err)
		t.Cleanup(c.Close)

		ver, err := c.Version(context.Background())
		require.NoError(t, err)
		require.Equal(t, "/api/version", gotPath)
		require.Equal(t, "0.6.5", ver)
	})

	t.Run("wraps unreachable error", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		t.Setenv("OLLAMA_HOST", url)

		c, err := New("qwen3.8:27b", Options{})
		require.NoError(t, err)
		t.Cleanup(c.Close)

		_, err = c.Version(context.Background())
		require.ErrorIs(t, err, ErrUnreachable)
	})
}

func TestClient_InspectModel(t *testing.T) {
	t.Run("returns capabilities and context lengths", func(t *testing.T) {
		var gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"capabilities": ["completion", "tools"],
				"serving_context_length": 65536,
				"model_info": {
					"qwen3.context_length": 131072,
					"qwen3.rope.freq_base": 1000000
				}
			}`))
		}))
		t.Cleanup(srv.Close)
		t.Setenv("OLLAMA_HOST", srv.URL)

		c, err := New("qwen3.8:27b", Options{})
		require.NoError(t, err)
		t.Cleanup(c.Close)

		info, err := c.InspectModel(context.Background())
		require.NoError(t, err)
		require.Equal(t, "/api/show", gotPath)
		require.Equal(t, []string{"completion", "tools"}, info.Capabilities)
		require.Equal(t, 65536, info.ServingContextLength)
		require.Equal(t, 131072, info.ModelContextLength)
	})

	t.Run("maps missing model to ErrModelNotFound", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"model 'missing:latest' not found"}`))
		}))
		t.Cleanup(srv.Close)
		t.Setenv("OLLAMA_HOST", srv.URL)

		c, err := New("missing:latest", Options{})
		require.NoError(t, err)
		t.Cleanup(c.Close)

		_, err = c.InspectModel(context.Background())
		require.ErrorIs(t, err, ErrModelNotFound)
	})

	t.Run("returns non-not-found show error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"internal failure"}`))
		}))
		t.Cleanup(srv.Close)
		t.Setenv("OLLAMA_HOST", srv.URL)

		c, err := New("qwen3.8:27b", Options{})
		require.NoError(t, err)
		t.Cleanup(c.Close)

		_, err = c.InspectModel(context.Background())
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrModelNotFound)
		require.Contains(t, err.Error(), "internal failure")
	})
}

func TestExtractContextLength(t *testing.T) {
	info := map[string]any{
		"context_length":          int(8192),
		"llama.context_length":    int64(32768),
		"qwen3.context_length":    float64(131072),
		"custom.context_length":   json.Number("262144"),
		"bad.context_length":      "not-a-number",
		"negative.context_length": float64(-1),
		"other.key":               float64(999999),
	}
	require.Equal(t, 262144, extractContextLength(info))
	require.Equal(t, 0, extractContextLength(nil))
	require.Equal(t, 0, extractContextLength(map[string]any{"zero.context_length": 0}))
}

func TestToPositiveInt(t *testing.T) {
	require.Equal(t, 10, toPositiveInt(10))
	require.Equal(t, 0, toPositiveInt(-1))
	require.Equal(t, 20, toPositiveInt(int64(20)))
	require.Equal(t, 0, toPositiveInt(int64(0)))
	require.Equal(t, 30, toPositiveInt(float64(30)))
	require.Equal(t, 0, toPositiveInt(float64(-5)))
	require.Equal(t, 40, toPositiveInt(json.Number("40")))
	require.Equal(t, 0, toPositiveInt(json.Number("bad")))
	require.Equal(t, 0, toPositiveInt(true))
}
