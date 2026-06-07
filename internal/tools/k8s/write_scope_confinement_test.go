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
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

func TestWriteScopeConfinement_RolloutRestart(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	patchCalled := false
	kube.PrependReactor("patch", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		patchCalled = true
		return false, nil, nil
	})

	auditSink := &testfakes.CaptureAudit{}
	deps := makeTestDeps(kube, auditSink, "run-scope")
	deps.Target = tools.Target{
		Cluster:         "test-cluster",
		Namespace:       "payments",
		WriteNamespaces: []string{"payments"},
	}

	tool := k8stools.RolloutRestartTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"kube-system","kind":"Deployment","name":"api"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
	assert.Contains(t, env.Summary, `refusing to mutate namespace "kube-system"`)
	assert.False(t, patchCalled, "patch must not be issued for out-of-scope namespace")

	require.Len(t, auditSink.Events, 1)
	assert.Equal(t, "blocked", auditSink.Events[0].Outcome)
}

func TestWriteScopeConfinement_RolloutRestart_EmptyScope(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	patchCalled := false
	kube.PrependReactor("patch", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		patchCalled = true
		return false, nil, nil
	})

	deps := makeTestDeps(kube, nil, "")
	deps.Target = tools.Target{Cluster: "test-cluster"}

	tool := k8stools.RolloutRestartTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
	assert.Contains(t, env.Summary, "no write scope configured")
	assert.False(t, patchCalled)
}

func TestWriteScopeConfinement_RolloutUndo(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	patchCalled := false
	kube.PrependReactor("patch", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		patchCalled = true
		return false, nil, nil
	})

	auditSink := &testfakes.CaptureAudit{}
	deps := makeTestDeps(kube, auditSink, "run-scope")
	deps.Target = tools.Target{
		Cluster:         "test-cluster",
		Namespace:       "payments",
		WriteNamespaces: []string{"payments"},
	}

	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"kube-system","kind":"Deployment","name":"web"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
	assert.False(t, patchCalled)
	require.Len(t, auditSink.Events, 1)
	assert.Equal(t, "blocked", auditSink.Events[0].Outcome)
}
