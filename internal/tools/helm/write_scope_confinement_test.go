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
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	helmstorage "helm.sh/helm/v3/pkg/storage"

	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
	helmtools "github.com/devops-thiago/opsllama/internal/tools/helm"
)

func TestWriteScopeConfinement_HelmRollback(t *testing.T) {
	storeCalled := false
	helmtools.SetHelmStoreFn(func(_ tools.Deps, _ string) (*helmstorage.Storage, error) {
		storeCalled = true
		return newMemStore(), nil
	})
	t.Cleanup(helmtools.ResetHelmStoreFn)

	auditSink := &testfakes.CaptureAudit{}
	deps := makeHelmDeps(auditSink)
	deps.Target = tools.Target{
		Cluster:         "test-cluster",
		Namespace:       "payments",
		WriteNamespaces: []string{"payments"},
	}

	tool := helmtools.RollbackTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"kube-system","release":"myapp"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
	assert.Contains(t, env.Summary, `refusing to mutate namespace "kube-system"`)
	assert.False(t, storeCalled, "helm store must not be opened for out-of-scope namespace")
	require.Len(t, auditSink.Events, 1)
	assert.Equal(t, "blocked", auditSink.Events[0].Outcome)
}
