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

package helm_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/tools"
	helmtools "github.com/devops-thiago/opsllama/internal/tools/helm"
)

// makeHelmUnknownClusterDeps builds Deps with AllClusters containing "prod" but not "staging",
// so ForCluster("staging") triggers the unknown-cluster error path in Execute.
func makeHelmUnknownClusterDeps() tools.Deps {
	return tools.Deps{
		AllClusters: map[string]*clients.KubeClients{
			"prod": {},
		},
		Target: tools.Target{Cluster: "prod", Clusters: []string{"prod"}},
		Limits: tools.Limits{MaxToolBytes: 1024 * 1024, MaxItems: 100},
	}
}

func TestHelmRollback_UnknownCluster_Execute(t *testing.T) {
	deps := makeHelmUnknownClusterDeps()
	env, err := helmtools.RollbackTool{}.Execute(context.Background(),
		helmtools.RollbackArgs{Namespace: "default", Release: "myapp", Cluster: "staging"}, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "staging")
}
