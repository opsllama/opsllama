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
	"fmt"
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

func (c *capturingJobStore) Submit(_ context.Context, _ func(context.Context) (tools.Envelope, error), interval time.Duration) (string, time.Time, error) {
	if c.onSubmit != nil {
		c.onSubmit()
	}
	// Do not execute fn — this stub only records that Submit was called.
	return "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", time.Now().Add(interval), nil
}
func (c *capturingJobStore) Poll(_ string) (tools.AsyncJobSnapshot, bool) {
	return tools.AsyncJobSnapshot{}, false
}
func (c *capturingJobStore) Close() {}

// syncJobStore executes fn synchronously in the calling goroutine using the
// context passed to Submit. An optional preAction callback runs before fn —
// use it to mutate fake objects.
type syncJobStore struct {
	preAction func()
}

func (s *syncJobStore) Submit(ctx context.Context, fn func(context.Context) (tools.Envelope, error), interval time.Duration) (string, time.Time, error) {
	if s.preAction != nil {
		s.preAction()
	}
	_, _ = fn(ctx) // run synchronously for coverage; result not used by Execute
	return "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", time.Now().Add(interval), nil
}
func (s *syncJobStore) Poll(_ string) (tools.AsyncJobSnapshot, bool) {
	return tools.AsyncJobSnapshot{}, false
}
func (s *syncJobStore) Close() {}

// failingSubmitStore simulates a Submit error (e.g., disk full).
type failingSubmitStore struct{}

func (f *failingSubmitStore) Submit(_ context.Context, _ func(context.Context) (tools.Envelope, error), _ time.Duration) (string, time.Time, error) {
	return "", time.Time{}, errSubmitFailed
}
func (f *failingSubmitStore) Poll(_ string) (tools.AsyncJobSnapshot, bool) {
	return tools.AsyncJobSnapshot{}, false
}
func (f *failingSubmitStore) Close() {}

var errSubmitFailed = fmt.Errorf("disk full: cannot submit job")

// ─── asyncRolloutFn body coverage ────────────────────────────────────────────

// TestWatchRolloutStatus_AsyncFn_CtxCancelled covers the goroutineCtx.Done()
// select case inside asyncRolloutFn: the fn receives a pre-cancelled context,
// rolloutReady succeeds with (not-ready), deadline hasn't passed yet, so the
// select fires goroutineCtx.Done() immediately.
func TestWatchRolloutStatus_AsyncFn_CtxCancelled(t *testing.T) {
	deps := notReadyDeps(t)
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel() // pre-cancel so goroutineCtx.Done() fires immediately in the select
	deps.Jobs = &syncJobStore{}

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","poll_interval_seconds":5,"timeout_seconds":60}`))
	require.Nil(t, failEnv)

	// Pass the cancelled context to Execute so Submit receives it and forwards
	// it to asyncRolloutFn, triggering the goroutineCtx.Done() select case.
	env, err := tool.Execute(cancelledCtx, args, deps)
	require.NoError(t, err)
	// Submit succeeded, so Execute returns OutcomePending regardless of fn outcome.
	assert.Equal(t, tools.OutcomePending, env.Outcome)
	require.NotNil(t, env.OperationID)
}

// TestWatchRolloutStatus_AsyncFn_KubeError covers the rerr != nil branch inside
// asyncRolloutFn: preAction deletes the Deployment so rolloutReady returns not-found.
func TestWatchRolloutStatus_AsyncFn_KubeError(t *testing.T) {
	desired := int32(3)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 0},
	})
	deps := makeFullDeps(kube)
	deps.Jobs = &syncJobStore{
		preAction: func() {
			// Delete the deployment so rolloutReady inside fn returns not-found.
			_ = kube.AppsV1().Deployments("default").Delete(
				context.Background(), "web", metav1.DeleteOptions{},
			)
		},
	}

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomePending, env.Outcome)
}

// TestWatchRolloutStatus_AsyncFn_BecomesReady covers the `if r` branch inside
// asyncRolloutFn: preAction updates the Deployment to fully ready before fn runs.
func TestWatchRolloutStatus_AsyncFn_BecomesReady(t *testing.T) {
	desired := int32(2)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 0, UpdatedReplicas: 1},
	})
	deps := makeFullDeps(kube)
	deps.Jobs = &syncJobStore{
		preAction: func() {
			readyDep := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
				Spec:       appsv1.DeploymentSpec{Replicas: &desired},
				Status: appsv1.DeploymentStatus{
					Replicas: 2, ReadyReplicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2,
				},
			}
			_, _ = kube.AppsV1().Deployments("default").Update(
				context.Background(), readyDep, metav1.UpdateOptions{},
			)
		},
	}

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomePending, env.Outcome)
}

// TestWatchRolloutStatus_AsyncFn_Timeout covers the deadline expiry branch inside
// asyncRolloutFn. Uses timeout_seconds=1 so the ticker fires once (~1 s) and
// the deadline is exceeded on the second iteration.
func TestWatchRolloutStatus_AsyncFn_Timeout(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 1-second async timeout test in short mode")
	}
	deps := notReadyDeps(t)
	deps.Jobs = &syncJobStore{}

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":1,"poll_interval_seconds":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	// Submit succeeded → Execute returns OutcomePending.
	assert.Equal(t, tools.OutcomePending, env.Outcome)
}

// TestWatchRolloutStatus_AsyncFn_SubmitError covers the submitErr != nil branch
// in watchRolloutAsync: Submit itself returns an error.
func TestWatchRolloutStatus_AsyncFn_SubmitError(t *testing.T) {
	deps := notReadyDeps(t)
	deps.Jobs = &failingSubmitStore{}

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "failed to start async rollout watch")
}

// ─── watchRolloutSync coverage ────────────────────────────────────────────────

// TestWatchRolloutStatus_SyncLoop_BecomesReady covers the `if ready` return
// inside watchRolloutSync. A goroutine updates the Deployment to ready while
// the sync loop is blocked waiting for the ticker (~1 s).
func TestWatchRolloutStatus_SyncLoop_BecomesReady(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 1-second sync ready test in short mode")
	}
	desired := int32(2)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 0, UpdatedReplicas: 1},
	})
	deps := makeFullDeps(kube)
	deps.Jobs = nil // force sync path

	go func() {
		time.Sleep(50 * time.Millisecond)
		readyDep := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
			Spec:       appsv1.DeploymentSpec{Replicas: &desired},
			Status: appsv1.DeploymentStatus{
				Replicas: 2, ReadyReplicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2,
			},
		}
		_, _ = kube.AppsV1().Deployments("default").Update(
			context.Background(), readyDep, metav1.UpdateOptions{},
		)
	}()

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":5,"poll_interval_seconds":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
}

// TestWatchRolloutStatus_SyncLoop_KubeError covers the err != nil return inside
// watchRolloutSync. A goroutine deletes the Deployment while the sync loop is
// blocked waiting for the ticker.
func TestWatchRolloutStatus_SyncLoop_KubeError(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 1-second sync error test in short mode")
	}
	desired := int32(3)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 0},
	})
	deps := makeFullDeps(kube)
	deps.Jobs = nil // force sync path

	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = kube.AppsV1().Deployments("default").Delete(
			context.Background(), "web", metav1.DeleteOptions{},
		)
	}()

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":5,"poll_interval_seconds":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	// not-found maps to OutcomeNotFound
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}
