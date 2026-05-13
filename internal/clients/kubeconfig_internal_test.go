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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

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

// ─── templateKubePath ─────────────────────────────────────────────────────────

func TestTemplateKubePath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"/api/v1/namespaces/production/pods", "/api/v1/namespaces/{namespace}/pods"},
		{"/api/v1/namespaces/production/pods/my-app-6d8f9-xkdjw", "/api/v1/namespaces/{namespace}/pods/{name}"},
		{"/api/v1/namespaces/staging/pods/my-app-6d8f9-xkdjw/log", "/api/v1/namespaces/{namespace}/pods/{name}/log"},
		{"/apis/apps/v1/namespaces/default/deployments/frontend", "/apis/apps/v1/namespaces/{namespace}/deployments/{name}"},
		{"/api/v1/nodes/ip-10-0-1-42.ec2.internal", "/api/v1/nodes/{name}"},
		{"/apis/rbac.authorization.k8s.io/v1/clusterroles/my-role", "/apis/rbac.authorization.k8s.io/v1/clusterroles/{name}"},
		{"/api/v1", "/api/v1"},
		{"/api/v1/pods", "/api/v1/pods"},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, templateKubePath(tc.in), "input: %s", tc.in)
	}
}

// ─── kubeTracingTransport ─────────────────────────────────────────────────────

func TestKubeTracingTransport_RecordsSpanWithSafePath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	exp, tr := newTracingTransport(t)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		srv.URL+"/api/v1/namespaces/production/pods/my-app-abc123", nil)
	require.NoError(t, err)

	resp, err := tr.RoundTrip(req)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, resp.Body.Close()) })

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	span := spans[0]

	assert.Equal(t, "GET /api/v1/namespaces/{namespace}/pods/{name}", span.Name)
	attrs := spanAttrs(span)
	assert.Equal(t, "GET", attrs["http.method"])
	assert.Contains(t, attrs["http.url"], "{namespace}")
	assert.Contains(t, attrs["http.url"], "{name}")
	assert.NotContains(t, attrs["http.url"], "production")
	assert.NotContains(t, attrs["http.url"], "my-app-abc123")
	assert.Equal(t, int64(200), attrs["http.status_code"])
	assert.Equal(t, codes.Unset, span.Status.Code)
}

func TestKubeTracingTransport_SetsErrorStatusOn5xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	exp, tr := newTracingTransport(t)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		srv.URL+"/api/v1/namespaces/default/pods", nil)
	require.NoError(t, err)

	resp, err := tr.RoundTrip(req)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, resp.Body.Close()) })

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	attrs := spanAttrs(spans[0])
	assert.Equal(t, int64(500), attrs["http.status_code"])
	assert.Equal(t, codes.Error, spans[0].Status.Code)
}

func TestKubeTracingTransport_SetsErrorStatusOnTransportFailure(t *testing.T) {
	exp, tr := newTracingTransport(t)
	tr.inner = errTransport{err: errors.New("dial: connection refused")}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		"https://127.0.0.1:1/api/v1/nodes", nil)
	require.NoError(t, err)

	resp, err := tr.RoundTrip(req)
	require.Error(t, err)
	if resp != nil {
		t.Cleanup(func() { require.NoError(t, resp.Body.Close()) })
	}

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	assert.Equal(t, codes.Error, spans[0].Status.Code)
}

// ─── helpers ──────────────────────────────────────────────────────────────────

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

type errTransport struct{ err error }

func (e errTransport) RoundTrip(_ *http.Request) (*http.Response, error) { return nil, e.err }
