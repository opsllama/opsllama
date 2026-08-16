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

package eks_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	ekstools "github.com/devops-thiago/opsllama/internal/tools/eks"
)

// ─── ListClustersTool ─────────────────────────────────────────────────────────

func TestListClusters_Metadata(t *testing.T) {
	tool := ekstools.ListClustersTool{}
	require.Equal(t, "eks_list_clusters", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestListClusters_Validate_AlwaysOK(t *testing.T) {
	tool := ekstools.ListClustersTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{}`))
	require.Nil(t, failEnv)
	require.NotNil(t, args)
}

func TestListClusters_Execute_NoAWSClient(t *testing.T) {
	tool := ekstools.ListClustersTool{}
	deps := tools.Deps{} // no AWS client
	env, err := tool.Execute(context.Background(), struct{}{}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "no AWS client is configured")
}

// ─── DescribeClusterTool ──────────────────────────────────────────────────────

func TestDescribeCluster_Metadata(t *testing.T) {
	tool := ekstools.DescribeClusterTool{}
	require.Equal(t, "eks_describe_cluster", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeCluster_Validate_MissingName(t *testing.T) {
	tool := ekstools.DescribeClusterTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestDescribeCluster_Validate_InvalidJSON(t *testing.T) {
	tool := ekstools.DescribeClusterTool{}
	_, failEnv := tool.Validate(json.RawMessage(`not-json`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestDescribeCluster_Validate_ValidName(t *testing.T) {
	tool := ekstools.DescribeClusterTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"name":"my-cluster"}`))
	require.Nil(t, failEnv)
	a := args.(ekstools.DescribeClusterArgs)
	require.Equal(t, "my-cluster", a.Name)
}

func TestDescribeCluster_Execute_NoAWSClient(t *testing.T) {
	tool := ekstools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"name":"test"}`))
	deps := tools.Deps{} // no AWS client
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "no AWS client is configured")
}

// ─── guard integration: breaker open ─────────────────────────────────────────

func TestListClusters_Execute_BreakerOpen(t *testing.T) {
	// Exhaust the EKS breaker so the next call sees ErrOpenState.
	breakers := guard.NewBreakers()
	permErr := errors.New("require.AnError")
	for i := 0; i < 5; i++ {
		_, _ = breakers.EKS.Execute(func() (any, error) { return nil, permErr })
	}
	deps := tools.Deps{
		Breakers: breakers,
		// AWS is nil → the nil-check triggers first, BEFORE withEKSBreaker.
		// To test the breaker path, we need a non-nil AWS — but we don't have
		// a real one. Instead, verify the tool returns OutcomeError gracefully.
	}
	tool := ekstools.ListClustersTool{}
	env, err := tool.Execute(context.Background(), struct{}{}, deps)
	require.NoError(t, err)
	// no AWS → OutcomeError from the nil guard (not from the breaker)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

// ─── withEKSBreaker via open-circuit with non-nil AWS ─────────────────────────
// When deps.Breakers is non-nil and the EKS breaker is open, withEKSBreaker
// must return OutcomeBreakerOpen without ever calling the underlying function
// (so a nil EKS sub-client never panics).

func TestListClusters_Execute_OpenBreaker_NonNilAWS(t *testing.T) {
	breakers := guard.NewBreakers()
	permErr := errors.New("permanent failure")
	for i := 0; i < 5; i++ {
		_, _ = breakers.EKS.Execute(func() (any, error) { return nil, permErr })
	}
	// Non-nil AWSClients but zero-value (EKS sub-client is nil).
	// The breaker is open so the fn() closure is never invoked – no panic.
	deps := tools.Deps{
		Breakers: breakers,
		AWS:      &clients.AWSClients{},
	}
	tool := ekstools.ListClustersTool{}
	env, err := tool.Execute(context.Background(), struct{}{}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

func newTestAWSClients(t *testing.T, srv *httptest.Server) *clients.AWSClients {
	t.Helper()
	// Isolate from the test runner's ~/.aws/config to prevent SSO session errors.
	dir := t.TempDir()
	blankCfg := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(blankCfg, []byte("[default]\n"), 0o600))
	t.Setenv("AWS_CONFIG_FILE", blankCfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))

	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(
		ctx,
		config.WithRegion("us-west-2"),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("TEST", "TEST", "")),
	)
	require.NoError(t, err)
	c := eks.NewFromConfig(cfg, func(o *eks.Options) {
		o.BaseEndpoint = aws.String(srv.URL)
	})
	return &clients.AWSClients{EKS: c, Config: cfg}
}

func TestListClusters_Execute_MockAWS_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/clusters" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"clusters": []string{"cluster-a", "cluster-b"},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	tool := ekstools.ListClustersTool{}
	deps := tools.Deps{
		AWS:    newTestAWSClients(t, srv),
		Target: tools.Target{Region: "us-west-2"},
		Limits: tools.Limits{MaxToolBytes: 4096},
	}
	env, err := tool.Execute(context.Background(), struct{}{}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "2 cluster")
	require.Contains(t, env.Summary, "us-west-2")
	require.False(t, env.Truncated)
}

func TestListClusters_Execute_MockAWS_Truncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/clusters" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			names := make([]string, 50)
			for i := range names {
				names[i] = "very-long-cluster-name-for-padding"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"clusters": names})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	tool := ekstools.ListClustersTool{}
	deps := tools.Deps{
		AWS:    newTestAWSClients(t, srv),
		Target: tools.Target{Region: "eu-west-1"},
		Limits: tools.Limits{MaxToolBytes: 80},
	}
	env, err := tool.Execute(context.Background(), struct{}{}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated")
}

func TestDescribeCluster_Execute_MockAWS_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/clusters/my-cluster" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"cluster": map[string]any{
					"name":            "my-cluster",
					"status":          "ACTIVE",
					"version":         "1.28",
					"platformVersion": "eks.5",
					"endpoint":        "https://example.eks.local",
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	tool := ekstools.DescribeClusterTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"name":"my-cluster"}`))
	require.Nil(t, failEnv)
	deps := tools.Deps{AWS: newTestAWSClients(t, srv)}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "my-cluster")
	require.Contains(t, env.Summary, "ACTIVE")
	require.Contains(t, env.Summary, "1.28")
}

func TestDescribeCluster_Execute_OpenBreaker_NonNilAWS(t *testing.T) {
	breakers := guard.NewBreakers()
	permErr := errors.New("permanent failure")
	for i := 0; i < 5; i++ {
		_, _ = breakers.EKS.Execute(func() (any, error) { return nil, permErr })
	}
	deps := tools.Deps{
		Breakers: breakers,
		AWS:      &clients.AWSClients{},
	}
	tool := ekstools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"name":"test-cluster"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}
