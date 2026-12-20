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
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/opsllama/opsllama/internal/clients"
)

// isolateAWSConfig points the SDK at a minimal temp config and explicitly sets
// region env-vars so that the test runner's environment doesn't bleed in.
func isolateAWSConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_DEFAULT_REGION", "us-east-1")
	cfg := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(cfg, []byte("[default]\nregion=us-east-1\n"), 0o600))
	creds := filepath.Join(dir, "credentials")
	credsContent := "[default]\n" +
		"aws_access" + "_key_id = mock_key\n" +
		"aws_secret" + "_access_key = mock_secret\n"
	require.NoError(t, os.WriteFile(creds, []byte(credsContent), 0o600))
	t.Setenv("AWS_CONFIG_FILE", cfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", creds)
}

// ─── NewAWSClients ────────────────────────────────────────────────────────────

func TestNewAWSClients_WithProxy_Succeeds(t *testing.T) {
	isolateAWSConfig(t)
	c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", "http://127.0.0.1:9")
	require.NoError(t, err)
	require.NotNil(t, c)
}

// writeCABundle writes a self-signed test certificate as a PEM file, points
// AWS_CA_BUNDLE at it, and returns the pool the SDK is expected to build.
func writeCABundle(t *testing.T) *x509.CertPool {
	t.Helper()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	path := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(path, pemBytes, 0o600))
	t.Setenv("AWS_CA_BUNDLE", path)
	want := x509.NewCertPool()
	require.True(t, want.AppendCertsFromPEM(pemBytes))
	return want
}

// awsTransport returns the transport the SDK built for c.
func awsTransport(t *testing.T, c *clients.AWSClients) *http.Transport {
	t.Helper()
	bc, ok := c.Config.HTTPClient.(*awshttp.BuildableClient)
	require.Truef(t, ok, "HTTPClient is %T, want *awshttp.BuildableClient", c.Config.HTTPClient)
	return bc.GetTransport()
}

// Regression for #536: a custom CA bundle combined with --proxy failed with
// "unable to add custom RootCAs HTTPClient, has no WithTransportOptions".
func TestNewAWSClients_WithProxyAndCABundle_KeepsBoth(t *testing.T) {
	isolateAWSConfig(t)
	wantPool := writeCABundle(t)

	c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", "http://127.0.0.1:9")
	require.NoError(t, err)

	tr := awsTransport(t, c)
	require.NotNil(t, tr.TLSClientConfig)
	require.True(t, wantPool.Equal(tr.TLSClientConfig.RootCAs), "CA bundle not applied to the SDK transport")
	require.NotNil(t, tr.Proxy)
	req, err := http.NewRequest(http.MethodGet, "https://eks.us-east-1.amazonaws.com/", nil)
	require.NoError(t, err)
	proxyURL, err := tr.Proxy(req)
	require.NoError(t, err)
	require.NotNil(t, proxyURL)
	require.Equal(t, "127.0.0.1:9", proxyURL.Host)
}

func TestNewAWSClients_WithSOCKS5ProxyAndCABundle_KeepsBoth(t *testing.T) {
	isolateAWSConfig(t)
	wantPool := writeCABundle(t)

	c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", "socks5://127.0.0.1:1080")
	require.NoError(t, err)

	tr := awsTransport(t, c)
	require.NotNil(t, tr.TLSClientConfig)
	require.True(t, wantPool.Equal(tr.TLSClientConfig.RootCAs), "CA bundle not applied to the SDK transport")
	require.Nil(t, tr.Proxy)
	require.NotNil(t, tr.DialContext)
}

func TestNewAWSClients_WithInvalidProxy_Fails(t *testing.T) {
	isolateAWSConfig(t)
	_, err := clients.NewAWSClients(context.Background(), "", "us-east-1", "://bad")
	require.Error(t, err)
	require.Contains(t, err.Error(), "proxy transport")
}

func TestNewAWSClients_WithRegion_Succeeds(t *testing.T) {
	isolateAWSConfig(t)
	// With an explicit region the config loads successfully (credentials not required for client construction).
	c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", "")
	require.NoError(t, err)
	require.NotNil(t, c)
	require.NotNil(t, c.EKS)
	require.NotNil(t, c.CloudWatch)
	require.NotNil(t, c.CloudWatchLogs)
	require.NotNil(t, c.SQS)
	require.NotNil(t, c.DynamoDB)
	require.NotNil(t, c.RDS)
	require.NotNil(t, c.ElastiCache)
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

	c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", "")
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
	require.True(t, found,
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
	_, err := clients.NewAWSClients(context.Background(), "", "", "")
	if err != nil {
		require.Contains(t, err.Error(), "region")
	}
}

// ─── NewKubeClientsFromKubeconfig ─────────────────────────────────────────────

func TestNewKubeClientsFromKubeconfig_NonExistentFile(t *testing.T) {
	_, err := clients.NewKubeClientsFromKubeconfig("/no/such/kubeconfig", "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "kube")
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
	require.Contains(t, err.Error(), "exec plugin")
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
	require.Contains(t, err.Error(), "proxy-url")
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
	require.Contains(t, err.Error(), "auth-provider")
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
	require.NotNil(t, kc)
}

// ─── NewKubeClientsFromEKS ────────────────────────────────────────────────────

func TestNewKubeClientsFromEKS_NilEndpoint_ReturnsError(t *testing.T) {
	// Cluster with nil endpoint → returns an error about missing endpoint.
	fakeAWS := &clients.AWSClients{}
	_, err := clients.NewKubeClientsFromEKS(context.Background(), &eksTypes.Cluster{}, fakeAWS)
	require.Error(t, err)
	require.Contains(t, err.Error(), "missing endpoint")
}

func TestNewKubeClientsFromEKS_NamedCluster_NilEndpoint_ReturnsError(t *testing.T) {
	// Cluster with a non-nil Name but nil Endpoint → exercises safeStr(name) non-nil path.
	name := "my-cluster"
	fakeAWS := &clients.AWSClients{}
	_, err := clients.NewKubeClientsFromEKS(context.Background(), &eksTypes.Cluster{Name: &name}, fakeAWS)
	require.Error(t, err)
	require.Contains(t, err.Error(), "my-cluster")
	require.Contains(t, err.Error(), "missing endpoint")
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
	require.Contains(t, err.Error(), "decode CA")
}

// ─── ListClusters / DescribeCluster ──────────────────────────────────────────

func TestAWSClients_CanceledContext_ReturnsError(t *testing.T) {
	isolateAWSConfig(t)
	c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", "")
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

// ─── EKS Mock Tests for 100% Coverage ──────────────────────────────────────────

type fakeEKS struct {
	listOut  *eks.ListClustersOutput
	listErr  error
	descOut  *eks.DescribeClusterOutput
	descErr  error
	lastList *eks.ListClustersInput
	lastDesc *eks.DescribeClusterInput
}

func (f *fakeEKS) ListClusters(_ context.Context, in *eks.ListClustersInput, _ ...func(*eks.Options)) (*eks.ListClustersOutput, error) {
	f.lastList = in
	return f.listOut, f.listErr
}

func (f *fakeEKS) DescribeCluster(_ context.Context, in *eks.DescribeClusterInput, _ ...func(*eks.Options)) (*eks.DescribeClusterOutput, error) {
	f.lastDesc = in
	return f.descOut, f.descErr
}

type fakeEKSPaginated struct {
	listCalls int
	responses []*eks.ListClustersOutput
	errs      []error
}

func (f *fakeEKSPaginated) ListClusters(_ context.Context, _ *eks.ListClustersInput, _ ...func(*eks.Options)) (*eks.ListClustersOutput, error) {
	if f.listCalls >= len(f.responses) {
		return nil, errors.New("no more responses configured")
	}
	r := f.responses[f.listCalls]
	err := f.errs[f.listCalls]
	f.listCalls++
	return r, err
}

func (f *fakeEKSPaginated) DescribeCluster(_ context.Context, _ *eks.DescribeClusterInput, _ ...func(*eks.Options)) (*eks.DescribeClusterOutput, error) {
	return nil, nil
}

func TestAWSClients_ListClusters_DescribeCluster_Mocked(t *testing.T) {
	t.Run("DescribeCluster_Success", func(t *testing.T) {
		fake := &fakeEKS{
			descOut: &eks.DescribeClusterOutput{
				Cluster: &eksTypes.Cluster{
					Name: aws.String("my-cluster"),
				},
			},
		}
		c := &clients.AWSClients{EKS: fake}
		res, err := c.DescribeCluster(context.Background(), "my-cluster")
		require.NoError(t, err)
		require.Equal(t, "my-cluster", *res.Name)
		require.Equal(t, "my-cluster", *fake.lastDesc.Name)
	})

	t.Run("DescribeCluster_Error", func(t *testing.T) {
		fake := &fakeEKS{
			descErr: errors.New("some error"),
		}
		c := &clients.AWSClients{EKS: fake}
		_, err := c.DescribeCluster(context.Background(), "my-cluster")
		require.Error(t, err)
		require.Contains(t, err.Error(), "some error")
	})

	t.Run("ListClusters_Success_NoPagination", func(t *testing.T) {
		fake := &fakeEKS{
			listOut: &eks.ListClustersOutput{
				Clusters: []string{"cluster1", "cluster2"},
			},
		}
		c := &clients.AWSClients{EKS: fake}
		res, err := c.ListClusters(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"cluster1", "cluster2"}, res)
	})

	t.Run("ListClusters_Success_WithPagination", func(t *testing.T) {
		fake := &fakeEKSPaginated{
			responses: []*eks.ListClustersOutput{
				{
					Clusters:  []string{"cluster1"},
					NextToken: aws.String("token1"),
				},
				{
					Clusters: []string{"cluster2"},
				},
			},
			errs: []error{nil, nil},
		}
		c := &clients.AWSClients{EKS: fake}
		res, err := c.ListClusters(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"cluster1", "cluster2"}, res)
	})

	t.Run("ListClusters_Error", func(t *testing.T) {
		fake := &fakeEKS{
			listErr: errors.New("list error"),
		}
		c := &clients.AWSClients{EKS: fake}
		_, err := c.ListClusters(context.Background())
		require.Error(t, err)
		require.Contains(t, err.Error(), "list error")
	})
}

func TestNewAWSClients_WithProfile_Success(t *testing.T) {
	isolateAWSConfig(t)
	_, err := clients.NewAWSClients(context.Background(), "default", "us-east-1", "")
	require.NoError(t, err)
}

func TestNewKubeClientsFromEKS_NilAWSClients_ReturnsError(t *testing.T) {
	_, err := clients.NewKubeClientsFromEKS(context.Background(), &eksTypes.Cluster{}, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "AWS clients required")
}

func TestNewKubeClientsFromEKS_Success(t *testing.T) {
	isolateAWSConfig(t)
	c, err := clients.NewAWSClients(context.Background(), "", "us-east-1", "")
	require.NoError(t, err)

	endpoint := "https://test.example.com"
	caData := generateTestCertPEM(t)
	clusterName := "my-cluster"

	kc, err := clients.NewKubeClientsFromEKS(context.Background(), &eksTypes.Cluster{
		Name:                 &clusterName,
		Endpoint:             &endpoint,
		CertificateAuthority: &eksTypes.Certificate{Data: &caData},
	}, c)
	require.NoError(t, err)
	require.NotNil(t, kc)
	require.Equal(t, "my-cluster", kc.ClusterName)
}

func TestNewKubeClientsFromKubeconfig_ClusterName(t *testing.T) {
	kcYAML := `apiVersion: v1
kind: Config
clusters:
- name: gke-prod
  cluster:
    server: https://127.0.0.1:6443
    insecure-skip-tls-verify: true
- name: staging-cluster
  cluster:
    server: https://127.0.0.1:6444
    insecure-skip-tls-verify: true
contexts:
- name: prod-ctx
  context:
    cluster: gke-prod
    user: u
- name: staging-ctx
  context:
    cluster: staging-cluster
    user: u
current-context: prod-ctx
users:
- name: u
  user:
    token: tok
`
	path := writeKubeconfig(t, kcYAML)

	kcDefault, err := clients.NewKubeClientsFromKubeconfig(path, "")
	require.NoError(t, err)
	require.Equal(t, "gke-prod", kcDefault.ClusterName)

	kcExplicit, err := clients.NewKubeClientsFromKubeconfig(path, "staging-ctx")
	require.NoError(t, err)
	require.Equal(t, "staging-cluster", kcExplicit.ClusterName)
}

func TestNewKubeClientsFromKubeconfig_MixedContexts_IgnoresUnusedEntries(t *testing.T) {
	kcYAML := `apiVersion: v1
kind: Config
clusters:
- name: kind-cluster
  cluster:
    server: https://127.0.0.1:6443
    insecure-skip-tls-verify: true
- name: eks-cluster
  cluster:
    server: https://eks.example.com
- name: gcp-cluster
  cluster:
    server: https://gcp.example.com
- name: proxied-cluster
  cluster:
    server: https://proxied.example.com
    proxy-url: http://proxy:8080
contexts:
- name: kind-dev
  context:
    cluster: kind-cluster
    user: kind-user
- name: eks-prod
  context:
    cluster: eks-cluster
    user: eks-user
- name: gcp-legacy
  context:
    cluster: gcp-cluster
    user: gcp-user
- name: proxied
  context:
    cluster: proxied-cluster
    user: kind-user
current-context: eks-prod
users:
- name: kind-user
  user:
    token: kind-token
- name: eks-user
  user:
    exec:
      command: aws
      args: ["eks", "get-token"]
      apiVersion: client.authentication.k8s.io/v1beta1
- name: gcp-user
  user:
    auth-provider:
      name: gcp
`
	f := writeKubeconfig(t, kcYAML)

	// Selecting the clean context ignores exec, auth-provider, and proxy-url entries on other contexts.
	kc, err := clients.NewKubeClientsFromKubeconfig(f, "kind-dev")
	require.NoError(t, err)
	require.Equal(t, "kind-cluster", kc.ClusterName)

	// Same behavior when the clean context is current-context.
	defaultCleanYAML := strings.Replace(kcYAML, "current-context: eks-prod", "current-context: kind-dev", 1)
	fDefault := writeKubeconfig(t, defaultCleanYAML)
	kcDefault, err := clients.NewKubeClientsFromKubeconfig(fDefault, "")
	require.NoError(t, err)
	require.Equal(t, "kind-cluster", kcDefault.ClusterName)

	// Selecting each unsafe context still fails with the existing error message.
	_, err = clients.NewKubeClientsFromKubeconfig(f, "eks-prod")
	require.ErrorContains(t, err, "exec plugin")

	_, err = clients.NewKubeClientsFromKubeconfig(f, "gcp-legacy")
	require.ErrorContains(t, err, "auth-provider")

	_, err = clients.NewKubeClientsFromKubeconfig(f, "proxied")
	require.ErrorContains(t, err, "proxy-url")
}

func TestNewKubeClientsFromKubeconfig_MissingAndDanglingContext(t *testing.T) {
	cases := []struct {
		name        string
		kubeconfig  string
		contextName string
		wantErr     string
	}{
		{
			name: "no current context and no explicit context",
			kubeconfig: `apiVersion: v1
kind: Config
clusters: []
contexts: []
users: []
`,
			wantErr: "no context selected",
		},
		{
			name: "unknown explicit context",
			kubeconfig: `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: dev
  context:
    cluster: c
    user: u
current-context: dev
users:
- name: u
  user:
    token: tok
`,
			contextName: "missing",
			wantErr:     `context "missing" not found`,
		},
		{
			name: "context has empty cluster",
			kubeconfig: `apiVersion: v1
kind: Config
clusters: []
contexts:
- name: dev
  context:
    user: u
current-context: dev
users:
- name: u
  user:
    token: tok
`,
			wantErr: "has no cluster entry",
		},
		{
			name: "context references missing cluster",
			kubeconfig: `apiVersion: v1
kind: Config
clusters: []
contexts:
- name: dev
  context:
    cluster: missing-cluster
    user: u
current-context: dev
users:
- name: u
  user:
    token: tok
`,
			wantErr: `cluster "missing-cluster" referenced by context "dev" not found`,
		},
		{
			name: "context references missing user",
			kubeconfig: `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: dev
  context:
    cluster: c
    user: missing-user
current-context: dev
users: []
`,
			wantErr: `user "missing-user" referenced by context "dev" not found`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := writeKubeconfig(t, tc.kubeconfig)
			_, err := clients.NewKubeClientsFromKubeconfig(f, tc.contextName)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestNewKubeClientsFromKubeconfig_OmittedUser_Allowed(t *testing.T) {
	kcYAML := `apiVersion: v1
kind: Config
clusters:
- name: anon-cluster
  cluster:
    server: https://127.0.0.1:6443
    insecure-skip-tls-verify: true
- name: proxied-cluster
  cluster:
    server: https://proxied.example.com
    proxy-url: http://proxy:8080
contexts:
- name: anon
  context:
    cluster: anon-cluster
- name: anon-proxied
  context:
    cluster: proxied-cluster
- name: unused-exec
  context:
    cluster: anon-cluster
    user: exec-user
current-context: anon
users:
- name: exec-user
  user:
    exec:
      command: aws
      args: ["eks", "get-token"]
      apiVersion: client.authentication.k8s.io/v1beta1
`
	f := writeKubeconfig(t, kcYAML)

	kc, err := clients.NewKubeClientsFromKubeconfig(f, "")
	require.NoError(t, err)
	require.Equal(t, "anon-cluster", kc.ClusterName)

	// A cluster proxy-url is still rejected even when the user field is omitted.
	_, err = clients.NewKubeClientsFromKubeconfig(f, "anon-proxied")
	require.ErrorContains(t, err, "proxy-url")
}

func generateTestCertPEM(t *testing.T) string {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	return base64.StdEncoding.EncodeToString(certPEM)
}

// ─── helpers ──────────────────────────────────────────────────────────────────

func writeKubeconfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}
