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

package tools_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/tools"
)

func isolateProxyEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY",
		"http_proxy", "https_proxy", "all_proxy",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
}

// ── DoHTTPWithLimit ───────────────────────────────────────────────────────────

func TestDoHTTPWithLimit_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer ts.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.URL, nil)
	require.NoError(t, err)

	body, code, err := tools.DoHTTPWithLimit(req, 1024*1024, 10*time.Second)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, string(body), "ok")
}

func TestDoHTTPWithLimit_ExceedsBodyLimit(t *testing.T) {
	// Serve a body larger than the allowed limit.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		// limit = maxToolBytes*2; use maxToolBytes=1 so limit=2; write 3 bytes.
		_, _ = w.Write([]byte("abc"))
	}))
	defer ts.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.URL, nil)
	require.NoError(t, err)

	_, _, err = tools.DoHTTPWithLimit(req, 1, 10*time.Second) // maxToolBytes=1 → limit=2
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeded limit")
}

func TestDoHTTPWithLimit_ZeroMaxBytesUsesDefault(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello"))
	}))
	defer ts.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.URL, nil)
	require.NoError(t, err)

	// maxToolBytes=0 → limit falls back to 10 MB default; small body must succeed.
	body, code, err := tools.DoHTTPWithLimit(req, 0, 10*time.Second)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "hello", string(body))
}

func TestDoHTTPWithLimit_RequestError(t *testing.T) {
	// Use a URL that will fail to connect.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:1", nil)
	require.NoError(t, err)

	_, _, err = tools.DoHTTPWithLimit(req, 1024, 1*time.Second)
	require.Error(t, err)
}

func TestDoHTTPWithLimit_DoesNotFollowRedirects(t *testing.T) {
	// Serve a redirect to a second handler; the client must return the 3xx
	// response rather than follow it (to prevent auth header leakage).
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("should not reach here"))
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Redirect(w, &http.Request{}, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, redirector.URL, nil)
	require.NoError(t, err)

	_, code, err := tools.DoHTTPWithLimit(req, 1024*1024, 10*time.Second)
	require.NoError(t, err)
	require.Equal(t, http.StatusFound, code, "redirect should be returned as-is, not followed")
}

// ── MapAPIResponseError ───────────────────────────────────────────────────────

func TestMapAPIResponseError_Unauthorized(t *testing.T) {
	env, err := tools.MapAPIResponseError("TestAPI", http.StatusUnauthorized, []byte("bad creds"))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBlocked, env.Outcome)
	require.Contains(t, env.Summary, "authentication failed")
	require.Contains(t, env.Summary, "HTTP 401")
	require.Contains(t, env.Summary, "TestAPI")
	require.False(t, env.Retryable)
}

func TestMapAPIResponseError_Forbidden(t *testing.T) {
	env, err := tools.MapAPIResponseError("TestAPI", http.StatusForbidden, []byte("forbidden"))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBlocked, env.Outcome)
	require.Contains(t, env.Summary, "permission denied")
	require.Contains(t, env.Summary, "HTTP 403")
	require.NotContains(t, env.Summary, "authentication failed")
}

func TestMapAPIResponseError_ClientError4xx(t *testing.T) {
	env, err := tools.MapAPIResponseError("TestAPI", http.StatusBadRequest, []byte("bad request"))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "400")
	require.False(t, env.Retryable)
}

func TestMapAPIResponseError_ServerError5xx(t *testing.T) {
	_, err := tools.MapAPIResponseError("TestAPI", http.StatusInternalServerError, []byte("server error"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "server error")
}

func TestMapAPIResponseError_RateLimit429(t *testing.T) {
	env, err := tools.MapAPIResponseError("TestAPI", http.StatusTooManyRequests, []byte("too many requests"))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "rate limit exceeded")
	require.Contains(t, env.Summary, "HTTP 429")
	require.True(t, env.Retryable)
}

func TestMapAPIResponseError_UnexpectedSuccess2xx(t *testing.T) {
	env, err := tools.MapAPIResponseError("TestAPI", http.StatusAccepted, []byte("accepted but unexpected"))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "unexpected successful status")
	require.Contains(t, env.Summary, "HTTP 202")
	require.False(t, env.Retryable)
}

func TestMapAPIResponseError_Redirect3xx(t *testing.T) {
	env, err := tools.MapAPIResponseError("TestAPI", http.StatusMovedPermanently, []byte("redirect"))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "unexpected redirect")
	require.Contains(t, env.Summary, "redirects are not followed")
	require.False(t, env.Retryable)
}

func TestMapAPIResponseError_LongBodyTruncated(t *testing.T) {
	longBody := []byte(strings.Repeat("x", 1000))
	env, err := tools.MapAPIResponseError("TestAPI", http.StatusBadRequest, longBody)
	require.NoError(t, err)
	// Error field is "HTTP 400: <body>..." where body is capped at 512 + "..." (3) + prefix (10) = 525 max.
	require.LessOrEqual(t, len(env.Error), 530)
}

// ── MapExecutionError ─────────────────────────────────────────────────────────

func TestMapExecutionError_ContextCanceled(t *testing.T) {
	env, err := tools.MapExecutionError(context.Canceled, "op failed")
	require.Equal(t, tools.Envelope{}, env)
	require.ErrorIs(t, err, context.Canceled)
}

func TestMapExecutionError_ContextDeadlineExceeded(t *testing.T) {
	env, err := tools.MapExecutionError(context.DeadlineExceeded, "op failed")
	require.Equal(t, tools.Envelope{}, env)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestMapExecutionError_BreakerOpen(t *testing.T) {
	// Trip a real breaker so we get a genuine circuit-open error.
	b := guard.NewBreakers()
	var breakerErr error
	for i := 0; i < 4; i++ {
		_, breakerErr = b.Datadog.Execute(func() (any, error) { return nil, errors.New("fail") })
	}
	require.Error(t, breakerErr)
	require.True(t, guard.IsOpenCircuit(breakerErr), "expected open-circuit error after repeated failures")

	env, err := tools.MapExecutionError(breakerErr, "op failed")
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
	require.False(t, env.Retryable)
}

func TestMapExecutionError_GenericError(t *testing.T) {
	env, err := tools.MapExecutionError(errors.New("something went wrong"), "op failed")
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Equal(t, "op failed", env.Summary)
	require.True(t, env.Retryable)
}

func TestConfigureHTTPProxy_HTTP(t *testing.T) {
	require.NoError(t, tools.ConfigureHTTPProxy("http://127.0.0.1:9"))
	t.Cleanup(func() { _ = tools.ConfigureHTTPProxy("") })
}

func TestConfigureHTTPProxy_SOCKS5(t *testing.T) {
	require.NoError(t, tools.ConfigureHTTPProxy("socks5://127.0.0.1:1080"))
	t.Cleanup(func() { _ = tools.ConfigureHTTPProxy("") })
}

func TestDoHTTPWithLimit_Direct(t *testing.T) {
	isolateProxyEnv(t)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer ts.Close()

	require.NoError(t, tools.ConfigureHTTPProxy(""))
	t.Cleanup(func() { _ = tools.ConfigureHTTPProxy("") })

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.URL, nil)
	require.NoError(t, err)

	body, code, err := tools.DoHTTPWithLimit(req, 1024, 10*time.Second)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "ok", string(body))
}

func TestConfigureHTTPProxy_InvalidURL(t *testing.T) {
	err := tools.ConfigureHTTPProxy("://bad")
	require.Error(t, err)
}

func TestConfigureHTTPProxy_SwapClosesPreviousTransport(t *testing.T) {
	require.NoError(t, tools.ConfigureHTTPProxy("http://127.0.0.1:9"))
	require.NoError(t, tools.ConfigureHTTPProxy(""))
	t.Cleanup(func() { _ = tools.ConfigureHTTPProxy("") })
}

func TestDoHTTPWithLimit_ReadError(t *testing.T) {
	// A custom chunked test server that abruptly closes the connection to simulate an io.ReadAll error.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			return
		}
		conn, bufrw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = bufrw.WriteString("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n")
		_ = bufrw.Flush()
		// Abruptly close the connection without sending the ending chunk "0\r\n\r\n"
	}))
	defer ts.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.URL, nil)
	require.NoError(t, err)

	_, _, err = tools.DoHTTPWithLimit(req, 1024, 10*time.Second)
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to read response body")
}
