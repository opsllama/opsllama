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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

// notReadyDeps returns deps with a fake Deployment that has 0 ready replicas.
func notReadyDeps(t *testing.T) tools.Deps {
	t.Helper()
	desired := int32(3)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 0, UpdatedReplicas: 1, AvailableReplicas: 0},
	})
	return makeFullDeps(kube)
}

func TestWatchRolloutStatus_AsyncPath_ReturnsOperationID(t *testing.T) {
	deps := notReadyDeps(t)
	deps.Jobs = &fakeJobStore{ok: false} // just needs to be non-nil for Submit

	// Replace fakeJobStore with one that actually records the submitted fn.
	submitted := make(chan struct{}, 1)
	deps.Jobs = &capturingJobStore{onSubmit: func() { submitted <- struct{}{} }}

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","poll_interval_seconds":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)

	assert.Equal(t, tools.OutcomePending, env.Outcome)
	require.NotNil(t, env.OperationID, "should return an operation_id")
	require.NotNil(t, env.NextPollAfter, "should return next_poll_after")

	// next_poll_after must be a valid RFC3339 timestamp in the future.
	next, parseErr := time.Parse(time.RFC3339, *env.NextPollAfter)
	require.NoError(t, parseErr)
	assert.True(t, next.After(time.Now().Add(-time.Second)), "next_poll_after should be in the near future")

	select {
	case <-submitted:
	default:
		t.Error("Submit was not called")
	}
}

func TestWatchRolloutStatus_AsyncPath_ReadyImmediately_Sync(t *testing.T) {
	// Even with a non-nil Jobs store, if ready on first check, return OutcomeOK synchronously.
	desired := int32(2)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2},
	})
	deps := makeFullDeps(kube)
	deps.Jobs = &fakeJobStore{ok: false}

	tool := k8stools.WatchRolloutStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome, "should return OutcomeOK synchronously when already ready")
	assert.Nil(t, env.OperationID, "should not return an operation_id when ready immediately")
}

func TestWatchRolloutStatus_SyncFallback_WhenJobsNil(t *testing.T) {
	// deps.Jobs is nil → falls through to blocking loop; since timeout is 1s
	// and the rollout never becomes ready, expect OutcomeError after timeout.
	deps := notReadyDeps(t)
	deps.Jobs = nil // force sync path

	tool := k8stools.WatchRolloutStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":1,"poll_interval_seconds":1}`))

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome, "sync fallback: timeout should produce OutcomeError")
	assert.Nil(t, env.OperationID)
}

// capturingJobStore records that Submit was called and returns a fixed id.
type capturingJobStore struct {
	onSubmit func()
}

func (c *capturingJobStore) Submit(_ context.Context, fn func(context.Context) (tools.Envelope, error), interval time.Duration) (string, time.Time, error) {
	if c.onSubmit != nil {
		c.onSubmit()
	}
	// Run fn in background so it doesn't block the test.
	go func() { _, _ = fn(context.Background()) }() //nolint:errcheck,gosec // G118: test helper; context.Background() is intentional
	return "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", time.Now().Add(interval), nil
}
func (c *capturingJobStore) Poll(_ string) (tools.AsyncJobSnapshot, bool) {
	return tools.AsyncJobSnapshot{}, false
}
func (c *capturingJobStore) Close() {}
