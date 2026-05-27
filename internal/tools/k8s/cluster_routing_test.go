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

package k8s_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

// makeMultiClusterDeps builds a Deps where AllClusters has "prod" but not "staging",
// so ForCluster("staging") returns an error envelope.
func makeMultiClusterDeps() tools.Deps {
	kube := k8sfake.NewSimpleClientset()
	return tools.Deps{
		Kube: kube,
		AllClusters: map[string]*clients.KubeClients{
			"prod": {Kube: kube},
		},
		Target: tools.Target{Cluster: "prod", Clusters: []string{"prod"}},
		Limits: tools.Limits{MaxToolBytes: 1024 * 1024, MaxLogBytes: 256 * 1024, MaxItems: 100},
		Clock:  tools.RealClocker{},
		State:  &tools.ToolState{},
	}
}

type k8sToolValidator interface {
	Validate(raw json.RawMessage) (any, *tools.Envelope)
}

// TestClusterRouting_InvalidName_Validate verifies that every k8s tool's Validate method
// rejects an invalid cluster name with OutcomeInvalidArgs.
func TestClusterRouting_InvalidName_Validate(t *testing.T) {
	cases := []struct {
		name string
		tool k8sToolValidator
		raw  json.RawMessage
	}{
		{
			name: "ListUnhealthyPods",
			tool: k8stools.ListUnhealthyPodsTool{},
			raw:  json.RawMessage(`{"cluster":"-bad"}`),
		},
		{
			name: "ListRestartedPods",
			tool: k8stools.ListRestartedPodsTool{},
			raw:  json.RawMessage(`{"cluster":"-bad"}`),
		},
		{
			name: "GetPod",
			tool: k8stools.GetPodTool{},
			raw:  json.RawMessage(`{"namespace":"default","name":"pod1","cluster":"-bad"}`),
		},
		{
			name: "GetPodLogs",
			tool: k8stools.GetPodLogsTool{},
			raw:  json.RawMessage(`{"namespace":"default","pod":"pod1","cluster":"-bad"}`),
		},
		{
			name: "GetPodEvents",
			tool: k8stools.GetPodEventsTool{},
			raw:  json.RawMessage(`{"namespace":"default","pod":"pod1","cluster":"-bad"}`),
		},
		{
			name: "ListWarningEvents",
			tool: k8stools.ListWarningEventsTool{},
			raw:  json.RawMessage(`{"cluster":"-bad"}`),
		},
		{
			name: "GetPodRestartEvidence",
			tool: k8stools.GetPodRestartEvidenceTool{},
			raw:  json.RawMessage(`{"namespace":"default","pod":"pod1","cluster":"-bad"}`),
		},
		{
			name: "ListNodes",
			tool: k8stools.ListNodesTool{},
			raw:  json.RawMessage(`{"cluster":"-bad"}`),
		},
		{
			name: "DescribeNode",
			tool: k8stools.DescribeNodeTool{},
			raw:  json.RawMessage(`{"name":"node1","cluster":"-bad"}`),
		},
		{
			name: "GetNodeEvents",
			tool: k8stools.GetNodeEventsTool{},
			raw:  json.RawMessage(`{"name":"node1","cluster":"-bad"}`),
		},
		{
			name: "TopNodes",
			tool: k8stools.TopNodesTool{},
			raw:  json.RawMessage(`{"cluster":"-bad"}`),
		},
		{
			name: "TopPods",
			tool: k8stools.TopPodsTool{},
			raw:  json.RawMessage(`{"cluster":"-bad"}`),
		},
		{
			name: "ClusterOverview",
			tool: k8stools.ClusterOverviewTool{},
			raw:  json.RawMessage(`{"cluster":"-bad"}`),
		},
		{
			name: "GetWorkloadStatus",
			tool: k8stools.GetWorkloadStatusTool{},
			raw:  json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api","cluster":"-bad"}`),
		},
		{
			name: "ListFailingWorkloads",
			tool: k8stools.ListFailingWorkloadsTool{},
			raw:  json.RawMessage(`{"cluster":"-bad"}`),
		},
		{
			name: "GetResourceQuotas",
			tool: k8stools.GetResourceQuotasTool{},
			raw:  json.RawMessage(`{"cluster":"-bad"}`),
		},
		{
			name: "ListPendingPVCs",
			tool: k8stools.ListPendingPVCsTool{},
			raw:  json.RawMessage(`{"cluster":"-bad"}`),
		},
		{
			name: "CheckEndpoints",
			tool: k8stools.CheckEndpointsTool{},
			raw:  json.RawMessage(`{"cluster":"-bad"}`),
		},
		{
			name: "RolloutRestart",
			tool: k8stools.RolloutRestartTool{},
			raw:  json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api","cluster":"-bad"}`),
		},
		{
			name: "WatchRolloutStatus",
			tool: k8stools.WatchRolloutStatusTool{},
			raw:  json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api","cluster":"-bad"}`),
		},
		{
			name: "RolloutUndo",
			tool: k8stools.RolloutUndoTool{},
			raw:  json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api","cluster":"-bad"}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, env := tc.tool.Validate(tc.raw)
			require.NotNil(t, env, "expected Validate to reject invalid cluster name")
			assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
			assert.Contains(t, env.Summary, "cluster")
		})
	}
}

// TestClusterRouting_UnknownCluster_Execute verifies that every k8s tool's Execute method
// returns OutcomeInvalidArgs when ForCluster cannot find the requested cluster.
func TestClusterRouting_UnknownCluster_Execute(t *testing.T) {
	ctx := context.Background()
	deps := makeMultiClusterDeps()

	cases := []struct {
		name string
		fn   func() (tools.Envelope, error)
	}{
		{
			name: "ListUnhealthyPods",
			fn: func() (tools.Envelope, error) {
				return k8stools.ListUnhealthyPodsTool{}.Execute(ctx,
					k8stools.ListUnhealthyPodsArgs{Cluster: "staging"}, deps)
			},
		},
		{
			name: "ListRestartedPods",
			fn: func() (tools.Envelope, error) {
				return k8stools.ListRestartedPodsTool{}.Execute(ctx,
					k8stools.ListRestartedPodsArgs{Cluster: "staging"}, deps)
			},
		},
		{
			name: "GetPod",
			fn: func() (tools.Envelope, error) {
				return k8stools.GetPodTool{}.Execute(ctx,
					k8stools.GetPodArgs{Namespace: "default", Name: "pod1", Cluster: "staging"}, deps)
			},
		},
		{
			name: "GetPodLogs",
			fn: func() (tools.Envelope, error) {
				return k8stools.GetPodLogsTool{}.Execute(ctx,
					k8stools.GetPodLogsArgs{Namespace: "default", Pod: "pod1", Cluster: "staging"}, deps)
			},
		},
		{
			name: "GetPodEvents",
			fn: func() (tools.Envelope, error) {
				return k8stools.GetPodEventsTool{}.Execute(ctx,
					k8stools.GetPodEventsArgs{Namespace: "default", Pod: "pod1", Cluster: "staging"}, deps)
			},
		},
		{
			name: "ListWarningEvents",
			fn: func() (tools.Envelope, error) {
				return k8stools.ListWarningEventsTool{}.Execute(ctx,
					k8stools.ListWarningEventsArgs{Cluster: "staging"}, deps)
			},
		},
		{
			name: "GetPodRestartEvidence",
			fn: func() (tools.Envelope, error) {
				return k8stools.GetPodRestartEvidenceTool{}.Execute(ctx,
					k8stools.GetPodRestartEvidenceArgs{Namespace: "default", Pod: "pod1", Cluster: "staging"}, deps)
			},
		},
		{
			name: "ListNodes",
			fn: func() (tools.Envelope, error) {
				return k8stools.ListNodesTool{}.Execute(ctx,
					k8stools.ListNodesArgs{Cluster: "staging"}, deps)
			},
		},
		{
			name: "DescribeNode",
			fn: func() (tools.Envelope, error) {
				return k8stools.DescribeNodeTool{}.Execute(ctx,
					k8stools.DescribeNodeArgs{Name: "node1", Cluster: "staging"}, deps)
			},
		},
		{
			name: "GetNodeEvents",
			fn: func() (tools.Envelope, error) {
				return k8stools.GetNodeEventsTool{}.Execute(ctx,
					k8stools.GetNodeEventsArgs{Name: "node1", Cluster: "staging"}, deps)
			},
		},
		{
			name: "TopNodes",
			fn: func() (tools.Envelope, error) {
				return k8stools.TopNodesTool{}.Execute(ctx,
					k8stools.TopNodesArgs{Cluster: "staging"}, deps)
			},
		},
		{
			name: "TopPods",
			fn: func() (tools.Envelope, error) {
				return k8stools.TopPodsTool{}.Execute(ctx,
					k8stools.TopPodsArgs{Cluster: "staging"}, deps)
			},
		},
		{
			name: "ClusterOverview",
			fn: func() (tools.Envelope, error) {
				return k8stools.ClusterOverviewTool{}.Execute(ctx,
					k8stools.ClusterOverviewArgs{Cluster: "staging"}, deps)
			},
		},
		{
			name: "GetWorkloadStatus",
			fn: func() (tools.Envelope, error) {
				return k8stools.GetWorkloadStatusTool{}.Execute(ctx,
					k8stools.GetWorkloadStatusArgs{Namespace: "default", Kind: "Deployment", Name: "api", Cluster: "staging"}, deps)
			},
		},
		{
			name: "ListFailingWorkloads",
			fn: func() (tools.Envelope, error) {
				return k8stools.ListFailingWorkloadsTool{}.Execute(ctx,
					k8stools.ListFailingWorkloadsArgs{Cluster: "staging"}, deps)
			},
		},
		{
			name: "GetResourceQuotas",
			fn: func() (tools.Envelope, error) {
				return k8stools.GetResourceQuotasTool{}.Execute(ctx,
					k8stools.GetResourceQuotasArgs{Cluster: "staging"}, deps)
			},
		},
		{
			name: "ListPendingPVCs",
			fn: func() (tools.Envelope, error) {
				return k8stools.ListPendingPVCsTool{}.Execute(ctx,
					k8stools.ListPendingPVCsArgs{Cluster: "staging"}, deps)
			},
		},
		{
			name: "CheckEndpoints",
			fn: func() (tools.Envelope, error) {
				return k8stools.CheckEndpointsTool{}.Execute(ctx,
					k8stools.CheckEndpointsArgs{Cluster: "staging"}, deps)
			},
		},
		{
			name: "RolloutRestart",
			fn: func() (tools.Envelope, error) {
				return k8stools.RolloutRestartTool{}.Execute(ctx,
					k8stools.RolloutRestartArgs{Namespace: "default", Kind: "Deployment", Name: "api", Cluster: "staging"}, deps)
			},
		},
		{
			name: "WatchRolloutStatus",
			fn: func() (tools.Envelope, error) {
				return k8stools.WatchRolloutStatusTool{}.Execute(ctx,
					k8stools.WatchRolloutStatusArgs{Namespace: "default", Kind: "Deployment", Name: "api", Cluster: "staging"}, deps)
			},
		},
		{
			name: "RolloutUndo",
			fn: func() (tools.Envelope, error) {
				return k8stools.RolloutUndoTool{}.Execute(ctx,
					k8stools.RolloutUndoArgs{Namespace: "default", Kind: "Deployment", Name: "api", Cluster: "staging"}, deps)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := tc.fn()
			require.NoError(t, err)
			assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome,
				"expected ForCluster to return OutcomeInvalidArgs for unknown cluster")
			assert.Contains(t, env.Summary, "staging")
		})
	}
}
