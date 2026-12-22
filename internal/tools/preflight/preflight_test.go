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

package preflight_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	promapi "github.com/prometheus/client_golang/api"
	prometheusv1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	version "k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/discovery"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/tools"
	"github.com/opsllama/opsllama/internal/tools/preflight"
)

// nonNilAWSClients returns a non-nil *clients.AWSClients zero value,
// enough to exercise the "source=eks" branch without a real AWS call.
func nonNilAWSClients() *clients.AWSClients {
	return &clients.AWSClients{}
}

func TestTargetPreflight_NameAndSchema(t *testing.T) {
	tool := preflight.Tool{}
	require.Equal(t, "target_preflight", tool.Name())
	require.NotEmpty(t, tool.Description())
	schema := tool.Schema()
	require.NotEmpty(t, schema)
}

func TestTargetPreflight_Validate(t *testing.T) {
	tool := preflight.Tool{}
	args, failEnv := tool.Validate(nil)
	require.Nil(t, failEnv)
	require.NotNil(t, args)
}

func TestTargetPreflight_Execute_WithMetrics(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	metrics := metricsfake.NewSimpleClientset()
	state := &tools.ToolState{}
	deps := tools.Deps{
		Kube:    kube,
		Metrics: metrics,
		Target:  tools.Target{Cluster: "prod", Region: "us-east-1", Namespace: "default"},
		State:   state,
	}

	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)

	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "prod")
	require.Contains(t, env.Summary, "us-east-1")
	require.Contains(t, env.Summary, "kubeconfig")

	// Metrics availability must be propagated to state.
	avail, ok := state.CachedMetricsAvailable()
	require.True(t, ok)
	require.True(t, avail)
}

func TestTargetPreflight_Execute_NoMetricsClient(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := tools.Deps{
		Kube:   kube,
		Target: tools.Target{Cluster: "c1", Namespace: "test-ns"},
	}

	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)

	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "metrics=false")
}

func TestTargetPreflight_Execute_EmptyNamespaceCoalesces(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := tools.Deps{
		Kube:   kube,
		Target: tools.Target{Cluster: "c1", Namespace: ""},
	}

	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)

	require.NoError(t, err)
	require.Contains(t, env.Summary, "all namespaces")
}

func TestTargetPreflight_Execute_SourceKubeconfig(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := tools.Deps{
		Kube:   kube,
		Target: tools.Target{Cluster: "local", Namespace: "kube-system"},
	}

	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)

	require.NoError(t, err)
	require.Contains(t, env.Summary, "kubeconfig")
}

func TestTargetPreflight_Execute_NilKube(t *testing.T) {
	// Without Kube the tool should still succeed (no API server version probe).
	deps := tools.Deps{
		Target: tools.Target{Cluster: "x", Namespace: "y"},
	}
	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)

	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}

func TestTargetPreflight_MultiCluster(t *testing.T) {
	// Build two fake k8s clients in an AllClusters map.
	kube1 := k8sfake.NewSimpleClientset()
	kube2 := k8sfake.NewSimpleClientset()
	allClusters := map[string]*clients.KubeClients{
		"prod":    {Kube: kube1},
		"staging": {Kube: kube2},
	}

	deps := tools.Deps{
		Kube:        kube1,
		AllClusters: allClusters,
		Target: tools.Target{
			Cluster:  "prod",
			Clusters: []string{"prod", "staging"},
		},
	}

	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)

	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	// Summary must mention multi-cluster count.
	require.Contains(t, env.Summary, "clusters=2")

	// Data must include the Clusters slice with both entries.
	var result preflight.Result
	require.NoError(t, json.Unmarshal(env.Data, &result))
	require.Len(t, result.Clusters, 2)

	names := make(map[string]bool)
	for _, ci := range result.Clusters {
		names[ci.Name] = true
	}
	require.True(t, names["prod"])
	require.True(t, names["staging"])
}

func TestTargetPreflight_EKS_Source(t *testing.T) {
	// deps.AWS != nil should set source="eks".
	kube := k8sfake.NewSimpleClientset()
	deps := tools.Deps{
		Kube:   kube,
		AWS:    nonNilAWSClients(),
		Target: tools.Target{Cluster: "prod", Region: "us-east-1"},
	}
	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "eks")
}

func TestTargetPreflight_ContextCancelled_Metrics(_ *testing.T) {
	// A cancelled context propagates from the metrics probe.
	kube := k8sfake.NewSimpleClientset()
	metrics := metricsfake.NewSimpleClientset()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately
	deps := tools.Deps{
		Kube:    kube,
		Metrics: metrics,
		Target:  tools.Target{Cluster: "c1"},
		State:   &tools.ToolState{},
	}
	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	_, err := tool.Execute(ctx, args, deps)
	// fake client may or may not surface context cancellation, but the call must not panic.
	_ = err
}

func TestTargetPreflight_MultiCluster_UnknownCluster(t *testing.T) {
	// One cluster in Target.Clusters is absent from AllClusters → ForCluster returns error envelope.
	kube := k8sfake.NewSimpleClientset()
	allClusters := map[string]*clients.KubeClients{
		"prod": {Kube: kube},
		// "staging" intentionally absent
	}
	deps := tools.Deps{
		Kube:        kube,
		AllClusters: allClusters,
		Target: tools.Target{
			Cluster:  "prod",
			Clusters: []string{"prod", "staging"},
		},
	}
	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var result preflight.Result
	require.NoError(t, json.Unmarshal(env.Data, &result))
	require.Len(t, result.Clusters, 2)
	// The unknown cluster must carry an error message.
	var stagingInfo preflight.ClusterInfo
	for _, ci := range result.Clusters {
		if ci.Name == "staging" {
			stagingInfo = ci
		}
	}
	require.NotEmpty(t, stagingInfo.Error)
}

type errorDiscovery struct {
	discovery.DiscoveryInterfaces
}

func (errorDiscovery) ServerVersion() (*version.Info, error) {
	return nil, errors.New("discovery error")
}

func (errorDiscovery) ServerVersionWithContext(context.Context) (*version.Info, error) {
	return nil, errors.New("discovery error")
}

type errDiscoveryKube struct {
	*k8sfake.Clientset
}

func (e errDiscoveryKube) Discovery() discovery.DiscoveryInterfaces {
	return errorDiscovery{DiscoveryInterfaces: e.Clientset.Discovery()}
}

func TestTargetPreflight_DiscoveryError(t *testing.T) {
	kube := errDiscoveryKube{Clientset: k8sfake.NewSimpleClientset()}
	deps := tools.Deps{
		Kube:   kube,
		Target: tools.Target{Cluster: "c1", Namespace: "default"},
	}

	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var result preflight.Result
	require.NoError(t, json.Unmarshal(env.Data, &result))
	require.Empty(t, result.APIServerVersion)
}

func TestTargetPreflight_Execute_MetricsContextCancelled(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	metrics := metricsfake.NewSimpleClientset()
	metrics.PrependReactor("list", "nodes", func(_ k8stesting.Action) (handled bool, ret runtime.Object, err error) {
		return true, nil, context.Canceled
	})

	deps := tools.Deps{
		Kube:    kube,
		Metrics: metrics,
		Target:  tools.Target{Cluster: "prod"},
	}

	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	_, err := tool.Execute(context.Background(), args, deps)
	require.ErrorIs(t, err, context.Canceled)
}

func TestTargetPreflight_MultiCluster_KubernetesNullOrError(t *testing.T) {
	kube1 := k8sfake.NewSimpleClientset()
	kube2 := errDiscoveryKube{Clientset: k8sfake.NewSimpleClientset()}
	allClusters := map[string]*clients.KubeClients{
		"prod":    {Kube: kube1},
		"staging": {Kube: nil},
		"dev":     {Kube: kube2},
	}

	deps := tools.Deps{
		Kube:        kube1,
		AllClusters: allClusters,
		Target: tools.Target{
			Cluster:  "prod",
			Clusters: []string{"prod", "staging", "dev"},
		},
	}

	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var result preflight.Result
	require.NoError(t, json.Unmarshal(env.Data, &result))
	require.Len(t, result.Clusters, 3)

	var stagingInfo, devInfo preflight.ClusterInfo
	for _, ci := range result.Clusters {
		if ci.Name == "staging" {
			stagingInfo = ci
		}
		if ci.Name == "dev" {
			devInfo = ci
		}
	}
	require.Empty(t, stagingInfo.APIServerVersion)
	require.NotEmpty(t, devInfo.Error)
}

func TestTargetPreflight_PrometheusAvailable(t *testing.T) {
	c, err := promapi.NewClient(promapi.Config{Address: "http://127.0.0.1:9090"})
	require.NoError(t, err)

	deps := tools.Deps{
		Kube:       k8sfake.NewSimpleClientset(),
		Prometheus: prometheusv1.NewAPI(c),
		State:      &tools.ToolState{},
		Target:     tools.Target{Namespace: "sre-prom"},
	}
	tool := preflight.Tool{}
	args, _ := tool.Validate(nil)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "metrics=false")
	require.Contains(t, env.Summary, "prometheus=true")

	var result preflight.Result
	require.NoError(t, json.Unmarshal(env.Data, &result))
	require.False(t, result.MetricsAvailable)
	require.True(t, result.PrometheusAvailable)
}

func TestTargetPreflight_AWSStatus(t *testing.T) {
	tests := []struct {
		name           string
		deps           tools.Deps
		wantOK         bool
		wantStatus     string
		wantReason     string
		wantReasonJSON bool
		wantSummary    []string
		notInSummary   []string
	}{
		{
			name: "aws client configured",
			deps: tools.Deps{
				Kube:   k8sfake.NewSimpleClientset(),
				AWS:    nonNilAWSClients(),
				Target: tools.Target{Cluster: "prod", Region: "us-east-1"},
			},
			wantOK:         true,
			wantStatus:     preflight.AWSStatusConfigured,
			wantReason:     "",
			wantReasonJSON: false,
			wantSummary:    []string{"source=eks", "aws=" + preflight.AWSStatusConfigured},
			notInSummary:   []string{"--region", "not_configured"},
		},
		{
			name: "kubeconfig mode without region",
			deps: tools.Deps{
				Kube:   k8sfake.NewSimpleClientset(),
				Target: tools.Target{Cluster: "local", Namespace: "default"},
			},
			wantOK:         false,
			wantStatus:     preflight.AWSStatusNotConfigured,
			wantReason:     preflight.AWSNoRegionHint,
			wantReasonJSON: true,
			wantSummary:    []string{"source=kubeconfig", "aws=" + preflight.AWSStatusNotConfigured, "--region", "--profile"},
		},
		{
			name: "kubeconfig mode with whitespace-only region",
			deps: tools.Deps{
				Kube:   k8sfake.NewSimpleClientset(),
				Target: tools.Target{Cluster: "local", Region: "   "},
			},
			wantOK:         false,
			wantStatus:     preflight.AWSStatusNotConfigured,
			wantReason:     preflight.AWSNoRegionHint,
			wantReasonJSON: true,
			wantSummary:    []string{"aws=" + preflight.AWSStatusNotConfigured, preflight.AWSNoRegionHint},
		},
		{
			name: "kubeconfig mode with region but no aws client",
			deps: tools.Deps{
				Kube:   k8sfake.NewSimpleClientset(),
				Target: tools.Target{Cluster: "local", Region: "us-east-1"},
			},
			wantOK:         false,
			wantStatus:     preflight.AWSStatusNotConfigured,
			wantReason:     preflight.AWSNoClientHint,
			wantReasonJSON: true,
			wantSummary:    []string{"aws=" + preflight.AWSStatusNotConfigured, "--cluster", "--enable-cloudwatch"},
		},
		{
			name: "multi-cluster without region includes aws hint in summary",
			deps: tools.Deps{
				Kube: k8sfake.NewSimpleClientset(),
				AllClusters: map[string]*clients.KubeClients{
					"prod":    {Kube: k8sfake.NewSimpleClientset()},
					"staging": {Kube: k8sfake.NewSimpleClientset()},
				},
				Target: tools.Target{
					Cluster:  "prod",
					Clusters: []string{"prod", "staging"},
				},
			},
			wantOK:         false,
			wantStatus:     preflight.AWSStatusNotConfigured,
			wantReason:     preflight.AWSNoRegionHint,
			wantReasonJSON: true,
			wantSummary:    []string{"clusters=2", "aws=" + preflight.AWSStatusNotConfigured, "--region"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := preflight.Tool{}
			args, _ := tool.Validate(nil)
			env, err := tool.Execute(context.Background(), args, tt.deps)
			require.NoError(t, err)
			require.Equal(t, tools.OutcomeOK, env.Outcome)

			var result preflight.Result
			require.NoError(t, json.Unmarshal(env.Data, &result))
			require.Equal(t, tt.wantOK, result.AWSOk)
			require.Equal(t, tt.wantStatus, result.AWSStatus)
			require.Equal(t, tt.wantReason, result.AWSReason)

			var raw map[string]any
			require.NoError(t, json.Unmarshal(env.Data, &raw))
			require.Equal(t, tt.wantOK, raw["aws_ok"])
			require.Equal(t, tt.wantStatus, raw["aws_status"])
			_, hasReason := raw["aws_reason"]
			require.Equal(t, tt.wantReasonJSON, hasReason)

			for _, s := range tt.wantSummary {
				require.Contains(t, env.Summary, s)
			}
			for _, s := range tt.notInSummary {
				require.NotContains(t, env.Summary, s)
			}
		})
	}
}
