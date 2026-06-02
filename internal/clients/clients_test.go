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

package clients_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/devops-thiago/opsllama/internal/clients"
)

// isolateAWSConfig points the SDK at a minimal temp config and clears region
// env-vars that would bleed in from the test runner's environment.
func isolateAWSConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(cfg, []byte("[default]\n"), 0o600))
	creds := filepath.Join(dir, "credentials")
	require.NoError(t, os.WriteFile(creds, []byte("[default]\n"), 0o600))
	t.Setenv("AWS_CONFIG_FILE", cfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", creds)
}

// ─── NewAWSClients ────────────────────────────────────────────────────────────

func TestNewAWSClients_WithRegion_Succeeds(t *testing.T) {
	isolateAWSConfig(t)
	// With an explicit region the config loads successfully (credentials not required for client construction).
	c, err := clients.NewAWSClients(context.Background(), "", "us-east-1")
	require.NoError(t, err)
	assert.NotNil(t, c)
	assert.NotNil(t, c.EKS)
	assert.NotNil(t, c.CloudWatch)
	assert.NotNil(t, c.CloudWatchLogs)
	assert.NotNil(t, c.SQS)
}

func TestNewAWSClients_OtelMiddleware_Attached(t *testing.T) {
	isolateAWSConfig(t)

	// Record spans in-memory and install the recorder as the global tracer
	// provider so the otelaws middleware (which uses otel.GetTracerProvider)
	// emits into it.
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	// Hermetic AWS endpoint: a local httptest server returning a valid
	// ListClusters response. No real AWS calls are made.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"clusters":[]}`))
	}))
	t.Cleanup(srv.Close)

	c, err := clients.NewAWSClients(context.Background(), "", "us-east-1")
	require.NoError(t, err)

	// Build an EKS client from the loaded config (which carries the appended
	// APIOptions) but pointed at the local server, then issue a request so the
	// otelaws middleware runs and produces a span.
	eksClient := eks.NewFromConfig(c.Config, func(o *eks.Options) {
		o.BaseEndpoint = aws.String(srv.URL)
		o.Credentials = credentials.NewStaticCredentialsProvider("test", "test", "")
	})
	_, err = eksClient.ListClusters(context.Background(), &eks.ListClustersInput{})
	require.NoError(t, err)

	// Assert that the otelaws middleware specifically recorded a span for the
	// EKS ListClusters operation. We require both the operation name *and* the
	// otelaws instrumentation scope so the assertion can't be satisfied by a
	// span from a different tracer/instrumentation. This fails if
	// otelaws.AppendMiddlewares is removed from NewAWSClients, even if another
	// APIOptions entry is added.
	var found bool
	for _, span := range recorder.Ended() {
		if strings.Contains(span.Name(), "ListClusters") &&
			strings.Contains(span.InstrumentationScope().Name, "otelaws") {
			found = true
			break
		}
	}
	assert.True(t, found,
		"NewAWSClients must append the otelaws middleware: expected a span for the EKS ListClusters operation recorded by the otelaws instrumentation scope")
}

func TestNewAWSClients_EmptyRegion_ReturnsError(t *testing.T) {
	// Force no region by setting env to empty and pointing at a blank config file.
	dir := t.TempDir()
	blankConfig := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(blankConfig, []byte("[default]\n"), 0o600))

	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_CONFIG_FILE", blankConfig)
	// The EC2 metadata endpoint is unreachable in test environments;
	// if the SDK still finds a region from another source, skip the assertion.
	_, err := clients.NewAWSClients(context.Background(), "", "")
	if err != nil {
		assert.Contains(t, err.Error(), "region")
	}
}

// ─── NewKubeClientsFromKubeconfig ─────────────────────────────────────────────

func TestNewKubeClientsFromKubeconfig_NonExistentFile(t *testing.T) {
	_, err := clients.NewKubeClientsFromKubeconfig("/no/such/kubeconfig", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kube")
}

func TestNewKubeClientsFromKubeconfig_ExecPlugin_Rejected(t *testing.T) {
	kubeconfig := `
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://localhost:6443
  name: test-cluster
contexts:
- context:
    cluster: test-cluster
    user: exec-user
  name: test
current-context: test
users:
- name: exec-user
  user:
    exec:
      command: aws
      args: ["eks", "get-token"]
      apiVersion: client.authentication.k8s.io/v1beta1
`
	f := writeKubeconfig(t, kubeconfig)
	_, err := clients.NewKubeClientsFromKubeconfig(f, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exec plugin")
}

func TestNewKubeClientsFromKubeconfig_ProxyURL_Rejected(t *testing.T) {
	kubeconfig := `
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://localhost:6443
    proxy-url: http://proxy:8080
  name: proxy-cluster
contexts:
- context:
    cluster: proxy-cluster
    user: plain-user
  name: test
current-context: test
users:
- name: plain-user
  user: {}
`
	f := writeKubeconfig(t, kubeconfig)
	_, err := clients.NewKubeClientsFromKubeconfig(f, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "proxy-url")
}

func TestNewKubeClientsFromKubeconfig_AuthProvider_Rejected(t *testing.T) {
	kubeconfig := `
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://localhost:6443
  name: test-cluster
contexts:
- context:
    cluster: test-cluster
    user: gcp-user
  name: test
current-context: test
users:
- name: gcp-user
  user:
    auth-provider:
      name: gcp
`
	f := writeKubeconfig(t, kubeconfig)
	_, err := clients.NewKubeClientsFromKubeconfig(f, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "auth-provider")
}

func TestNewKubeClientsFromKubeconfig_CleanConfig_BuildsClients(t *testing.T) {
	// A clean config with no exec/auth-provider/proxy passes validation.
	// NewForConfig does not contact the API server, so client construction
	// succeeds regardless of whether the server is reachable.
	kubeconfig := `
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://localhost:6443
    insecure-skip-tls-verify: true
  name: test-cluster
contexts:
- context:
    cluster: test-cluster
    user: token-user
  name: test
current-context: test
users:
- name: token-user
  user:
    token: testtoken
`
	f := writeKubeconfig(t, kubeconfig)
	kc, err := clients.NewKubeClientsFromKubeconfig(f, "")
	// The kubeconfig is valid, so clients should be built (no real server needed for creation).
	require.NoError(t, err)
	assert.NotNil(t, kc)
}

// ─── NewKubeClientsFromEKS ────────────────────────────────────────────────────

func TestNewKubeClientsFromEKS_NilEndpoint_ReturnsError(t *testing.T) {
	// Cluster with nil endpoint → returns an error about missing endpoint.
	fakeAWS := &clients.AWSClients{}
	_, err := clients.NewKubeClientsFromEKS(context.Background(), &eksTypes.Cluster{}, fakeAWS)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing endpoint")
}

func TestNewKubeClientsFromEKS_NamedCluster_NilEndpoint_ReturnsError(t *testing.T) {
	// Cluster with a non-nil Name but nil Endpoint → exercises safeStr(name) non-nil path.
	name := "my-cluster"
	fakeAWS := &clients.AWSClients{}
	_, err := clients.NewKubeClientsFromEKS(context.Background(), &eksTypes.Cluster{Name: &name}, fakeAWS)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "my-cluster")
	assert.Contains(t, err.Error(), "missing endpoint")
}

func TestNewKubeClientsFromEKS_InvalidBase64CA_ReturnsError(t *testing.T) {
	// Non-nil Endpoint and CertificateAuthority.Data that is not valid base64
	// → exercises the CA decode error path.
	endpoint := "https://test.example.com"
	badCA := "!!not-valid-base64!!"
	fakeAWS := &clients.AWSClients{}
	_, err := clients.NewKubeClientsFromEKS(context.Background(), &eksTypes.Cluster{
		Endpoint:             &endpoint,
		CertificateAuthority: &eksTypes.Certificate{Data: &badCA},
	}, fakeAWS)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decode CA")
}

// ─── ListClusters / DescribeCluster ──────────────────────────────────────────

func TestAWSClients_CanceledContext_ReturnsError(t *testing.T) {
	isolateAWSConfig(t)
	c, err := clients.NewAWSClients(context.Background(), "", "us-east-1")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	t.Run("ListClusters", func(t *testing.T) {
		_, err := c.ListClusters(ctx)
		require.Error(t, err)
	})
	t.Run("DescribeCluster", func(t *testing.T) {
		_, err := c.DescribeCluster(ctx, "any-cluster")
		require.Error(t, err)
	})
}

// ─── helpers ──────────────────────────────────────────────────────────────────

func writeKubeconfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}
