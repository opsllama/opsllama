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

package tools_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentpkg "github.com/devops-thiago/opsllama/internal/agent"
	ekstools "github.com/devops-thiago/opsllama/internal/tools/eks"
	gitopstools "github.com/devops-thiago/opsllama/internal/tools/gitops"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
	"github.com/devops-thiago/opsllama/internal/tools/preflight"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// buildStandardRegistry mirrors the registration in internal/cli/root.go
// without capability-gated tools.
func buildStandardRegistry(enableRollout bool, enableArgoCD bool, enableFlux bool) *tools.Registry {
	reg := tools.NewRegistry()
	reg.Register(preflight.Tool{})
	reg.Register(k8stools.ListUnhealthyPodsTool{})
	reg.Register(k8stools.ListRestartedPodsTool{})
	reg.Register(k8stools.GetWorkloadStatusTool{})
	reg.Register(k8stools.GetPodTool{})
	reg.Register(k8stools.GetPodEventsTool{})
	reg.Register(k8stools.GetPodRestartEvidenceTool{})
	reg.Register(k8stools.GetPodLogsTool{})
	reg.Register(k8stools.TopNodesTool{})
	reg.Register(k8stools.TopPodsTool{})
	reg.Register(k8stools.ListWarningEventsTool{})
	reg.Register(ekstools.ListClustersTool{})
	reg.Register(ekstools.DescribeClusterTool{})
	if enableRollout {
		reg.Register(k8stools.RolloutRestartTool{})
		reg.Register(k8stools.WatchRolloutStatusTool{})
	}
	if enableArgoCD {
		reg.Register(gitopstools.ArgoListAppsTool{})
		reg.Register(gitopstools.ArgoGetAppTool{})
	}
	if enableFlux {
		reg.Register(gitopstools.FluxListKustomizationsTool{})
		reg.Register(gitopstools.FluxListHelmReleasesTool{})
	}
	reg.Register(agentpkg.FinalReportTool{})
	return reg
}

// TestRegistry_StandardToolsPresent verifies the baseline set of always-registered tools.
func TestRegistry_StandardToolsPresent(t *testing.T) {
	reg := buildStandardRegistry(false, false, false)

	alwaysPresent := []string{
		"target_preflight",
		"k8s_list_unhealthy_pods",
		"k8s_list_restarted_pods",
		"k8s_get_workload_status",
		"k8s_get_pod",
		"k8s_get_pod_events",
		"k8s_get_pod_restart_evidence",
		"k8s_get_pod_logs",
		"k8s_top_nodes",
		"k8s_top_pods",
		"k8s_list_warning_events",
		"eks_list_clusters",
		"eks_describe_cluster",
		"final_report",
	}
	for _, name := range alwaysPresent {
		_, ok := reg.Lookup(name)
		assert.True(t, ok, "tool %q should be registered", name)
	}
}

// TestRegistry_RolloutToolsGated verifies rollout tools are absent without the gate.
func TestRegistry_RolloutToolsGated(t *testing.T) {
	reg := buildStandardRegistry(false, false, false)

	_, restartOK := reg.Lookup("k8s_rollout_restart")
	_, watchOK := reg.Lookup("k8s_watch_rollout_status")
	assert.False(t, restartOK, "k8s_rollout_restart must be absent without --enable-rollout-restart")
	assert.False(t, watchOK, "k8s_watch_rollout_status must be absent without --enable-rollout-restart")
}

// TestRegistry_RolloutToolsEnabledByGate verifies rollout tools appear when gate is set.
func TestRegistry_RolloutToolsEnabledByGate(t *testing.T) {
	reg := buildStandardRegistry(true, false, false)

	_, restartOK := reg.Lookup("k8s_rollout_restart")
	_, watchOK := reg.Lookup("k8s_watch_rollout_status")
	assert.True(t, restartOK, "k8s_rollout_restart should be registered with --enable-rollout-restart")
	assert.True(t, watchOK, "k8s_watch_rollout_status should be registered with --enable-rollout-restart")
}

// TestRegistry_ArgoCDToolsGated verifies Argo CD tools are absent without the gate.
func TestRegistry_ArgoCDToolsGated(t *testing.T) {
	reg := buildStandardRegistry(false, false, false)
	_, ok := reg.Lookup("argo_list_apps")
	assert.False(t, ok, "argo_list_apps must be absent without --enable-argocd")
	_, ok = reg.Lookup("argo_get_app")
	assert.False(t, ok, "argo_get_app must be absent without --enable-argocd")
}

// TestRegistry_ArgoCDToolsEnabledByGate verifies Argo CD tools appear when gate is set.
func TestRegistry_ArgoCDToolsEnabledByGate(t *testing.T) {
	reg := buildStandardRegistry(false, true, false)
	_, ok := reg.Lookup("argo_list_apps")
	assert.True(t, ok, "argo_list_apps should be registered with --enable-argocd")
	_, ok = reg.Lookup("argo_get_app")
	assert.True(t, ok, "argo_get_app should be registered with --enable-argocd")
}

// TestRegistry_FluxToolsGated verifies Flux tools are absent without the gate.
func TestRegistry_FluxToolsGated(t *testing.T) {
	reg := buildStandardRegistry(false, false, false)
	_, ok := reg.Lookup("flux_list_kustomizations")
	assert.False(t, ok, "flux_list_kustomizations must be absent without --enable-flux")
	_, ok = reg.Lookup("flux_list_helmreleases")
	assert.False(t, ok, "flux_list_helmreleases must be absent without --enable-flux")
}

// TestRegistry_FluxToolsEnabledByGate verifies Flux tools appear when gate is set.
func TestRegistry_FluxToolsEnabledByGate(t *testing.T) {
	reg := buildStandardRegistry(false, false, true)
	_, ok := reg.Lookup("flux_list_kustomizations")
	assert.True(t, ok, "flux_list_kustomizations should be registered with --enable-flux")
	_, ok = reg.Lookup("flux_list_helmreleases")
	assert.True(t, ok, "flux_list_helmreleases should be registered with --enable-flux")
}

// TestRegistry_EKSToolsRegistered verifies EKS tools are always registered.
func TestRegistry_EKSToolsRegistered(t *testing.T) {
	reg := buildStandardRegistry(false, false, false)

	listTool, ok := reg.Lookup("eks_list_clusters")
	require.True(t, ok, "eks_list_clusters should be registered")
	assert.Equal(t, "eks_list_clusters", listTool.Name())

	describeTool, ok := reg.Lookup("eks_describe_cluster")
	require.True(t, ok, "eks_describe_cluster should be registered")
	assert.Equal(t, "eks_describe_cluster", describeTool.Name())
}

// TestRegistry_PreflightToolRegistered verifies target_preflight is always registered.
func TestRegistry_PreflightToolRegistered(t *testing.T) {
	reg := buildStandardRegistry(false, false, false)
	_, ok := reg.Lookup("target_preflight")
	assert.True(t, ok, "target_preflight should always be registered")
}
