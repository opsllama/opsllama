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

package gitops_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	toolspkg "github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/gitops"
)

// makeUnknownClusterDeps builds a Deps with AllClusters={"prod"} but not "staging",
// so ForCluster("staging") triggers the unknown-cluster error path.
func makeUnknownClusterDeps() toolspkg.Deps {
	return toolspkg.Deps{
		AllClusters: map[string]*clients.KubeClients{
			"prod": {},
		},
		Target: toolspkg.Target{Cluster: "prod", Clusters: []string{"prod"}},
		Limits: toolspkg.Limits{MaxToolBytes: 1024 * 1024, MaxItems: 100},
	}
}

func TestArgoListApps_UnknownCluster_Execute(t *testing.T) {
	deps := makeUnknownClusterDeps()
	env, err := gitops.ArgoListAppsTool{}.Execute(context.Background(),
		gitops.ArgoListAppsArgs{Cluster: "staging"}, deps)
	require.NoError(t, err)
	assert.Equal(t, toolspkg.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "staging")
}

func TestArgoGetApp_UnknownCluster_Execute(t *testing.T) {
	deps := makeUnknownClusterDeps()
	env, err := gitops.ArgoGetAppTool{}.Execute(context.Background(),
		gitops.ArgoGetAppArgs{Namespace: "argocd", Name: "myapp", Cluster: "staging"}, deps)
	require.NoError(t, err)
	assert.Equal(t, toolspkg.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "staging")
}

func TestFluxListKustomizations_UnknownCluster_Execute(t *testing.T) {
	deps := makeUnknownClusterDeps()
	env, err := gitops.FluxListKustomizationsTool{}.Execute(context.Background(),
		gitops.FluxListKustomizationsArgs{Cluster: "staging"}, deps)
	require.NoError(t, err)
	assert.Equal(t, toolspkg.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "staging")
}

func TestFluxListHelmReleases_UnknownCluster_Execute(t *testing.T) {
	deps := makeUnknownClusterDeps()
	env, err := gitops.FluxListHelmReleasesTool{}.Execute(context.Background(),
		gitops.FluxListHelmReleasesArgs{Cluster: "staging"}, deps)
	require.NoError(t, err)
	assert.Equal(t, toolspkg.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "staging")
}
