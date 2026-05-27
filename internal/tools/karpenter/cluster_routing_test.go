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

package karpenter_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/karpenter"
)

// makeKarpenterUnknownClusterDeps builds Deps with AllClusters containing "prod" but not "staging",
// so ForCluster("staging") triggers the unknown-cluster error path in Execute.
func makeKarpenterUnknownClusterDeps() tools.Deps {
	return tools.Deps{
		AllClusters: map[string]*clients.KubeClients{
			"prod": {},
		},
		Target: tools.Target{Cluster: "prod", Clusters: []string{"prod"}},
		Limits: tools.Limits{MaxToolBytes: 1024 * 1024, MaxItems: 100},
	}
}

func TestListNodePools_UnknownCluster_Execute(t *testing.T) {
	deps := makeKarpenterUnknownClusterDeps()
	env, err := karpenter.ListNodePoolsTool{}.Execute(context.Background(),
		karpenter.ListNodePoolsArgs{Cluster: "staging"}, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "staging")
}

func TestListNodeClaims_UnknownCluster_Execute(t *testing.T) {
	deps := makeKarpenterUnknownClusterDeps()
	env, err := karpenter.ListNodeClaimsTool{}.Execute(context.Background(),
		karpenter.ListNodeClaimsArgs{Cluster: "staging"}, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "staging")
}

func TestGetNodePool_UnknownCluster_Execute(t *testing.T) {
	deps := makeKarpenterUnknownClusterDeps()
	env, err := karpenter.GetNodePoolTool{}.Execute(context.Background(),
		karpenter.GetNodePoolArgs{Name: "default", Cluster: "staging"}, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "staging")
}
