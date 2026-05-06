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
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
	"github.com/devops-thiago/opsllama/internal/tools/preflight"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// buildStandardRegistry mirrors the registration in internal/cli/root.go
// without capability-gated tools.
func buildStandardRegistry(enableRollout bool) *tools.Registry {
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
	reg.Register(agentpkg.FinalReportTool{})
	return reg
}

// TestRegistry_StandardToolsPresent verifies the baseline set of always-registered tools.
func TestRegistry_StandardToolsPresent(t *testing.T) {
	reg := buildStandardRegistry(false)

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
	reg := buildStandardRegistry(false)

	_, restartOK := reg.Lookup("k8s_rollout_restart")
	_, watchOK := reg.Lookup("k8s_watch_rollout_status")
	assert.False(t, restartOK, "k8s_rollout_restart must be absent without --enable-rollout-restart")
	assert.False(t, watchOK, "k8s_watch_rollout_status must be absent without --enable-rollout-restart")
}

// TestRegistry_RolloutToolsEnabledByGate verifies rollout tools appear when gate is set.
func TestRegistry_RolloutToolsEnabledByGate(t *testing.T) {
	reg := buildStandardRegistry(true)

	_, restartOK := reg.Lookup("k8s_rollout_restart")
	_, watchOK := reg.Lookup("k8s_watch_rollout_status")
	assert.True(t, restartOK, "k8s_rollout_restart should be registered with --enable-rollout-restart")
	assert.True(t, watchOK, "k8s_watch_rollout_status should be registered with --enable-rollout-restart")
}

// TestRegistry_EKSToolsRegistered verifies EKS tools are always registered.
func TestRegistry_EKSToolsRegistered(t *testing.T) {
	reg := buildStandardRegistry(false)

	listTool, ok := reg.Lookup("eks_list_clusters")
	require.True(t, ok, "eks_list_clusters should be registered")
	assert.Equal(t, "eks_list_clusters", listTool.Name())

	describeTool, ok := reg.Lookup("eks_describe_cluster")
	require.True(t, ok, "eks_describe_cluster should be registered")
	assert.Equal(t, "eks_describe_cluster", describeTool.Name())
}

// TestRegistry_PreflightToolRegistered verifies target_preflight is always registered.
func TestRegistry_PreflightToolRegistered(t *testing.T) {
	reg := buildStandardRegistry(false)
	_, ok := reg.Lookup("target_preflight")
	assert.True(t, ok, "target_preflight should always be registered")
}
