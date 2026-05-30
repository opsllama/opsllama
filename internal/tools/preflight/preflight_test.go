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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	version "k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/discovery"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/preflight"
)

// nonNilAWSClients returns a non-nil *clients.AWSClients zero value,
// enough to exercise the "source=eks" branch without a real AWS call.
func nonNilAWSClients() *clients.AWSClients {
	return &clients.AWSClients{}
}

func TestTargetPreflight_NameAndSchema(t *testing.T) {
	tool := preflight.Tool{}
	assert.Equal(t, "target_preflight", tool.Name())
	assert.NotEmpty(t, tool.Description())
	schema := tool.Schema()
	assert.NotEmpty(t, schema)
}

func TestTargetPreflight_Validate(t *testing.T) {
	tool := preflight.Tool{}
	args, failEnv := tool.Validate(nil)
	assert.Nil(t, failEnv)
	assert.NotNil(t, args)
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
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "prod")
	assert.Contains(t, env.Summary, "us-east-1")
	assert.Contains(t, env.Summary, "kubeconfig")

	// Metrics availability must be propagated to state.
	require.NotNil(t, state.MetricsAvailable)
	// fake returns no error → MetricsAvailable=true
	assert.True(t, *state.MetricsAvailable)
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
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "metrics=false")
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
	assert.Contains(t, env.Summary, "all namespaces")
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
	assert.Contains(t, env.Summary, "kubeconfig")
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
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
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
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	// Summary must mention multi-cluster count.
	assert.Contains(t, env.Summary, "clusters=2")

	// Data must include the Clusters slice with both entries.
	var result preflight.Result
	require.NoError(t, json.Unmarshal(env.Data, &result))
	require.Len(t, result.Clusters, 2)

	names := make(map[string]bool)
	for _, ci := range result.Clusters {
		names[ci.Name] = true
	}
	assert.True(t, names["prod"])
	assert.True(t, names["staging"])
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
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "eks")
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
	assert.Equal(t, tools.OutcomeOK, env.Outcome)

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
	assert.NotEmpty(t, stagingInfo.Error)
}

type errorDiscovery struct {
	discovery.DiscoveryInterface
}

func (errorDiscovery) ServerVersion() (*version.Info, error) {
	return nil, errors.New("discovery error")
}

type errDiscoveryKube struct {
	*k8sfake.Clientset
}

func (e errDiscoveryKube) Discovery() discovery.DiscoveryInterface {
	return errorDiscovery{DiscoveryInterface: e.Clientset.Discovery()}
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
	assert.Equal(t, tools.OutcomeOK, env.Outcome)

	var result preflight.Result
	require.NoError(t, json.Unmarshal(env.Data, &result))
	assert.Empty(t, result.APIServerVersion)
}

func TestTargetPreflight_Execute_MetricsContextCancelled(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	metrics := metricsfake.NewSimpleClientset()
	metrics.Fake.PrependReactor("list", "nodes", func(action k8stesting.Action) (handled bool, ret runtime.Object, err error) {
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
	assert.ErrorIs(t, err, context.Canceled)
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
	assert.Equal(t, tools.OutcomeOK, env.Outcome)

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
	assert.Empty(t, stagingInfo.APIServerVersion)
	assert.NotEmpty(t, devInfo.Error)
}
