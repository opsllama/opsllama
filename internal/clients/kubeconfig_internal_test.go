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

package clients

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"k8s.io/client-go/rest"
)

// ─── buildClients ─────────────────────────────────────────────────────────────

func TestBuildClients_DoesNotMutateRestConfig(t *testing.T) {
	restCfg := &rest.Config{Host: "https://127.0.0.1:1"}
	_, err := buildClients(restCfg)
	require.NoError(t, err)
	assert.Nil(t, restCfg.WrapTransport, "buildClients must not mutate the caller's rest.Config")
}

func TestBuildClients_ChainsExistingWrapTransport(t *testing.T) {
	var innerCalled bool
	restCfg := &rest.Config{
		Host: "https://127.0.0.1:1",
		WrapTransport: func(rt http.RoundTripper) http.RoundTripper {
			innerCalled = true
			return rt
		},
	}

	_, err := buildClients(restCfg)
	require.NoError(t, err)

	// kubernetes.NewForConfig calls WrapTransport eagerly during transport
	// construction, so the original wrapper must have been invoked by now.
	assert.True(t, innerCalled, "pre-existing WrapTransport must be chained and called")
	// Caller's field must be untouched.
	assert.NotNil(t, restCfg.WrapTransport, "caller's WrapTransport must not be cleared")
}

func TestBuildClients_WiresKubeTracingTransport(t *testing.T) {
	// The pre-existing wrapper returns a transport (prevReturn) distinct from the
	// base it receives, so the assertions can prove kubeTracingTransport wraps the
	// *result* of prev — not the base. A regression that called prev(rt) but
	// ignored its return value would then leave kt.inner == base and fail.
	prevReturn := responseTransport{body: io.NopCloser(strings.NewReader(""))}
	var prevInner http.RoundTripper
	restCfg := &rest.Config{
		Host: "https://127.0.0.1:1",
		WrapTransport: func(rt http.RoundTripper) http.RoundTripper {
			prevInner = rt
			return prevReturn
		},
	}

	kc, err := buildClients(restCfg)
	require.NoError(t, err)

	// buildClients installs its WrapTransport on the internal config copy and
	// retains that copy on the returned KubeClients.RESTConfig. Invoking it with a
	// sentinel base transport proves kubeTracingTransport is the outermost wrapper
	// and that any pre-existing WrapTransport is chained beneath it.
	require.NotNil(t, kc.RESTConfig.WrapTransport)
	base := errTransport{err: errors.New("sentinel")}
	wrapped := kc.RESTConfig.WrapTransport(base)

	kt, ok := wrapped.(*kubeTracingTransport)
	require.True(t, ok, "kubeTracingTransport must be the outermost transport in the chain")
	assert.Equal(t, prevReturn, kt.inner, "kubeTracingTransport must wrap the transport returned by the pre-existing WrapTransport")
	assert.Equal(t, base, prevInner, "pre-existing WrapTransport must receive the base transport")
}

// ─── getEKSToken ──────────────────────────────────────────────────────────────

func TestGetEKSToken_CredentialError_ReturnsError(t *testing.T) {
	cfg := aws.Config{
		Region: "us-east-1",
		Credentials: aws.CredentialsProviderFunc(func(_ context.Context) (aws.Credentials, error) {
			return aws.Credentials{}, fmt.Errorf("no credentials available")
		}),
	}
	_, err := getEKSToken(context.Background(), cfg, "test-cluster")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "test-cluster")
}

// ─── normalizeKubePath ────────────────────────────────────────────────────────

func TestNormalizeKubePath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		// namespaced resources
		{"/api/v1/namespaces/production/pods", "/api/v1/namespaces/{namespace}/pods"},
		{"/api/v1/namespaces/production/pods/my-app-6d8f9-xkdjw", "/api/v1/namespaces/{namespace}/pods/{name}"},
		{"/apis/apps/v1/namespaces/default/deployments/frontend", "/apis/apps/v1/namespaces/{namespace}/deployments/{name}"},
		// namespaced sub-resources
		{"/api/v1/namespaces/staging/pods/my-app-6d8f9-xkdjw/log", "/api/v1/namespaces/{namespace}/pods/{name}/log"},
		{"/apis/apps/v1/namespaces/prod/deployments/frontend/scale", "/apis/apps/v1/namespaces/{namespace}/deployments/{name}/scale"},
		// cluster-scoped resources
		{"/api/v1/nodes/ip-10-0-1-42.ec2.internal", "/api/v1/nodes/{name}"},
		{"/apis/rbac.authorization.k8s.io/v1/clusterroles/my-role", "/apis/rbac.authorization.k8s.io/v1/clusterroles/{name}"},
		// cluster-scoped sub-resources
		{"/api/v1/nodes/ip-10-0-1-1/status", "/api/v1/nodes/{name}/status"},
		// list URLs (no name segment — must not be altered)
		{"/api/v1", "/api/v1"},
		{"/api/v1/pods", "/api/v1/pods"},
		{"/apis/kustomize.toolkit.fluxcd.io/v1/kustomizations", "/apis/kustomize.toolkit.fluxcd.io/v1/kustomizations"},
		// watch-prefixed paths
		{"/api/v1/watch/namespaces/prod/pods/my-pod", "/api/v1/watch/namespaces/{namespace}/pods/{name}"},
		{"/apis/apps/v1/watch/namespaces/prod/deployments/frontend", "/apis/apps/v1/watch/namespaces/{namespace}/deployments/{name}"},
		// prefix-only paths with trailing slash — trailing slash must be stripped
		{"/api/v1/", "/api/v1"},
		{"/apis/apps/v1/", "/apis/apps/v1"},
		// trailing slash on list URL — must not produce a spurious {name} segment
		{"/api/v1/namespaces/default/pods/", "/api/v1/namespaces/{namespace}/pods"},
		// non-API paths
		{"/healthz", "/healthz"},
		{"", ""},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, normalizeKubePath(tc.in), "input: %s", tc.in)
	}
}

// ─── kubeTracingTransport ─────────────────────────────────────────────────────

func TestKubeTracingTransport_RecordsSpanWithSafePath(t *testing.T) {
	exp, tr := newTracingTransport(t)
	resp := serveAndRoundTrip(t, tr, http.StatusOK, "/api/v1/namespaces/production/pods/my-app-abc123")
	require.NoError(t, resp.Body.Close())

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	span := spans[0]

	assert.Equal(t, "GET /api/v1/namespaces/{namespace}/pods/{name}", span.Name)
	attrs := spanAttrs(span)
	assert.Equal(t, "GET", attrs["http.request.method"])
	assert.Contains(t, attrs["url.full"], "{namespace}")
	assert.Contains(t, attrs["url.full"], "{name}")
	assert.NotContains(t, attrs["url.full"], "production")
	assert.NotContains(t, attrs["url.full"], "my-app-abc123")
	assert.Equal(t, int64(200), attrs["http.response.status_code"])
	assert.Equal(t, codes.Unset, span.Status.Code)
}

func TestKubeTracingTransport_SetsErrorStatusOn5xx(t *testing.T) {
	exp, tr := newTracingTransport(t)
	resp := serveAndRoundTrip(t, tr, http.StatusInternalServerError, "/api/v1/namespaces/default/pods")
	require.NoError(t, resp.Body.Close())

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	attrs := spanAttrs(spans[0])
	assert.Equal(t, int64(500), attrs["http.response.status_code"])
	assert.Equal(t, codes.Error, spans[0].Status.Code)
}

func TestKubeTracingTransport_SpanEndsOnBodyClose(t *testing.T) {
	exp, tr := newTracingTransport(t)
	resp := serveAndRoundTrip(t, tr, http.StatusOK, "/api/v1/namespaces/default/pods")

	require.Empty(t, exp.GetSpans(), "span must not be exported before body is closed")
	require.NoError(t, resp.Body.Close())
	require.Len(t, exp.GetSpans(), 1)
}

func TestKubeTracingTransport_SetsErrorStatusOnBodyReadError(t *testing.T) {
	_, span := executeBodyReadError(t, errors.New("unexpected EOF"), "https://127.0.0.1/api/v1/namespaces/default/pods")
	assert.Equal(t, codes.Error, span.Status.Code)
}

func TestKubeTracingTransport_RedactsCredentialsFromTransportError(t *testing.T) {
	exp, tr := newTracingTransport(t)
	// *url.Error embeds the raw request URL — including any userinfo credentials —
	// in its Error() string. This is exactly the kind of error the Go HTTP client
	// returns on a failed round trip, so injecting one proves the transport-failure
	// path never lets the credentials reach telemetry. The URL is assembled from
	// parts so the fake secret is not a literal credentials-in-URL string.
	const secret = "mysecretpassword"
	urlErr := &url.Error{
		Op:  "Get",
		URL: "https://user:" + secret + "@host/api/v1/nodes",
		Err: errors.New("dial tcp: connection refused"),
	}
	require.Contains(t, urlErr.Error(), secret,
		"sanity: the injected error must actually embed the secret it claims to")
	tr.inner = errTransport{err: urlErr}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		"https://127.0.0.1:1/api/v1/nodes", nil)
	require.NoError(t, err)

	resp, err := tr.RoundTrip(req)
	require.Error(t, err)
	if resp != nil {
		require.NoError(t, resp.Body.Close())
	}

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	assert.Equal(t, codes.Error, spans[0].Status.Code)

	// The error must be recorded via span.RecordError, which OTel surfaces as an
	// "exception" event. The recorded message must be the type-only sanitized form
	// — never the raw error string, which embeds the credential above. Asserting
	// the exact type-only message makes this test fail if the %T sanitization in
	// kubeTracingTransport.RoundTrip is replaced with %v / the raw error.
	msgs := exceptionMessages(spans[0])
	require.Len(t, msgs, 1, "transport error must be recorded via RecordError")
	assert.Equal(t, "transport error (*url.Error)", msgs[0],
		"recorded error must be the type-only sanitized form")
	assert.NotContains(t, msgs[0], secret, "credentials must not leak into the span")
	assert.NotContains(t, msgs[0], "connection refused", "raw error message must not leak into the span")

	// The span status description is likewise a fixed literal, not the raw error.
	assert.Equal(t, "transport error", spans[0].Status.Description)
	assert.NotContains(t, spans[0].Status.Description, secret)
}

func TestKubeTracingTransport_ScrubsSecretsFromErrors(t *testing.T) {
	t.Run("transport failure records type-only sanitized error", func(t *testing.T) {
		exp, tr := newTracingTransport(t)
		// A transport failure whose raw error embeds credentials in the URL. On
		// this path RoundTrip records only the error *type* (via the %T format),
		// so the raw string — and the embedded password — must never reach the
		// span status description or the exception event.
		urlErr := errors.New("Get \"https://user:mysecretpassword@host/api/v1/pods\": dial tcp: connection refused")
		tr.inner = errTransport{err: urlErr}

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
			"https://127.0.0.1:1/api/v1/pods", nil)
		require.NoError(t, err)

		resp, err := tr.RoundTrip(req)
		require.Error(t, err)
		if resp != nil {
			require.NoError(t, resp.Body.Close())
		}

		spans := exp.GetSpans()
		require.Len(t, spans, 1)
		span := spans[0]
		assert.Equal(t, codes.Error, span.Status.Code)
		assert.Equal(t, "transport error", span.Status.Description)

		// Assert positively that the recorded message is exactly the type-only
		// sanitized form. This fails if the %T sanitization is ever replaced by a
		// value-formatting verb such as %v/%s (which would leak the raw URL and the
		// embedded password) or removed entirely — the credential safety on this
		// path comes from the %T format, not from ScrubRedact.
		msgs := exceptionMessages(span)
		require.Len(t, msgs, 1)
		assert.Equal(t, fmt.Sprintf("transport error (%T)", urlErr), msgs[0])
		assert.NotContains(t, msgs[0], "mysecretpassword")
		assert.NotContains(t, msgs[0], "connection refused")
	})

	t.Run("scrubErr redacts credentials in value-formatted errors", func(t *testing.T) {
		// Exercise the redaction path directly: a %v-formatted error carrying
		// scrubbable credentials must come back with those credentials redacted.
		// This guards the scrubErr/ScrubRedact defense-in-depth layer that backs
		// the transport-failure path should its formatting ever change.
		raw := errors.New("dial failed: password=mysecretpassword token=abc123xyz789")
		scrubbed := scrubErr(raw)
		require.Error(t, scrubbed)
		assert.Contains(t, scrubbed.Error(), "[REDACTED]")
		assert.NotContains(t, scrubbed.Error(), "mysecretpassword")
		assert.NotContains(t, scrubbed.Error(), "abc123xyz789")
	})

	t.Run("body read error scrubs secrets", func(t *testing.T) {
		readErr := errors.New("read error: password=secretvalue123 token=abc123xyz")
		_, span := executeBodyReadError(t, readErr, "https://127.0.0.1/api/v1/pods")

		assert.Equal(t, codes.Error, span.Status.Code)
		assert.Contains(t, span.Status.Description, "[REDACTED]")
		assert.NotContains(t, span.Status.Description, "secretvalue123")
		assert.NotContains(t, span.Status.Description, "abc123xyz")

		msgs := exceptionMessages(span)
		require.Len(t, msgs, 1)
		assert.Contains(t, msgs[0], "[REDACTED]")
		assert.NotContains(t, msgs[0], "secretvalue123")
		assert.NotContains(t, msgs[0], "abc123xyz")
	})

	t.Run("body close error scrubs secrets", func(t *testing.T) {
		exp, tr := newTracingTransport(t)
		closeErr := errors.New("close error: password=anothersecret token=secrettoken")

		tr.inner = responseTransport{body: &customCloser{
			Reader: strings.NewReader("some data"),
			err:    closeErr,
		}}

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
			"https://127.0.0.1/api/v1/pods", nil)
		require.NoError(t, err)

		resp, err := tr.RoundTrip(req)
		require.NoError(t, err)

		_, err = io.ReadAll(resp.Body)
		require.NoError(t, err)

		err = resp.Body.Close()
		assert.ErrorIs(t, err, closeErr)

		spans := exp.GetSpans()
		require.Len(t, spans, 1)
		span := spans[0]
		assert.Equal(t, codes.Error, span.Status.Code)
		assert.Contains(t, span.Status.Description, "[REDACTED]")
		assert.NotContains(t, span.Status.Description, "anothersecret")
		assert.NotContains(t, span.Status.Description, "secrettoken")

		msgs := exceptionMessages(span)
		require.NotEmpty(t, msgs)
		for _, msg := range msgs {
			assert.Contains(t, msg, "[REDACTED]")
			assert.NotContains(t, msg, "anothersecret")
			assert.NotContains(t, msg, "secrettoken")
		}
	})

	t.Run("scrubErr returns nil for nil error", func(t *testing.T) {
		assert.Nil(t, scrubErr(nil))
	})
}

func TestKubeTracingTransport_IPv6HostInUrlFull(t *testing.T) {
	exp, tr := newTracingTransport(t)
	// url.full is set from req.URL.Host before the actual transport call, so we
	// can use a stub transport to avoid needing a real IPv6 listener.
	tr.inner = responseTransport{body: io.NopCloser(strings.NewReader(""))}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		"https://[::1]:6443/api/v1/pods", nil)
	require.NoError(t, err)

	resp, err := tr.RoundTrip(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	urlFull := spanAttrs(spans[0])["url.full"]
	assert.Contains(t, urlFull, "[::1]:6443", "url.full must preserve bracketed IPv6 host and port")
}

func TestKubeTracingTransport_InjectsTraceparentHeader(t *testing.T) {
	var receivedHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedHeader = r.Header.Get("traceparent")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	_, tr := newTracingTransport(t)

	origProp := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(origProp) })

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/v1/pods", nil)
	require.NoError(t, err)

	resp, err := tr.RoundTrip(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	assert.NotEmpty(t, receivedHeader, "traceparent header must be injected into outgoing request")
}

// ─── helpers ──────────────────────────────────────────────────────────────────

// serveAndRoundTrip starts an httptest server that always responds with statusCode,
// sends a GET request for path through tr, and returns the response.
// The caller is responsible for closing the response body (which ends the span).
func serveAndRoundTrip(t *testing.T, tr *kubeTracingTransport, statusCode int, path string) *http.Response {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(statusCode)
	}))
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, nil)
	require.NoError(t, err)

	resp, err := tr.RoundTrip(req)
	require.NoError(t, err)
	return resp
}

func newTracingTransport(t *testing.T) (*tracetest.InMemoryExporter, *kubeTracingTransport) {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	orig := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(orig) })
	return exp, &kubeTracingTransport{inner: http.DefaultTransport}
}

func spanAttrs(span tracetest.SpanStub) map[string]any {
	m := make(map[string]any, len(span.Attributes))
	for _, a := range span.Attributes {
		switch v := a.Value.AsInterface().(type) {
		case int64:
			m[string(a.Key)] = v
		default:
			m[string(a.Key)] = a.Value.AsString()
		}
	}
	return m
}

// exceptionMessages returns the exception.message attribute of every "exception"
// event on the span — i.e. every error recorded via span.RecordError.
func exceptionMessages(span tracetest.SpanStub) []string {
	var msgs []string
	for _, ev := range span.Events {
		if ev.Name != "exception" {
			continue
		}
		for _, a := range ev.Attributes {
			if string(a.Key) == "exception.message" {
				msgs = append(msgs, a.Value.AsString())
			}
		}
	}
	return msgs
}

type errTransport struct{ err error }

func (e errTransport) RoundTrip(_ *http.Request) (*http.Response, error) { return nil, e.err }

type responseTransport struct{ body io.ReadCloser }

func (r responseTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: r.body}, nil
}

type errReader struct{ err error }

func (r *errReader) Read(_ []byte) (int, error) { return 0, r.err }
func (r *errReader) Close() error               { return nil }

type customCloser struct {
	io.Reader
	err error
}

func (c *customCloser) Close() error {
	return c.err
}

func executeBodyReadError(t *testing.T, readErr error, requestURL string) (*tracetest.InMemoryExporter, tracetest.SpanStub) {
	exp, tr := newTracingTransport(t)
	tr.inner = responseTransport{body: &errReader{err: readErr}}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, requestURL, nil)
	require.NoError(t, err)

	resp, err := tr.RoundTrip(req)
	require.NoError(t, err)

	buf := make([]byte, 4)
	_, err = resp.Body.Read(buf)
	assert.ErrorIs(t, err, readErr)
	require.NoError(t, resp.Body.Close())

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	return exp, spans[0]
}
