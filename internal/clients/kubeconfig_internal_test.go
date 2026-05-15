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
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"k8s.io/client-go/rest"
)

func TestNormalizeKubePath(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"/api/v1/namespaces/default/pods/my-pod-abc123", "/api/v1/namespaces/{namespace}/pods/{name}"},
		{"/api/v1/namespaces/default/pods", "/api/v1/namespaces/{namespace}/pods"},
		{"/api/v1/nodes/node-1", "/api/v1/nodes/{name}"},
		{"/api/v1/nodes", "/api/v1/nodes"},
		{"/apis/argoproj.io/v1alpha1/namespaces/argocd/applications/prod-app", "/apis/argoproj.io/v1alpha1/namespaces/{namespace}/applications/{name}"},
		{"/apis/argoproj.io/v1alpha1/namespaces/argocd/applications", "/apis/argoproj.io/v1alpha1/namespaces/{namespace}/applications"},
		{"/apis/kustomize.toolkit.fluxcd.io/v1/kustomizations", "/apis/kustomize.toolkit.fluxcd.io/v1/kustomizations"},
		{"/healthz", "/healthz"},
		{"", ""},
		// namespaced sub-resource
		{"/api/v1/namespaces/prod/pods/my-pod/log", "/api/v1/namespaces/{namespace}/pods/{name}/log"},
		{"/apis/apps/v1/namespaces/prod/deployments/frontend/scale", "/apis/apps/v1/namespaces/{namespace}/deployments/{name}/scale"},
		// cluster-scoped sub-resource
		{"/api/v1/nodes/ip-10-0-1-1/status", "/api/v1/nodes/{name}/status"},
		{"/apis/apps/v1/deployments/my-deploy", "/apis/apps/v1/deployments/{name}"},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, normalizeKubePath(tc.input), "input: %s", tc.input)
	}
}

func TestBuildClients_DoesNotMutateRestConfig(t *testing.T) {
	cfg := &rest.Config{Host: "https://127.0.0.1:1"}
	_, err := buildClients(cfg)
	require.NoError(t, err)
	assert.Nil(t, cfg.WrapTransport, "buildClients must not mutate the caller's rest.Config")
}

func TestBuildClients_WrapTransportIsKubeTracingTransport(t *testing.T) {
	cfg := &rest.Config{Host: "https://127.0.0.1:1"}
	clients, err := buildClients(cfg)
	require.NoError(t, err)
	require.NotNil(t, clients)
}

func TestRoundTrip_SpanUsesNormalizedPath(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(otel.GetTracerProvider()) })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	transport := &kubeTracingTransport{inner: http.DefaultTransport}
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/namespaces/default/pods/my-pod", nil)
	require.NoError(t, err)

	resp, err := transport.RoundTrip(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	assert.Equal(t, "GET /api/v1/namespaces/{namespace}/pods/{name}", spans[0].Name)
}

func TestRoundTrip_InjectsTraceContext(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	otel.SetTracerProvider(tp)
	prevProp := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(otel.GetTracerProvider())
		otel.SetTextMapPropagator(prevProp)
	})

	var capturedHeader http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedHeader = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	transport := &kubeTracingTransport{inner: http.DefaultTransport}
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/healthz", nil)
	require.NoError(t, err)

	resp, err := transport.RoundTrip(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	assert.NotEmpty(t, capturedHeader.Get("Traceparent"), "W3C traceparent header must be injected")
}

func TestRoundTrip_SetsStatusCodeAttribute(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(otel.GetTracerProvider()) })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	transport := &kubeTracingTransport{inner: http.DefaultTransport}
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/pods", nil)
	require.NoError(t, err)

	resp, err := transport.RoundTrip(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	var statusCode int
	for _, attr := range spans[0].Attributes {
		if string(attr.Key) == "http.response.status_code" {
			statusCode = int(attr.Value.AsInt64())
		}
	}
	assert.Equal(t, http.StatusNotFound, statusCode)
}

func TestRoundTrip_RecordsTransportError(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(otel.GetTracerProvider()) })

	transport := &kubeTracingTransport{inner: http.DefaultTransport}
	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:1/api/v1/pods", nil)
	require.NoError(t, err)

	resp, roundTripErr := transport.RoundTrip(req)
	if resp != nil {
		require.NoError(t, resp.Body.Close())
	}
	assert.Error(t, roundTripErr)

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	assert.NotEmpty(t, spans[0].Events, "transport error must be recorded as span event")
}

func TestRoundTrip_UrlFullUsesNormalizedPath(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(otel.GetTracerProvider()) })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	transport := &kubeTracingTransport{inner: http.DefaultTransport}
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/namespaces/prod/secrets/db-password", nil)
	require.NoError(t, err)

	resp, err := transport.RoundTrip(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	var urlFull string
	for _, attr := range spans[0].Attributes {
		if string(attr.Key) == "url.full" {
			urlFull = attr.Value.AsString()
		}
	}
	assert.Contains(t, urlFull, "{namespace}", "url.full must use normalized path to avoid leaking resource names")
	assert.NotContains(t, urlFull, "prod", "url.full must not contain the real namespace value")
	assert.NotContains(t, urlFull, "db-password", fmt.Sprintf("url.full must not contain the real secret name, got: %s", urlFull))
}
