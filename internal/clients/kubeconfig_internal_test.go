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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// ─── templateKubePath ─────────────────────────────────────────────────────────

func TestTemplateKubePath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		// Namespace-scoped list — no name to template.
		{"/api/v1/namespaces/production/pods", "/api/v1/namespaces/{namespace}/pods"},
		// Namespace-scoped get — object name is templated.
		{"/api/v1/namespaces/production/pods/my-app-6d8f9-xkdjw", "/api/v1/namespaces/{namespace}/pods/{name}"},
		// Subresource — name templated, subresource preserved.
		{"/api/v1/namespaces/staging/pods/my-app-6d8f9-xkdjw/log", "/api/v1/namespaces/{namespace}/pods/{name}/log"},
		// Extension group.
		{"/apis/apps/v1/namespaces/default/deployments/frontend", "/apis/apps/v1/namespaces/{namespace}/deployments/{name}"},
		// Cluster-scoped path — unchanged (no namespaces segment).
		{"/api/v1/nodes/ip-10-0-1-42.ec2.internal", "/api/v1/nodes/ip-10-0-1-42.ec2.internal"},
		// API discovery path — unchanged.
		{"/api/v1", "/api/v1"},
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

	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))

	tr := &kubeTracingTransport{inner: http.DefaultTransport}

	req, err := http.NewRequestWithContext(t.Context(),
		http.MethodGet,
		srv.URL+"/api/v1/namespaces/production/pods/my-app-abc123",
		nil,
	)
	require.NoError(t, err)

	// Temporarily swap the global tracer provider so the transport uses our exporter.
	origTP := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(origTP) })

	resp, err := tr.RoundTrip(req)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, resp.Body.Close()) })

	spans := exp.GetSpans()
	require.Len(t, spans, 1)

	span := spans[0]
	assert.Equal(t, "GET /api/v1/namespaces/{namespace}/pods/{name}", span.Name)

	attrs := attrsMap(span)
	assert.Equal(t, "GET", attrs["http.method"])
	assert.Contains(t, attrs["http.url"], "{namespace}")
	assert.Contains(t, attrs["http.url"], "{name}")
	assert.NotContains(t, attrs["http.url"], "production")
	assert.NotContains(t, attrs["http.url"], "my-app-abc123")
	assert.Equal(t, int64(200), attrs["http.status_code"])
}

func TestKubeTracingTransport_RecordsErrorSpan(t *testing.T) {
	// Point at a server that immediately closes the connection.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))

	tr := &kubeTracingTransport{inner: http.DefaultTransport}

	req, err := http.NewRequestWithContext(t.Context(),
		http.MethodGet,
		srv.URL+"/api/v1/namespaces/default/pods",
		nil,
	)
	require.NoError(t, err)

	origTP := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(origTP) })

	resp, err := tr.RoundTrip(req)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, resp.Body.Close()) })

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	attrs := attrsMap(spans[0])
	assert.Equal(t, int64(500), attrs["http.status_code"])
}

// ─── helpers ──────────────────────────────────────────────────────────────────

func attrsMap(span tracetest.SpanStub) map[string]any {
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
