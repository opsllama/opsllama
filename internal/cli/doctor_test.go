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

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sversion "k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/config"
	"github.com/opsllama/opsllama/internal/doctor"
)

type cliFakeOllama struct {
	version string
	info    doctor.OllamaInfo
	err     error
}

func (f cliFakeOllama) Version(context.Context) (string, error) {
	return f.version, f.err
}

func (f cliFakeOllama) InspectModel(context.Context) (doctor.OllamaInfo, error) {
	return f.info, f.err
}

func allowAllFakeKube() *fake.Clientset {
	cs := fake.NewClientset()
	cs.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &k8sversion.Info{GitVersion: "v1.32.0"}
	cs.PrependReactor("create", "selfsubjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview).DeepCopy()
		sar.Status = authorizationv1.SubjectAccessReviewStatus{Allowed: true}
		return true, sar, nil
	})
	return cs
}

func TestDoctorCmd_AcceptsSameFlagsAsRoot(t *testing.T) {
	root := NewRootCmd()
	doctorCmd, _, err := root.Find([]string{"doctor"})
	require.NoError(t, err)
	require.Equal(t, "doctor", doctorCmd.Name())

	root.Flags().VisitAll(func(f *pflag.Flag) {
		require.NotNil(t, doctorCmd.Flags().Lookup(f.Name), "doctor missing root flag --%s", f.Name)
	})
}

func TestDoctorCmd_TableAndJSONExitCodes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	orig := buildDoctorOptions
	t.Cleanup(func() { buildDoctorOptions = orig })

	t.Run("all pass exits zero with table output", func(t *testing.T) {
		buildDoctorOptions = func(_ context.Context, cfg *config.Config) (doctor.Options, func()) {
			return doctor.Options{
				Cfg: cfg,
				Ollama: cliFakeOllama{
					version: "0.6.5",
					info:    doctor.OllamaInfo{Capabilities: []string{"tools"}, ModelContextLength: 131072},
				},
				KubeClusters: []doctor.KubeCluster{{Kube: allowAllFakeKube()}},
			}, func() {}
		}

		root := NewRootCmd()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"doctor", "--namespace", "payments"})
		require.NoError(t, root.Execute())
		require.Contains(t, out.String(), "PASS")
		require.Contains(t, out.String(), "ollama/server")
		require.Contains(t, out.String(), "Summary:")
	})

	t.Run("required failure exits non-zero with JSON output", func(t *testing.T) {
		buildDoctorOptions = func(_ context.Context, cfg *config.Config) (doctor.Options, func()) {
			return doctor.Options{
				Cfg:    cfg,
				Ollama: cliFakeOllama{err: errors.New("connection refused")},
			}, func() {}
		}

		root := NewRootCmd()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"doctor", "--json"})
		err := root.Execute()
		require.ErrorIs(t, err, errDoctorFailed)

		var report doctor.Report
		require.NoError(t, json.Unmarshal(out.Bytes(), &report))
		require.False(t, report.OK)
		require.Positive(t, report.Summary.Fail)
	})

	t.Run("invalid config fails before running checks", func(t *testing.T) {
		root := NewRootCmd()
		root.SetArgs([]string{"doctor", "--enable-prometheus"})
		err := root.Execute()
		require.ErrorContains(t, err, "--prometheus-url is required")
	})

	t.Run("config file parse error returned", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("HOME", dir)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".opsllama"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".opsllama", "config.json"), []byte("{bad"), 0o600))

		root := NewRootCmd()
		root.SetArgs([]string{"doctor"})
		require.Error(t, root.Execute())
	})
}

func TestDefaultDoctorOptions_AndAdapters(t *testing.T) {
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/version":
			_, _ = w.Write([]byte(`{"version":"0.6.5"}`))
		case "/api/show":
			_, _ = w.Write([]byte(`{"capabilities":["tools"],"model_info":{"qwen3.context_length":131072}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(ollamaSrv.Close)

	promSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"scalar","result":[1700000000,"1"]}}`))
	}))
	t.Cleanup(promSrv.Close)

	mcpFile := filepath.Join(t.TempDir(), "mcp.json")
	require.NoError(t, os.WriteFile(mcpFile, []byte(`{"mcpServers":{"broken":{"url":"http://127.0.0.1:1/mcp"}}}`), 0o600))

	prevInCluster := newInClusterKubeClients
	t.Cleanup(func() { newInClusterKubeClients = prevInCluster })
	newInClusterKubeClients = func() (*clients.KubeClients, error) {
		return &clients.KubeClients{Kube: allowAllFakeKube()}, nil
	}

	cfg := &config.Config{
		Model:            "qwen3.8:27b",
		OllamaHost:       ollamaSrv.URL,
		NumCtx:           32768,
		EnablePrometheus: true,
		PrometheusURL:    promSrv.URL,
		EnableMCP:        true,
		MCPConfig:        mcpFile,
	}

	opts, cleanup := defaultDoctorOptions(context.Background(), cfg)
	t.Cleanup(cleanup)

	require.NotNil(t, opts.Ollama)
	ver, err := opts.Ollama.Version(context.Background())
	require.NoError(t, err)
	require.Equal(t, "0.6.5", ver)
	info, err := opts.Ollama.InspectModel(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"tools"}, info.Capabilities)
	require.Equal(t, 131072, info.ModelContextLength)

	require.Len(t, opts.KubeClusters, 1)
	require.NotNil(t, opts.KubeClusters[0].Kube)

	require.NotNil(t, opts.Prometheus)
	require.NoError(t, opts.Prometheus.Check(context.Background()))

	require.NotNil(t, opts.MCP)
	path, err := opts.MCP.ConfigPath()
	require.NoError(t, err)
	require.Equal(t, mcpFile, path)
	names, err := opts.MCP.LoadServers(path)
	require.NoError(t, err)
	require.Equal(t, []string{"broken"}, names)
	_, err = opts.MCP.CheckServer(context.Background(), "broken")
	require.Error(t, err)
}

func TestSortedKubeClusters(t *testing.T) {
	clusters := sortedKubeClusters(map[string]*clients.KubeClients{
		"b": {Kube: fake.NewClientset()},
		"a": nil,
	})
	require.Len(t, clusters, 2)
	require.Equal(t, "a", clusters[0].Name)
	require.Nil(t, clusters[0].Kube)
	require.Equal(t, "b", clusters[1].Name)
	require.NotNil(t, clusters[1].Kube)
}

func TestBuildDoctorAWSProbe(t *testing.T) {
	require.Nil(t, buildDoctorAWSProbe(context.Background(), &config.Config{}, nil))

	prevAWS := newAWSClients
	t.Cleanup(func() { newAWSClients = prevAWS })
	newAWSClients = func(context.Context, string, string, string) (*clients.AWSClients, error) {
		return nil, errors.New("region required")
	}

	probe := buildDoctorAWSProbe(context.Background(), &config.Config{Cluster: "prod"}, nil)
	require.NotNil(t, probe)
	require.ErrorContains(t, probe.InitErr, "region required")
}

type fakeEKSClient struct {
	err error
}

func (f fakeEKSClient) DescribeCluster(context.Context, *eks.DescribeClusterInput, ...func(*eks.Options)) (*eks.DescribeClusterOutput, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &eks.DescribeClusterOutput{Cluster: &eksTypes.Cluster{Name: aws.String("prod")}}, nil
}

func (f fakeEKSClient) ListClusters(context.Context, *eks.ListClustersInput, ...func(*eks.Options)) (*eks.ListClustersOutput, error) {
	return &eks.ListClustersOutput{}, nil
}

func TestDoctorAdapters_AWSAndMCP(t *testing.T) {
	stsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult><Account>123456789012</Account><Arn>arn:aws:iam::123456789012:user/sre</Arn><UserId>AIDATEST</UserId></GetCallerIdentityResult></GetCallerIdentityResponse>`))
	}))
	t.Cleanup(stsSrv.Close)

	awsCfg := aws.Config{
		Region:      "us-east-1",
		Credentials: credentials.NewStaticCredentialsProvider("test-key", "test-secret", ""),
	}
	stsClient := sts.NewFromConfig(awsCfg, func(o *sts.Options) {
		o.BaseEndpoint = aws.String(stsSrv.URL)
	})
	stsAdapter := &stsProbeAdapter{client: stsClient}
	id, err := stsAdapter.GetCallerIdentity(context.Background())
	require.NoError(t, err)
	require.Equal(t, "123456789012", id.Account)
	require.Equal(t, "arn:aws:iam::123456789012:user/sre", id.Arn)

	awsClients := &clients.AWSClients{Config: awsCfg, EKS: fakeEKSClient{}}
	probe := buildDoctorAWSProbe(context.Background(), &config.Config{Cluster: "prod"}, awsClients)
	require.NotNil(t, probe)
	require.Equal(t, "us-east-1", probe.Region)
	require.NoError(t, probe.EKS.DescribeCluster(context.Background(), "prod"))

	mcpServer := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "test-mcp", Version: "1.0.0"}, nil)
	mcpsdk.AddTool(mcpServer, &mcpsdk.Tool{Name: "ping", Description: "ping"}, func(_ context.Context, _ *mcpsdk.CallToolRequest, _ struct{}) (*mcpsdk.CallToolResult, struct{}, error) {
		return &mcpsdk.CallToolResult{}, struct{}{}, nil
	})
	mcpHTTP := httptest.NewServer(mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server {
		return mcpServer
	}, nil))
	t.Cleanup(mcpHTTP.Close)

	mcpFile := filepath.Join(t.TempDir(), "mcp.json")
	require.NoError(t, os.WriteFile(mcpFile, []byte(`{"mcpServers":{"demo":{"url":"`+mcpHTTP.URL+`"}}}`), 0o600))

	adapter := &mcpProbeAdapter{explicitPath: mcpFile}
	names, err := adapter.LoadServers(mcpFile)
	require.NoError(t, err)
	require.Equal(t, []string{"demo"}, names)
	toolCount, err := adapter.CheckServer(context.Background(), "demo")
	require.NoError(t, err)
	require.Equal(t, 1, toolCount)

	_, err = adapter.CheckServer(context.Background(), "unknown")
	require.ErrorContains(t, err, "not loaded")

	_, err = adapter.LoadServers(filepath.Join(t.TempDir(), "missing.json"))
	require.Error(t, err)
}

func TestDefaultDoctorOptions_MalformedProxyPropagatesToAllProbes(t *testing.T) {
	cfg := &config.Config{
		Model:            "qwen3.8:27b",
		ProxyURL:         "://bad",
		Region:           "us-east-1",
		EnablePrometheus: true,
		PrometheusURL:    "http://prom.local:9090",
		EnableMCP:        true,
	}
	opts, cleanup := defaultDoctorOptions(context.Background(), cfg)
	t.Cleanup(cleanup)

	require.ErrorContains(t, opts.OllamaErr, "proxy:")
	require.ErrorContains(t, opts.KubeConnectErr, "proxy:")
	require.ErrorContains(t, opts.PrometheusErr, "proxy:")
	require.ErrorContains(t, opts.MCPErr, "proxy:")
	require.NotNil(t, opts.AWS)
	require.ErrorContains(t, opts.AWS.InitErr, "proxy:")

	rep := doctor.Run(context.Background(), opts)
	require.True(t, rep.HasFailure())
	groupsSeen := map[string]string{}
	for _, c := range rep.Checks {
		if c.Status == doctor.StatusFail {
			groupsSeen[c.Group] = c.Detail
		}
	}
	for _, group := range []string{"ollama", "kubernetes", "aws", "prometheus", "mcp"} {
		require.Contains(t, groupsSeen[group], "proxy:", "group %s should surface proxy error", group)
	}
}
