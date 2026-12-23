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

package doctor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sversion "k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/opsllama/opsllama/internal/config"
	"github.com/opsllama/opsllama/internal/doctor"
	"github.com/opsllama/opsllama/internal/llm"
)

type fakeOllama struct {
	version    string
	versionErr error
	info       doctor.OllamaInfo
	inspectErr error
}

func (f fakeOllama) Version(context.Context) (string, error) {
	return f.version, f.versionErr
}

func (f fakeOllama) InspectModel(context.Context) (doctor.OllamaInfo, error) {
	return f.info, f.inspectErr
}

type fakeSTS struct {
	id  doctor.STSIdentity
	err error
}

func (f fakeSTS) GetCallerIdentity(context.Context) (doctor.STSIdentity, error) {
	return f.id, f.err
}

type fakeEKS struct {
	errs map[string]error
}

func (f fakeEKS) DescribeCluster(_ context.Context, name string) error {
	return f.errs[name]
}

type fakeProm struct {
	err error
}

func (f fakeProm) Check(context.Context) error {
	return f.err
}

type fakeMCP struct {
	path        string
	pathErr     error
	names       []string
	loadErr     error
	checkFn     func(ctx context.Context, name string) (int, error)
	toolCounts  map[string]int
	serverErrs  map[string]error
	hadDeadline map[string]bool
}

func (f *fakeMCP) ConfigPath() (string, error) {
	return f.path, f.pathErr
}

func (f *fakeMCP) LoadServers(string) ([]string, error) {
	return f.names, f.loadErr
}

func (f *fakeMCP) CheckServer(ctx context.Context, name string) (int, error) {
	if f.hadDeadline != nil {
		_, ok := ctx.Deadline()
		f.hadDeadline[name] = ok
	}
	if f.checkFn != nil {
		return f.checkFn(ctx, name)
	}
	if err := f.serverErrs[name]; err != nil {
		return 0, err
	}
	return f.toolCounts[name], nil
}

type errWriterStub struct {
	err error
}

func (e errWriterStub) Write([]byte) (int, error) {
	return 0, e.err
}

func allowAllKube(t *testing.T, ver string) *fake.Clientset {
	t.Helper()
	cs := fake.NewClientset()
	cs.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &k8sversion.Info{GitVersion: ver}
	cs.PrependReactor("create", "selfsubjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview).DeepCopy()
		sar.Status = authorizationv1.SubjectAccessReviewStatus{Allowed: true}
		return true, sar, nil
	})
	return cs
}

func findCheck(t *testing.T, r doctor.Report, group, name string) doctor.Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.Group == group && c.Name == name {
			return c
		}
	}
	t.Fatalf("check %s/%s not found in %+v", group, name, r.Checks)
	return doctor.Check{}
}

func TestRun_AllHealthyKubeconfigMode(t *testing.T) {
	cfg := &config.Config{
		Model:      "qwen3.8:27b",
		OllamaHost: "http://localhost:11434",
		NumCtx:     32768,
		Namespace:  "payments",
	}
	report := doctor.Run(context.Background(), doctor.Options{
		Cfg: cfg,
		Ollama: fakeOllama{
			version: "0.6.5",
			info: doctor.OllamaInfo{
				Capabilities:         []string{"completion", "tools"},
				ServingContextLength: 65536,
				ModelContextLength:   131072,
			},
		},
		KubeClusters:    []doctor.KubeCluster{{Name: "", Kube: allowAllKube(t, "v1.32.1")}},
		PerCheckTimeout: time.Second,
	})

	require.True(t, report.OK)
	require.False(t, report.HasFailure())
	require.Equal(t, doctor.StatusPass, findCheck(t, report, "ollama", "server").Status)
	require.Equal(t, doctor.StatusPass, findCheck(t, report, "ollama", "model").Status)
	require.Equal(t, doctor.StatusPass, findCheck(t, report, "ollama", "num-ctx").Status)
	require.Equal(t, doctor.StatusSkip, findCheck(t, report, "aws", "credentials").Status)
	require.Equal(t, doctor.StatusPass, findCheck(t, report, "kubernetes", "api-server").Status)
	require.Equal(t, doctor.StatusPass, findCheck(t, report, "kubernetes", "auth").Status)
	require.Equal(t, doctor.StatusPass, findCheck(t, report, "kubernetes", "rbac:pods").Status)
	require.Equal(t, doctor.StatusPass, findCheck(t, report, "kubernetes", "rbac:pods/log").Status)
	require.Equal(t, doctor.StatusSkip, findCheck(t, report, "prometheus", "server").Status)
	require.Equal(t, doctor.StatusSkip, findCheck(t, report, "mcp", "servers").Status)
	require.Equal(t, 0, report.Summary.Fail)
}

func TestRun_OllamaFailuresAndNumCtxPaths(t *testing.T) {
	t.Run("init error skips model and num-ctx", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:       &config.Config{Model: "m"},
			OllamaErr: errors.New("bad host"),
		})
		require.True(t, r.HasFailure())
		require.Equal(t, doctor.StatusFail, findCheck(t, r, "ollama", "server").Status)
		require.Equal(t, doctor.StatusSkip, findCheck(t, r, "ollama", "model").Status)
		require.Equal(t, doctor.StatusSkip, findCheck(t, r, "ollama", "num-ctx").Status)
	})

	t.Run("unreachable server skips model and num-ctx", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:    &config.Config{Model: "m"},
			Ollama: fakeOllama{versionErr: llm.ErrUnreachable},
		})
		require.True(t, r.HasFailure())
		require.Equal(t, doctor.StatusFail, findCheck(t, r, "ollama", "server").Status)
		require.Equal(t, doctor.StatusSkip, findCheck(t, r, "ollama", "model").Status)
		require.Equal(t, doctor.StatusSkip, findCheck(t, r, "ollama", "num-ctx").Status)
	})

	t.Run("empty host with version succeeds", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:    &config.Config{Model: "m", NumCtx: 0},
			Ollama: fakeOllama{version: "0.6.0", info: doctor.OllamaInfo{Capabilities: []string{"tools"}}},
		})
		require.Contains(t, findCheck(t, r, "ollama", "server").Detail, "version 0.6.0")
		require.Equal(t, doctor.StatusSkip, findCheck(t, r, "ollama", "num-ctx").Status)
	})

	t.Run("missing model shows pull hint", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:    &config.Config{Model: "qwen3.5:4b", NumCtx: 8192},
			Ollama: fakeOllama{version: "0.6.0", inspectErr: llm.ErrModelNotFound},
		})
		chk := findCheck(t, r, "ollama", "model")
		require.Equal(t, doctor.StatusFail, chk.Status)
		require.Contains(t, chk.Hint, "ollama pull qwen3.5:4b")
		require.Equal(t, doctor.StatusSkip, findCheck(t, r, "ollama", "num-ctx").Status)
	})

	t.Run("generic inspect error", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:    &config.Config{Model: "qwen3.5:4b"},
			Ollama: fakeOllama{version: "0.6.0", inspectErr: errors.New("boom")},
		})
		chk := findCheck(t, r, "ollama", "model")
		require.Equal(t, doctor.StatusFail, chk.Status)
		require.Contains(t, chk.Detail, "boom")
	})

	t.Run("no tool support and num-ctx exceeds model limit", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{Model: "llama3:8b", NumCtx: 65536},
			Ollama: fakeOllama{
				version: "0.6.0",
				info:    doctor.OllamaInfo{Capabilities: []string{"completion"}, ModelContextLength: 32768},
			},
		})
		require.Equal(t, doctor.StatusFail, findCheck(t, r, "ollama", "model").Status)
		ctxChk := findCheck(t, r, "ollama", "num-ctx")
		require.Equal(t, doctor.StatusFail, ctxChk.Status)
		require.Contains(t, ctxChk.Detail, "65536 exceeds model context length (32768)")
		require.Contains(t, ctxChk.Hint, "32768")
	})

	t.Run("num-ctx warns when model limit unknown", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:          &config.Config{Model: "m", NumCtx: 16384},
			Ollama:       fakeOllama{version: "0.6.0", info: doctor.OllamaInfo{Capabilities: []string{"tools"}}},
			KubeClusters: []doctor.KubeCluster{{Kube: allowAllKube(t, "v1.32.0")}},
		})
		require.True(t, r.OK)
		ctxChk := findCheck(t, r, "ollama", "num-ctx")
		require.Equal(t, doctor.StatusWarn, ctxChk.Status)
		require.False(t, ctxChk.Required)
	})
}

func TestRun_AWSPaths(t *testing.T) {
	t.Run("EKS passes with region, STS, and DescribeCluster", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{Model: "m", Cluster: "prod", Region: "us-east-1"},
			AWS: &doctor.AWSProbe{
				Region: "us-east-1",
				STS:    fakeSTS{id: doctor.STSIdentity{Account: "123456789012", Arn: "arn:aws:iam::123456789012:user/sre"}},
				EKS:    fakeEKS{errs: map[string]error{}},
			},
		})
		require.Equal(t, doctor.StatusPass, findCheck(t, r, "aws", "region").Status)
		cred := findCheck(t, r, "aws", "credentials")
		require.Equal(t, doctor.StatusPass, cred.Status)
		require.Contains(t, cred.Detail, "123456789012")
		require.Equal(t, doctor.StatusPass, findCheck(t, r, "aws", "eks:prod").Status)
	})

	t.Run("EKS fails when region missing and init errors", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{Model: "m", Clusters: []string{"prod"}},
			AWS: &doctor.AWSProbe{InitErr: errors.New("region is required")},
		})
		require.Equal(t, doctor.StatusFail, findCheck(t, r, "aws", "region").Status)
		require.Equal(t, doctor.StatusFail, findCheck(t, r, "aws", "credentials").Status)
		require.Equal(t, doctor.StatusSkip, findCheck(t, r, "aws", "eks:prod").Status)
	})

	t.Run("STS error skips EKS DescribeCluster", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{Model: "m", Cluster: "prod", Region: "us-west-2"},
			AWS: &doctor.AWSProbe{
				Region: "us-west-2",
				STS:    fakeSTS{err: errors.New("ExpiredToken")},
				EKS:    fakeEKS{},
			},
		})
		require.Equal(t, doctor.StatusFail, findCheck(t, r, "aws", "credentials").Status)
		require.Equal(t, doctor.StatusSkip, findCheck(t, r, "aws", "eks:prod").Status)
	})

	t.Run("DescribeCluster failure reported per cluster", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{Model: "m", Clusters: []string{"a", "b"}, Region: "us-east-1"},
			AWS: &doctor.AWSProbe{
				Region: "us-east-1",
				STS:    fakeSTS{id: doctor.STSIdentity{Account: "111"}},
				EKS:    fakeEKS{errs: map[string]error{"b": errors.New("AccessDenied")}},
			},
		})
		require.Equal(t, "account 111", findCheck(t, r, "aws", "credentials").Detail)
		require.Equal(t, doctor.StatusPass, findCheck(t, r, "aws", "eks:a").Status)
		eksB := findCheck(t, r, "aws", "eks:b")
		require.Equal(t, doctor.StatusFail, eksB.Status)
		require.Contains(t, eksB.Detail, "AccessDenied")
	})

	t.Run("region-only with nil STS skips STS cleanly", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{Model: "m", Region: "eu-west-1"},
			AWS: &doctor.AWSProbe{Region: "eu-west-1"},
		})
		require.Equal(t, doctor.StatusPass, findCheck(t, r, "aws", "region").Status)
		require.Equal(t, doctor.StatusSkip, findCheck(t, r, "aws", "credentials").Status)
	})
}

func TestRun_KubernetesPaths(t *testing.T) {
	t.Run("connect error uses EKS hint when cluster set", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:            &config.Config{Cluster: "prod"},
			KubeConnectErr: errors.New("describe failed"),
		})
		chk := findCheck(t, r, "kubernetes", "connect")
		require.Equal(t, doctor.StatusFail, chk.Status)
		require.Contains(t, chk.Hint, "eks:DescribeCluster")
	})

	t.Run("nil client inside cluster slice", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:          &config.Config{},
			KubeClusters: []doctor.KubeCluster{{Name: "a"}, {Name: "b", Kube: allowAllKube(t, "v1.32.0")}},
		})
		require.Equal(t, doctor.StatusFail, findCheck(t, r, "kubernetes/a", "connect").Status)
		require.Equal(t, doctor.StatusPass, findCheck(t, r, "kubernetes/b", "api-server").Status)
	})

	t.Run("401 stops RBAC checks and distinguishes from 403", func(t *testing.T) {
		cs := fake.NewClientset()
		cs.PrependReactor("list", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, k8serrors.NewUnauthorized("expired token")
		})
		cs.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = nil
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:          &config.Config{},
			KubeClusters: []doctor.KubeCluster{{Kube: cs}},
		})
		auth := findCheck(t, r, "kubernetes", "auth")
		require.Equal(t, doctor.StatusFail, auth.Status)
		require.Contains(t, auth.Detail, "401")
		require.Contains(t, auth.Hint, "RBAC changes do not fix a 401")
		for _, c := range r.Checks {
			require.NotContains(t, c.Name, "rbac:")
		}
	})

	t.Run("403 on namespace list passes auth and reports SSAR denials", func(t *testing.T) {
		cs := fake.NewClientset()
		cs.PrependReactor("list", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "namespaces"}, "", errors.New("denied"))
		})
		cs.PrependReactor("create", "selfsubjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			sar := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview).DeepCopy()
			ra := sar.Spec.ResourceAttributes
			allowed := true
			reason := ""
			if ra.Resource == "pods" && ra.Subresource == "" && ra.Verb == "list" {
				allowed = false
				reason = "missing role binding"
			}
			if ra.Group == "metrics.k8s.io" {
				allowed = false
			}
			sar.Status = authorizationv1.SubjectAccessReviewStatus{Allowed: allowed, Reason: reason}
			return true, sar, nil
		})
		cs.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &k8sversion.Info{GitVersion: "v1.31.0"}

		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:          &config.Config{Namespace: ""},
			KubeClusters: []doctor.KubeCluster{{Kube: cs}},
		})
		auth := findCheck(t, r, "kubernetes", "auth")
		require.Equal(t, doctor.StatusPass, auth.Status)
		require.Contains(t, auth.Detail, "403")

		pods := findCheck(t, r, "kubernetes", "rbac:pods")
		require.Equal(t, doctor.StatusFail, pods.Status)
		require.True(t, pods.Required)
		require.Contains(t, pods.Detail, "denied (list)")
		require.Contains(t, pods.Detail, "allowed: get")
		require.Contains(t, pods.Detail, "missing role binding")

		metricsPods := findCheck(t, r, "kubernetes", "rbac:metrics/pods")
		require.Equal(t, doctor.StatusWarn, metricsPods.Status)
		require.False(t, metricsPods.Required)
	})

	t.Run("non-auth error on namespace list fails auth", func(t *testing.T) {
		cs := fake.NewClientset()
		cs.PrependReactor("list", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("connection reset")
		})
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:          &config.Config{},
			KubeClusters: []doctor.KubeCluster{{Kube: cs}},
		})
		auth := findCheck(t, r, "kubernetes", "auth")
		require.Equal(t, doctor.StatusFail, auth.Status)
		require.Contains(t, auth.Detail, "connection reset")
	})

	t.Run("SSAR API error stops remaining RBAC checks", func(t *testing.T) {
		cs := fake.NewClientset()
		cs.PrependReactor("create", "selfsubjectaccessreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, k8serrors.NewUnauthorized("token expired")
		})
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:          &config.Config{},
			KubeClusters: []doctor.KubeCluster{{Kube: cs}},
		})
		pods := findCheck(t, r, "kubernetes", "rbac:pods")
		require.Equal(t, doctor.StatusFail, pods.Status)
		require.Contains(t, pods.Hint, "401")
	})

	t.Run("SSAR non-401 error warns and stops", func(t *testing.T) {
		cs := fake.NewClientset()
		cs.PrependReactor("create", "selfsubjectaccessreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("rate limited")
		})
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:          &config.Config{},
			KubeClusters: []doctor.KubeCluster{{Kube: cs}},
		})
		pods := findCheck(t, r, "kubernetes", "rbac:pods")
		require.Equal(t, doctor.StatusWarn, pods.Status)
		require.False(t, pods.Required)
	})
}

func TestRun_PrometheusAndMCPPaths(t *testing.T) {
	t.Run("prometheus pass when enabled", func(t *testing.T) {
		promURL := (&url.URL{
			Scheme: "https",
			User:   url.UserPassword("demo-user", "demo-token"),
			Host:   "prom.example.com",
			Path:   "/api",
		}).String()
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:        &config.Config{EnablePrometheus: true, PrometheusURL: promURL},
			Prometheus: fakeProm{},
		})
		chk := findCheck(t, r, "prometheus", "server")
		require.Equal(t, doctor.StatusPass, chk.Status)
		require.Equal(t, "https://prom.example.com", chk.Detail)
	})

	t.Run("prometheus URL without flag warns note", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg:        &config.Config{PrometheusURL: "http://prom:9090"},
			Prometheus: fakeProm{},
		})
		chk := findCheck(t, r, "prometheus", "server")
		require.Equal(t, doctor.StatusPass, chk.Status)
		require.Contains(t, chk.Detail, "--enable-prometheus is off")
	})

	t.Run("prometheus init error fails when enabled and warns otherwise", func(t *testing.T) {
		r1 := doctor.Run(context.Background(), doctor.Options{
			Cfg:           &config.Config{EnablePrometheus: true, PrometheusURL: "http://bad"},
			PrometheusErr: errors.New("bad proxy"),
		})
		require.Equal(t, doctor.StatusFail, findCheck(t, r1, "prometheus", "server").Status)

		r2 := doctor.Run(context.Background(), doctor.Options{
			Cfg:           &config.Config{PrometheusURL: "http://bad"},
			PrometheusErr: errors.New("bad proxy"),
		})
		require.Equal(t, doctor.StatusWarn, findCheck(t, r2, "prometheus", "server").Status)
	})

	t.Run("prometheus 401, 403, and network hints", func(t *testing.T) {
		r401 := doctor.Run(context.Background(), doctor.Options{
			Cfg:        &config.Config{EnablePrometheus: true, PrometheusURL: "http://prom"},
			Prometheus: fakeProm{err: errors.New("401 Unauthorized")},
		})
		require.Contains(t, findCheck(t, r401, "prometheus", "server").Hint, "secrets-file")

		r403 := doctor.Run(context.Background(), doctor.Options{
			Cfg:        &config.Config{EnablePrometheus: true, PrometheusURL: "http://prom"},
			Prometheus: fakeProm{err: errors.New("403 Forbidden")},
		})
		require.Contains(t, findCheck(t, r403, "prometheus", "server").Hint, "HTTP 403")

		rNet := doctor.Run(context.Background(), doctor.Options{
			Cfg:        &config.Config{EnablePrometheus: true, PrometheusURL: "http://prom"},
			Prometheus: fakeProm{err: errors.New("connection refused")},
		})
		require.Contains(t, findCheck(t, rNet, "prometheus", "server").Hint, "reachable")
	})

	t.Run("MCP config flag without enable-mcp warns without connecting", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{MCPConfig: "/tmp/mcp.json"},
		})
		chk := findCheck(t, r, "mcp", "config")
		require.Equal(t, doctor.StatusWarn, chk.Status)
		require.False(t, chk.Required)
	})

	t.Run("MCP nil probe, path err, missing path, load err", func(t *testing.T) {
		rNil := doctor.Run(context.Background(), doctor.Options{Cfg: &config.Config{EnableMCP: true}})
		require.Equal(t, doctor.StatusFail, findCheck(t, rNil, "mcp", "config").Status)

		rPathErr := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{EnableMCP: true},
			MCP: &fakeMCP{pathErr: errors.New("stat failed")},
		})
		require.Equal(t, doctor.StatusFail, findCheck(t, rPathErr, "mcp", "config").Status)

		rNoPath := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{EnableMCP: true},
			MCP: &fakeMCP{},
		})
		require.Contains(t, findCheck(t, rNoPath, "mcp", "config").Detail, "no MCP config")

		rLoadErr := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{EnableMCP: true},
			MCP: &fakeMCP{path: "/tmp/mcp.json", loadErr: errors.New("invalid json")},
		})
		require.Contains(t, findCheck(t, rLoadErr, "mcp", "config").Detail, "invalid json")
	})

	t.Run("MCP reports per-server pass and fail with per-server deadline", func(t *testing.T) {
		deadlines := make(map[string]bool)
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{EnableMCP: true},
			MCP: &fakeMCP{
				path:        "/tmp/mcp.json",
				names:       []string{"grafana", "pagerduty"},
				toolCounts:  map[string]int{"grafana": 5},
				serverErrs:  map[string]error{"pagerduty": errors.New("dial failed")},
				hadDeadline: deadlines,
			},
			PerCheckTimeout: 2 * time.Second,
		})
		require.Equal(t, doctor.StatusPass, findCheck(t, r, "mcp", "config").Status)
		require.Equal(t, doctor.StatusPass, findCheck(t, r, "mcp", "grafana").Status)
		require.Contains(t, findCheck(t, r, "mcp", "grafana").Detail, "5 tools")
		require.Equal(t, doctor.StatusFail, findCheck(t, r, "mcp", "pagerduty").Status)
		require.True(t, deadlines["grafana"])
		require.True(t, deadlines["pagerduty"])
	})

	t.Run("MCP slow server times out without blocking next server", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{EnableMCP: true},
			MCP: &fakeMCP{
				path:  "/tmp/mcp.json",
				names: []string{"stalled", "healthy"},
				checkFn: func(ctx context.Context, name string) (int, error) {
					if name == "stalled" {
						<-ctx.Done()
						return 0, ctx.Err()
					}
					return 3, nil
				},
			},
			PerCheckTimeout: 20 * time.Millisecond,
		})
		stalled := findCheck(t, r, "mcp", "stalled")
		require.Equal(t, doctor.StatusFail, stalled.Status)
		require.Contains(t, stalled.Detail, "deadline exceeded")
		healthy := findCheck(t, r, "mcp", "healthy")
		require.Equal(t, doctor.StatusPass, healthy.Status)
		require.Contains(t, healthy.Detail, "3 tools")
	})
}

func TestRenderTableAndJSON(t *testing.T) {
	report := doctor.Report{
		Checks: []doctor.Check{
			{Group: "ollama", Name: "server", Status: doctor.StatusPass, Required: true, Detail: "http://localhost:11434"},
			{Group: "ollama", Name: "num-ctx", Status: doctor.StatusFail, Required: true, Detail: "too big", Hint: "lower --num-ctx"},
			{Name: "standalone", Status: doctor.StatusWarn, Detail: "heads up"},
		},
		Summary: doctor.Summary{Pass: 1, Warn: 1, Fail: 1},
		OK:      false,
	}

	var tableBuf bytes.Buffer
	require.NoError(t, doctor.RenderTable(&tableBuf, report))
	out := tableBuf.String()
	require.Contains(t, out, "STATUS")
	require.Contains(t, out, "PASS")
	require.Contains(t, out, "ollama/server")
	require.Contains(t, out, "FAIL")
	require.Contains(t, out, "hint: lower --num-ctx")
	require.Contains(t, out, "Summary: 1 passed, 1 warned, 1 failed, 0 skipped")

	var jsonBuf bytes.Buffer
	require.NoError(t, doctor.RenderJSON(&jsonBuf, report))
	var decoded doctor.Report
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &decoded))
	require.Equal(t, report, decoded)

	require.Error(t, doctor.RenderTable(errWriterStub{err: errors.New("write failed")}, report))
}

func TestRun_NilConfigAndScrubbing(t *testing.T) {
	r := doctor.Run(context.Background(), doctor.Options{
		Ollama: fakeOllama{version: "0.6.5", info: doctor.OllamaInfo{Capabilities: []string{"tools"}}},
	})
	require.Equal(t, doctor.StatusPass, findCheck(t, r, "ollama", "server").Status)
	require.Equal(t, doctor.StatusFail, findCheck(t, r, "kubernetes", "connect").Status)
}

func TestRun_KubeServerVersionRESTPaths(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		wantStatus doctor.Status
		wantSubstr string
	}{
		{name: "200 ok", status: http.StatusOK, body: `{"gitVersion":"v1.33.0"}`, wantStatus: doctor.StatusPass, wantSubstr: "v1.33.0"},
		{name: "403 reachable", status: http.StatusForbidden, body: `{"kind":"Status","status":"Failure","reason":"Forbidden","code":403}`, wantStatus: doctor.StatusPass, wantSubstr: "403"},
		{name: "401 unauthorized", status: http.StatusUnauthorized, body: `{"kind":"Status","status":"Failure","reason":"Unauthorized","code":401}`, wantStatus: doctor.StatusFail, wantSubstr: "401"},
		{name: "500 server error", status: http.StatusInternalServerError, body: `{"kind":"Status","status":"Failure","message":"boom","code":500}`, wantStatus: doctor.StatusFail, wantSubstr: "error on the server"},
		{name: "invalid json", status: http.StatusOK, body: `{bad`, wantStatus: doctor.StatusFail, wantSubstr: "invalid"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			cs, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
			require.NoError(t, err)
			r := doctor.Run(context.Background(), doctor.Options{
				Cfg:          &config.Config{},
				KubeClusters: []doctor.KubeCluster{{Kube: cs}},
			})
			chk := findCheck(t, r, "kubernetes", "api-server")
			require.Equal(t, tc.wantStatus, chk.Status)
			require.Contains(t, chk.Detail, tc.wantSubstr)
		})
	}
}

func TestRun_BareHostAndEmptyPromDetail(t *testing.T) {
	r := doctor.Run(context.Background(), doctor.Options{
		Cfg:        &config.Config{Model: "m", OllamaHost: "localhost:11434", EnablePrometheus: true, PrometheusURL: "://bad"},
		Ollama:     fakeOllama{version: "0.6.5", info: doctor.OllamaInfo{Capabilities: []string{"tools"}}},
		Prometheus: fakeProm{},
	})
	require.Contains(t, findCheck(t, r, "ollama", "server").Detail, "localhost:11434")
	require.Equal(t, doctor.StatusPass, findCheck(t, r, "prometheus", "server").Status)
}

func TestRun_EmptyPromURLStillCheckedWhenFlagTrue(t *testing.T) {
	r := doctor.Run(context.Background(), doctor.Options{
		Cfg:        &config.Config{EnablePrometheus: true},
		Prometheus: fakeProm{},
	})
	chk := findCheck(t, r, "prometheus", "server")
	require.Equal(t, doctor.StatusPass, chk.Status)
	require.Equal(t, "reachable and authenticated", chk.Detail)
}

type failingFlushWriter struct {
	remaining int
	err       error
}

func (f *failingFlushWriter) Write(p []byte) (int, error) {
	if f.remaining <= 0 {
		return 0, f.err
	}
	f.remaining--
	return len(p), nil
}

func TestRenderTable_WriteErrorOnSummary(t *testing.T) {
	w := &failingFlushWriter{remaining: 1, err: errors.New("summary write failed")}
	err := doctor.RenderTable(w, doctor.Report{
		Checks: []doctor.Check{{Group: "a", Name: "b", Status: doctor.StatusPass, Detail: "ok"}},
	})
	require.ErrorContains(t, err, "summary write failed")
}

func TestRun_OllamaToolSupportStates(t *testing.T) {
	cases := []struct {
		name         string
		info         doctor.OllamaInfo
		inspectErr   error
		wantStatus   doctor.Status
		wantRequired bool
		wantOK       bool
		wantHintSub  string
	}{
		{
			name:         "explicit yes",
			info:         doctor.OllamaInfo{ToolSupport: llm.ToolSupportYes},
			wantStatus:   doctor.StatusPass,
			wantRequired: true,
			wantOK:       true,
		},
		{
			name:         "explicit no",
			info:         doctor.OllamaInfo{ToolSupport: llm.ToolSupportNo, Capabilities: []string{"completion"}},
			wantStatus:   doctor.StatusFail,
			wantRequired: true,
			wantOK:       false,
		},
		{
			name:         "unknown with empty capabilities warns non-required",
			info:         doctor.OllamaInfo{ToolSupport: llm.ToolSupportUnknown},
			wantStatus:   doctor.StatusWarn,
			wantRequired: false,
			wantOK:       true,
			wantHintSub:  "Verify",
		},
		{
			name:         "model not found shows ollama pull hint",
			inspectErr:   llm.ErrModelNotFound,
			wantStatus:   doctor.StatusFail,
			wantRequired: true,
			wantOK:       false,
			wantHintSub:  "ollama pull",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := doctor.Run(context.Background(), doctor.Options{
				Cfg:          &config.Config{Model: "test-model"},
				Ollama:       fakeOllama{version: "0.6.5", info: tc.info, inspectErr: tc.inspectErr},
				KubeClusters: []doctor.KubeCluster{{Kube: allowAllKube(t, "v1.32.0")}},
			})
			chk := findCheck(t, r, "ollama", "model")
			require.Equal(t, tc.wantStatus, chk.Status)
			require.Equal(t, tc.wantRequired, chk.Required)
			require.Equal(t, tc.wantOK, r.OK)
			if tc.wantHintSub != "" {
				require.Contains(t, chk.Hint, tc.wantHintSub)
			}
		})
	}
}

func TestDoctor_VLLMAndLlamaCppProfiles(t *testing.T) {
	t.Run("vllm tool support unknown warns with vllm hint and checks num-ctx", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{
				Backend: config.BackendVLLM,
				LLMHost: "http://vllm.local:8000",
				Model:   "Qwen/Qwen3-8B",
				NumCtx:  16384,
			},
			Ollama: fakeOllama{
				version: "0.8.5",
				info: doctor.OllamaInfo{
					ToolSupport:          llm.ToolSupportUnknown,
					ServingContextLength: 32768,
				},
			},
			KubeClusters: []doctor.KubeCluster{{Kube: allowAllKube(t, "v1.32.0")}},
		})
		srv := findCheck(t, r, "vllm", "server")
		require.Equal(t, doctor.StatusPass, srv.Status)
		require.Contains(t, srv.Detail, "http://vllm.local:8000")

		mdl := findCheck(t, r, "vllm", "model")
		require.Equal(t, doctor.StatusWarn, mdl.Status)
		require.False(t, mdl.Required)
		require.Contains(t, mdl.Hint, "--enable-auto-tool-choice")

		ctxChk := findCheck(t, r, "vllm", "num-ctx")
		require.Equal(t, doctor.StatusPass, ctxChk.Status)
		require.True(t, r.OK)
	})

	t.Run("vllm model not found and num-ctx unavailable", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{
				Backend: config.BackendVLLM,
				LLMHost: "http://vllm.local:8000",
				Model:   "missing",
			},
			Ollama:       fakeOllama{version: "0.8.5", inspectErr: llm.ErrModelNotFound},
			KubeClusters: []doctor.KubeCluster{{Kube: allowAllKube(t, "v1.32.0")}},
		})
		mdl := findCheck(t, r, "vllm", "model")
		require.Equal(t, doctor.StatusFail, mdl.Status)
		require.Contains(t, mdl.Detail, "not served by vllm")
		require.Contains(t, mdl.Hint, "/v1/models")

		r2 := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{
				Backend: config.BackendVLLM,
				LLMHost: "http://vllm.local:8000",
				Model:   "m",
				NumCtx:  8192,
			},
			Ollama:       fakeOllama{version: "0.8.5", info: doctor.OllamaInfo{ToolSupport: llm.ToolSupportUnknown}},
			KubeClusters: []doctor.KubeCluster{{Kube: allowAllKube(t, "v1.32.0")}},
		})
		ctxChk := findCheck(t, r2, "vllm", "num-ctx")
		require.Equal(t, doctor.StatusWarn, ctxChk.Status)
		require.Contains(t, ctxChk.Detail, "/v1/models")
	})

	t.Run("llamacpp tool support unknown warns with jinja hint and num-ctx unavailable mentions props", func(t *testing.T) {
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{
				Backend: config.BackendLlamaCpp,
				LLMHost: "http://llama.local:8080",
				Model:   "qwen3.5",
				NumCtx:  8192,
			},
			Ollama:       fakeOllama{version: "b5123", info: doctor.OllamaInfo{ToolSupport: llm.ToolSupportUnknown}},
			KubeClusters: []doctor.KubeCluster{{Kube: allowAllKube(t, "v1.32.0")}},
		})
		srv := findCheck(t, r, "llamacpp", "server")
		require.Equal(t, doctor.StatusPass, srv.Status)
		require.Contains(t, srv.Detail, "http://llama.local:8080")

		mdl := findCheck(t, r, "llamacpp", "model")
		require.Equal(t, doctor.StatusWarn, mdl.Status)
		require.False(t, mdl.Required)
		require.Contains(t, mdl.Hint, "--jinja")

		ctxChk := findCheck(t, r, "llamacpp", "num-ctx")
		require.Equal(t, doctor.StatusWarn, ctxChk.Status)
		require.Contains(t, ctxChk.Detail, "/props")
	})

	t.Run("ollama env-only OLLAMA_HOST displayed truthfully in server check", func(t *testing.T) {
		t.Setenv("OLLAMA_HOST", "http://gpu-box:11434")
		r := doctor.Run(context.Background(), doctor.Options{
			Cfg: &config.Config{
				Backend:    config.BackendOllama,
				OllamaHost: config.DefaultOllamaHost,
				Model:      "qwen3.8:27b",
			},
			Ollama:       fakeOllama{version: "0.40.25", info: doctor.OllamaInfo{ToolSupport: llm.ToolSupportYes}},
			KubeClusters: []doctor.KubeCluster{{Kube: allowAllKube(t, "v1.32.0")}},
		})
		srv := findCheck(t, r, "ollama", "server")
		require.Equal(t, doctor.StatusPass, srv.Status)
		require.Contains(t, srv.Detail, "http://gpu-box:11434")
		require.NotContains(t, srv.Detail, "localhost:11434")
	})

	t.Run("non-ollama init error and unreachable hints for vllm and llamacpp", func(t *testing.T) {
		rInit := doctor.Run(context.Background(), doctor.Options{
			Cfg:          &config.Config{Backend: config.BackendVLLM, Model: "m"},
			KubeClusters: []doctor.KubeCluster{{Kube: allowAllKube(t, "v1.32.0")}},
		})
		chkInit := findCheck(t, rInit, "vllm", "server")
		require.Equal(t, doctor.StatusFail, chkInit.Status)
		require.Contains(t, chkInit.Detail, "vllm client could not be initialized")
		require.Contains(t, chkInit.Hint, "--llm-host")

		rVLLM := doctor.Run(context.Background(), doctor.Options{
			Cfg:          &config.Config{Backend: config.BackendVLLM, Model: "m"},
			Ollama:       fakeOllama{versionErr: errors.New("down")},
			KubeClusters: []doctor.KubeCluster{{Kube: allowAllKube(t, "v1.32.0")}},
		})
		require.Contains(t, findCheck(t, rVLLM, "vllm", "server").Hint, "vllm serve")

		rLlama := doctor.Run(context.Background(), doctor.Options{
			Cfg:          &config.Config{Backend: config.BackendLlamaCpp, Model: "m"},
			Ollama:       fakeOllama{versionErr: errors.New("down")},
			KubeClusters: []doctor.KubeCluster{{Kube: allowAllKube(t, "v1.32.0")}},
		})
		require.Contains(t, findCheck(t, rLlama, "llamacpp", "server").Hint, "llama-server")
	})
}
