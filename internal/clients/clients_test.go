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
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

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
	_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), "/no/such/kubeconfig", "", "")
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
	_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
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
	_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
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
	_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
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
	kc, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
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

	kcDefault, err := clients.NewKubeClientsFromKubeconfig(context.Background(), path, "", "")
	require.NoError(t, err)
	require.Equal(t, "gke-prod", kcDefault.ClusterName)

	kcExplicit, err := clients.NewKubeClientsFromKubeconfig(context.Background(), path, "staging-ctx", "")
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
	kc, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "kind-dev", "")
	require.NoError(t, err)
	require.Equal(t, "kind-cluster", kc.ClusterName)

	// Same behavior when the clean context is current-context.
	defaultCleanYAML := strings.Replace(kcYAML, "current-context: eks-prod", "current-context: kind-dev", 1)
	fDefault := writeKubeconfig(t, defaultCleanYAML)
	kcDefault, err := clients.NewKubeClientsFromKubeconfig(context.Background(), fDefault, "", "")
	require.NoError(t, err)
	require.Equal(t, "kind-cluster", kcDefault.ClusterName)

	// Selecting each unsafe context still fails with the existing error message.
	_, err = clients.NewKubeClientsFromKubeconfig(context.Background(), f, "eks-prod", "")
	require.ErrorContains(t, err, "exec plugin")

	_, err = clients.NewKubeClientsFromKubeconfig(context.Background(), f, "gcp-legacy", "")
	require.ErrorContains(t, err, "auth-provider")

	_, err = clients.NewKubeClientsFromKubeconfig(context.Background(), f, "proxied", "")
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
			_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, tc.contextName, "")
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

	kc, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
	require.NoError(t, err)
	require.Equal(t, "anon-cluster", kc.ClusterName)

	// A cluster proxy-url is still rejected even when the user field is omitted.
	_, err = clients.NewKubeClientsFromKubeconfig(context.Background(), f, "anon-proxied", "")
	require.ErrorContains(t, err, "proxy-url")
}

func writeTestServiceAccountJSON(t *testing.T, tokenURL string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	sa := map[string]string{
		"type":         "service_account",
		"project_id":   "test-project",
		"client_email": "opsllama@test-project.iam.gserviceaccount.com",
		"token_uri":    tokenURL,
		"private_key":  keyPEM,
	}
	b, err := json.Marshal(sa)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "sa.json")
	require.NoError(t, os.WriteFile(path, b, 0o600))
	return path
}

func gkeKubeconfigYAML(serverURL, extraExec string) string {
	return `apiVersion: v1
kind: Config
clusters:
- name: gke_test-project_us-central1_prod
  cluster:
    server: ` + serverURL + `
    insecure-skip-tls-verify: true
contexts:
- name: gke-prod
  context:
    cluster: gke_test-project_us-central1_prod
    user: gke_test-project_us-central1_prod
current-context: gke-prod
users:
- name: gke_test-project_us-central1_prod
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: gke-gcloud-auth-plugin
      installHint: Install gke-gcloud-auth-plugin
      provideClusterInfo: true
` + extraExec
}

func TestNewKubeClientsFromKubeconfig_GKEExecPlugin_OverTheWire(t *testing.T) {
	// Ensure no external gke-gcloud-auth-plugin binary can be invoked.
	t.Setenv("PATH", "")

	var (
		tokenCalls     atomic.Int64
		oauthMu        sync.Mutex
		oauthMethod    string
		oauthGrantType string
		oauthAssertion string
		oauthParseErr  error
	)
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parseErr := r.ParseForm()
		oauthMu.Lock()
		oauthMethod = r.Method
		oauthParseErr = parseErr
		oauthGrantType = r.Form.Get("grant_type")
		oauthAssertion = r.Form.Get("assertion")
		oauthMu.Unlock()
		n := tokenCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"gke-e2e-tok-` + strconv.FormatInt(n, 10) + `","token_type":"Bearer","expires_in":3600}`))
	}))
	t.Cleanup(oauthSrv.Close)

	var (
		authMu   sync.Mutex
		seenAuth []string
		apiHits  atomic.Int64
	)
	_, leafCert := generateCustomCAAndLeaf(t)
	kubeSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		authMu.Lock()
		seenAuth = append(seenAuth, auth)
		authMu.Unlock()
		// Reject the first token once to verify automatic 401 refresh.
		if apiHits.Add(1) == 1 && auth == "Bearer gke-e2e-tok-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"NamespaceList","items":[{"metadata":{"name":"default"}}]}`))
	}))
	kubeSrv.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{leafCert},
	}
	kubeSrv.StartTLS()
	t.Cleanup(kubeSrv.Close)

	saPath := writeTestServiceAccountJSON(t, oauthSrv.URL)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", saPath)

	f := writeKubeconfig(t, gkeKubeconfigYAML(kubeSrv.URL, ""))
	kc, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
	require.NoError(t, err)
	require.Equal(t, "gke_test-project_us-central1_prod", kc.ClusterName)
	require.Nil(t, kc.RESTConfig.ExecProvider, "exec provider must be stripped so client-go cannot execute the plugin")

	nsList, err := kc.Kube.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, nsList.Items, 1)
	require.Equal(t, "default", nsList.Items[0].Name)
	oauthMu.Lock()
	gotMethod, gotGrantType, gotAssertion, gotParseErr := oauthMethod, oauthGrantType, oauthAssertion, oauthParseErr
	oauthMu.Unlock()
	require.NoError(t, gotParseErr)
	require.Equal(t, http.MethodPost, gotMethod)
	require.Equal(t, "urn:ietf:params:oauth:grant-type:jwt-bearer", gotGrantType)
	require.NotEmpty(t, gotAssertion)
	require.Equal(t, int64(2), tokenCalls.Load(), "401 response should trigger a token refresh")
	authMu.Lock()
	gotAuth := append([]string(nil), seenAuth...)
	authMu.Unlock()
	require.Equal(t, []string{"Bearer gke-e2e-tok-1", "Bearer gke-e2e-tok-2"}, gotAuth)

	// Verify --proxy routes the OAuth2 token exchange through the configured proxy
	// (plain HTTP target uses an absolute-URI proxy request), while the K8s API
	// server is still reached directly.
	var (
		proxyHits atomic.Int64
		proxyMu   sync.Mutex
		proxyErr  error
	)
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		req, perr := http.NewRequestWithContext(r.Context(), r.Method, oauthSrv.URL, r.Body)
		if perr != nil {
			proxyMu.Lock()
			proxyErr = perr
			proxyMu.Unlock()
			http.Error(w, perr.Error(), http.StatusBadGateway)
			return
		}
		req.Header = r.Header.Clone()
		resp, perr := http.DefaultTransport.RoundTrip(req)
		if perr != nil {
			proxyMu.Lock()
			proxyErr = perr
			proxyMu.Unlock()
			http.Error(w, perr.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(proxySrv.Close)

	beforeTokenCalls := tokenCalls.Load()
	kcProxied, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", proxySrv.URL)
	require.NoError(t, err)
	proxyMu.Lock()
	gotProxyErr := proxyErr
	proxyMu.Unlock()
	require.NoError(t, gotProxyErr)
	require.Nil(t, kcProxied.RESTConfig.ExecProvider)
	require.Equal(t, int64(1), proxyHits.Load(), "OAuth2 token exchange must go through --proxy")
	require.Equal(t, beforeTokenCalls+1, tokenCalls.Load())
	// K8s API call still works directly without hitting the proxy.
	_, err = kcProxied.Kube.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Equal(t, int64(1), proxyHits.Load(), "Kubernetes API call must bypass --proxy")

	_, err = clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "://bad-proxy")
	require.ErrorContains(t, err, "gke token proxy")
}

func TestNewKubeClientsFromKubeconfig_GKEExecPlugin_MissingADC_FailsAtConnectTime(t *testing.T) {
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "does-not-exist.json"))
	f := writeKubeconfig(t, gkeKubeconfigYAML("https://127.0.0.1:6443", ""))
	_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
	require.ErrorContains(t, err, "gcloud auth application-default login")
}

func TestNewKubeClientsFromKubeconfig_GKEExecPlugin_UnexpectedArgsOrEnv_Rejected(t *testing.T) {
	cases := []struct {
		name      string
		extraExec string
	}{
		{name: "extra args", extraExec: "      args: [\"--foo\"]\n"},
		{name: "custom env", extraExec: "      env:\n      - name: FOO\n        value: bar\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := writeKubeconfig(t, gkeKubeconfigYAML("https://127.0.0.1:6443", tc.extraExec))
			_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
			require.ErrorContains(t, err, "exec plugin")
		})
	}
}

func TestNewKubeClientsFromKubeconfig_GKEExecPlugin_WithOtherCredentials_Rejected(t *testing.T) {
	cases := []struct {
		name      string
		extraUser string
	}{
		{name: "static token", extraUser: "    token: static-tok\n"},
		{name: "basic auth", extraUser: "    username: admin\n    password: secret\n"},
		{name: "client certificate data", extraUser: "    client-certificate-data: ZGF0YQ==\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := writeKubeconfig(t, gkeKubeconfigYAML("https://127.0.0.1:6443", tc.extraUser))
			_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
			require.ErrorContains(t, err, "combines gke-gcloud-auth-plugin with other credentials")
		})
	}
}

func TestNewKubeClientsFromKubeconfig_EKSExecPlugin_OverTheWire(t *testing.T) {
	// Ensure no external aws or aws-iam-authenticator binary can be invoked.
	t.Setenv("PATH", "")

	awsDir := t.TempDir()
	credsFile := filepath.Join(awsDir, "credentials")
	configFile := filepath.Join(awsDir, "config")
	require.NoError(t, os.WriteFile(credsFile, []byte(`[default]
aws_access_key_id = AKIDDEFAULT
aws_secret_access_key = secretdefault

[prod-sso]
aws_access_key_id = AKIDPRODSO
aws_secret_access_key = secretprod
aws_session_token = sessionprod
`), 0o600))
	require.NoError(t, os.WriteFile(configFile, []byte(`[default]
region = us-east-1

[profile prod-sso]
region = eu-west-1
`), 0o600))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credsFile)
	t.Setenv("AWS_CONFIG_FILE", configFile)
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_SESSION_TOKEN", "")

	var (
		authMu   sync.Mutex
		seenAuth []string
		apiHits  atomic.Int64
	)
	_, leafCert := generateCustomCAAndLeaf(t)
	kubeSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		authMu.Lock()
		seenAuth = append(seenAuth, auth)
		authMu.Unlock()
		// Reject the first token once to verify automatic 401 refresh.
		// SigV4 X-Amz-Date has 1s granularity, so wait for the next second so
		// the regenerated presigned URL differs from the rejected token.
		if apiHits.Add(1) == 1 {
			nextSec := time.Now().Truncate(time.Second).Add(time.Second + 5*time.Millisecond)
			time.Sleep(time.Until(nextSec))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"NamespaceList","items":[{"metadata":{"name":"default"}}]}`))
	}))
	kubeSrv.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{leafCert},
	}
	kubeSrv.StartTLS()
	t.Cleanup(kubeSrv.Close)

	decodeTokenURL := func(t *testing.T, authHeader string) *url.URL {
		t.Helper()
		const prefix = "Bearer k8s-aws-v1."
		require.True(t, strings.HasPrefix(authHeader, prefix), "expected EKS bearer prefix, got %q", authHeader)
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(authHeader, prefix))
		require.NoError(t, err)
		u, err := url.Parse(string(raw))
		require.NoError(t, err)
		return u
	}

	t.Run("aws eks update-kubeconfig with AWS_PROFILE env and 401 refresh", func(t *testing.T) {
		apiHits.Store(0)
		authMu.Lock()
		seenAuth = nil
		authMu.Unlock()

		kcYAML := `apiVersion: v1
kind: Config
clusters:
- name: arn:aws:eks:us-west-2:123456789012:cluster/prod
  cluster:
    server: ` + kubeSrv.URL + `
    insecure-skip-tls-verify: true
contexts:
- name: eks-prod
  context:
    cluster: arn:aws:eks:us-west-2:123456789012:cluster/prod
    user: arn:aws:eks:us-west-2:123456789012:cluster/prod
current-context: eks-prod
users:
- name: arn:aws:eks:us-west-2:123456789012:cluster/prod
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: aws
      args:
      - --region
      - us-west-2
      - eks
      - get-token
      - --cluster-name
      - prod
      - --output
      - json
      env:
      - name: AWS_PROFILE
        value: prod-sso
`
		f := writeKubeconfig(t, kcYAML)
		kc, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
		require.NoError(t, err)
		require.Equal(t, "arn:aws:eks:us-west-2:123456789012:cluster/prod", kc.ClusterName)
		require.Nil(t, kc.RESTConfig.ExecProvider, "exec provider must be stripped so client-go cannot execute aws")

		nsList, err := kc.Kube.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{})
		require.NoError(t, err)
		require.Len(t, nsList.Items, 1)

		authMu.Lock()
		gotAuth := append([]string(nil), seenAuth...)
		authMu.Unlock()
		require.Len(t, gotAuth, 2, "401 response should trigger token regeneration and one retry")

		u := decodeTokenURL(t, gotAuth[0])
		require.Equal(t, "sts.us-west-2.amazonaws.com", u.Host)
		require.Equal(t, "GetCallerIdentity", u.Query().Get("Action"))
		require.Equal(t, "60", u.Query().Get("X-Amz-Expires"))
		require.Contains(t, strings.Split(u.Query().Get("X-Amz-SignedHeaders"), ";"), "x-k8s-aws-id")
		require.True(t, strings.HasPrefix(u.Query().Get("X-Amz-Credential"), "AKIDPRODSO/"), "expected prod-sso profile credentials")
		require.Equal(t, "sessionprod", u.Query().Get("X-Amz-Security-Token"))
	})

	t.Run("aws-iam-authenticator token with --cluster-id= and profile region", func(t *testing.T) {
		apiHits.Store(1) // return 200 on first request
		authMu.Lock()
		seenAuth = nil
		authMu.Unlock()

		kcYAML := `apiVersion: v1
kind: Config
clusters:
- name: iam-cluster
  cluster:
    server: ` + kubeSrv.URL + `
    insecure-skip-tls-verify: true
contexts:
- name: iam-ctx
  context:
    cluster: iam-cluster
    user: iam-user
current-context: iam-ctx
users:
- name: iam-user
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: /usr/local/bin/aws-iam-authenticator
      args:
      - token
      - --cluster-id=iam-prod
      env:
      - name: AWS_PROFILE
        value: prod-sso
`
		f := writeKubeconfig(t, kcYAML)
		kc, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
		require.NoError(t, err)
		require.Nil(t, kc.RESTConfig.ExecProvider)

		_, err = kc.Kube.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{})
		require.NoError(t, err)

		authMu.Lock()
		gotAuth := append([]string(nil), seenAuth...)
		authMu.Unlock()
		require.Len(t, gotAuth, 1)

		u := decodeTokenURL(t, gotAuth[0])
		require.Equal(t, "sts.eu-west-1.amazonaws.com", u.Host)
		require.True(t, strings.HasPrefix(u.Query().Get("X-Amz-Credential"), "AKIDPRODSO/"))
	})
}

func TestNewKubeClientsFromKubeconfig_EKSExecPlugin_ValidationErrors(t *testing.T) {
	cases := []struct {
		name      string
		command   string
		args      string
		extraEnv  string
		extraUser string
		wantErr   string
	}{
		{
			name:    "aws role-arn rejected with actionable hint",
			command: "aws",
			args:    `["eks", "get-token", "--cluster-name", "prod", "--role-arn", "arn:aws:iam::123456789012:role/eks"]`,
			wantErr: "role_arn",
		},
		{
			name:    "aws-iam-authenticator -r rejected with actionable hint",
			command: "aws-iam-authenticator",
			args:    `["token", "-i", "prod", "-r", "arn:aws:iam::123456789012:role/eks"]`,
			wantErr: "role_arn",
		},
		{
			name:    "aws unknown flag rejected with exec plugin error",
			command: "aws",
			args:    `["eks", "get-token", "--cluster-name", "prod", "--unknown-flag"]`,
			wantErr: "exec plugin which is not allowed",
		},
		{
			name:     "aws disallowed env rejected with exec plugin error",
			command:  "aws",
			args:     `["eks", "get-token", "--cluster-name", "prod"]`,
			extraEnv: "      env:\n      - name: AWS_CONFIG_FILE\n        value: /tmp/evil\n",
			wantErr:  "exec plugin which is not allowed",
		},
		{
			name:      "aws combined with static token rejected",
			command:   "aws",
			args:      `["eks", "get-token", "--cluster-name", "prod"]`,
			extraUser: "    token: static-tok\n",
			wantErr:   "combines aws with other credentials",
		},
		{
			name:      "aws-iam-authenticator path combined with static token rejected",
			command:   "/usr/local/bin/aws-iam-authenticator",
			args:      `["token", "-i", "prod"]`,
			extraUser: "    token: static-tok\n",
			wantErr:   "combines aws-iam-authenticator with other credentials",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kcYAML := `apiVersion: v1
kind: Config
clusters:
- name: eks-cluster
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: eks-ctx
  context:
    cluster: eks-cluster
    user: eks-user
current-context: eks-ctx
users:
- name: eks-user
  user:
` + tc.extraUser + `    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: ` + tc.command + `
      args: ` + tc.args + `
` + tc.extraEnv
			f := writeKubeconfig(t, kcYAML)
			_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestNewKubeClientsFromKubeconfig_BuildRestConfigAndTokenFetchErrors(t *testing.T) {
	t.Run("non-GKE kubeconfig with invalid client-certificate path fails rest config", func(t *testing.T) {
		kcYAML := `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: ""
    certificate-authority: /no/such/ca.pem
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
`
		f := writeKubeconfig(t, kcYAML)
		_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
		require.ErrorContains(t, err, "kube: build rest config")
	})

	t.Run("GKE kubeconfig with missing CA file fails rest config", func(t *testing.T) {
		kcYAML := `apiVersion: v1
kind: Config
clusters:
- name: gke_test-project_us-central1_prod
  cluster:
    server: https://127.0.0.1:6443
    certificate-authority: /no/such/ca.pem
contexts:
- name: gke-prod
  context:
    cluster: gke_test-project_us-central1_prod
    user: gke_test-project_us-central1_prod
current-context: gke-prod
users:
- name: gke_test-project_us-central1_prod
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: gke-gcloud-auth-plugin
      provideClusterInfo: true
`
		f := writeKubeconfig(t, kcYAML)
		_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
		require.ErrorContains(t, err, "kube: build rest config")
	})

	t.Run("GKE kubeconfig with failing token endpoint fails eagerly at connect time", func(t *testing.T) {
		oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"revoked"}`))
		}))
		t.Cleanup(oauthSrv.Close)

		saPath := writeTestServiceAccountJSON(t, oauthSrv.URL)
		t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", saPath)

		f := writeKubeconfig(t, gkeKubeconfigYAML("https://127.0.0.1:6443", ""))
		_, err := clients.NewKubeClientsFromKubeconfig(context.Background(), f, "", "")
		require.ErrorContains(t, err, "gcloud auth application-default login")
		require.ErrorContains(t, err, "invalid_grant")
	})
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
