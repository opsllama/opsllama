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
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/opsllama/opsllama/internal/tools"
	k8stools "github.com/opsllama/opsllama/internal/tools/k8s"
)

// fakeTickerClock satisfies tools.Clocker and the optional tickerClock seam in
// rollout.go so rollout polling tests run deterministically without sleeping.
type fakeTickerClock struct {
	mu          sync.Mutex
	base        time.Time
	nowCalls    int
	advanceAt   int // 1-indexed Now() call from which base+advanceBy is returned (0 = never)
	advanceBy   time.Duration
	tickerCalls atomic.Int32
	stopped     atomic.Bool
}

func (c *fakeTickerClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nowCalls++
	if c.advanceAt > 0 && c.nowCalls >= c.advanceAt {
		return c.base.Add(c.advanceBy)
	}
	return c.base
}

func (c *fakeTickerClock) NewTicker(_ time.Duration) (<-chan time.Time, func()) {
	c.tickerCalls.Add(1)
	ch := make(chan time.Time, 1)
	ch <- c.base
	return ch, func() { c.stopped.Store(true) }
}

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

	submitted := make(chan struct{}, 1)
	deps.Jobs = &capturingJobStore{onSubmit: func() { submitted <- struct{}{} }}

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","poll_interval_seconds":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)

	require.Equal(t, tools.OutcomePending, env.Outcome)
	require.NotNil(t, env.OperationID, "should return an operation_id")
	require.NotNil(t, env.NextPollAfter, "should return next_poll_after")

	// next_poll_after must be a valid RFC3339 timestamp in the future.
	next, parseErr := time.Parse(time.RFC3339, *env.NextPollAfter)
	require.NoError(t, parseErr)
	require.True(t, next.After(time.Now().Add(-time.Second)), "next_poll_after should be in the near future")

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
	require.Equal(t, tools.OutcomeOK, env.Outcome, "should return OutcomeOK synchronously when already ready")
	require.Nil(t, env.OperationID, "should not return an operation_id when ready immediately")
}

func TestWatchRolloutStatus_SyncFallback_WhenJobsNil(t *testing.T) {
	// deps.Jobs is nil → falls through to blocking loop; clock stays before the
	// deadline on the first poll, consumes one instant tick, then advances past
	// the deadline so expect OutcomeError without wall-clock waiting.
	deps := notReadyDeps(t)
	deps.Jobs = nil // force sync path
	clock := &fakeTickerClock{
		base:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		advanceAt: 3,
		advanceBy: 2 * time.Second,
	}
	deps.Clock = clock

	tool := k8stools.WatchRolloutStatusTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":1,"poll_interval_seconds":1}`))

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome, "sync fallback: timeout should produce OutcomeError")
	require.Contains(t, env.Summary, "not complete after")
	require.Nil(t, env.OperationID)
	require.Equal(t, int32(1), clock.tickerCalls.Load())
	require.True(t, clock.stopped.Load())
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
	lastEnv   tools.Envelope
	lastErr   error
}

func (s *syncJobStore) Submit(ctx context.Context, fn func(context.Context) (tools.Envelope, error), interval time.Duration) (string, time.Time, error) {
	if s.preAction != nil {
		s.preAction()
	}
	s.lastEnv, s.lastErr = fn(ctx)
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

var errSubmitFailed = errors.New("disk full: cannot submit job")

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
	require.Equal(t, tools.OutcomePending, env.Outcome)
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
	require.Equal(t, tools.OutcomePending, env.Outcome)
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
	require.Equal(t, tools.OutcomePending, env.Outcome)
}

// TestWatchRolloutStatus_AsyncFn_Timeout covers the deadline expiry branch inside
// asyncRolloutFn after receiving a poll tick.
func TestWatchRolloutStatus_AsyncFn_Timeout(t *testing.T) {
	deps := notReadyDeps(t)
	store := &syncJobStore{}
	deps.Jobs = store
	clock := &fakeTickerClock{
		base:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		advanceAt: 3,
		advanceBy: 2 * time.Second,
	}
	deps.Clock = clock

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":1,"poll_interval_seconds":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	// Submit succeeded → Execute returns OutcomePending.
	require.Equal(t, tools.OutcomePending, env.Outcome)
	require.NoError(t, store.lastErr)
	require.Equal(t, tools.OutcomeError, store.lastEnv.Outcome)
	require.Contains(t, store.lastEnv.Summary, "not complete after")
	require.Equal(t, int32(1), clock.tickerCalls.Load())
	require.True(t, clock.stopped.Load())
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
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "failed to start async rollout watch")
}

// ─── watchRolloutSync coverage ────────────────────────────────────────────────

// TestWatchRolloutStatus_SyncLoop_BecomesReady covers the `if ready` return
// inside watchRolloutSync after waiting on a poll tick.
func TestWatchRolloutStatus_SyncLoop_BecomesReady(t *testing.T) {
	desired := int32(2)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 0, UpdatedReplicas: 1},
	})
	var gets atomic.Int32
	kube.PrependReactor("get", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		// GET #1 is Execute's fast-path check; GET #2 is the first loop check;
		// GET #3 follows the instant poll tick and observes the ready Deployment.
		if gets.Add(1) >= 3 {
			return true, &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
				Spec:       appsv1.DeploymentSpec{Replicas: &desired},
				Status: appsv1.DeploymentStatus{
					Replicas: 2, ReadyReplicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2,
				},
			}, nil
		}
		return false, nil, nil
	})

	deps := makeFullDeps(kube)
	deps.Jobs = nil // force sync path
	clock := &fakeTickerClock{base: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	deps.Clock = clock

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":5,"poll_interval_seconds":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Equal(t, int32(3), gets.Load())
	require.Equal(t, int32(1), clock.tickerCalls.Load())
	require.True(t, clock.stopped.Load())
}

// TestWatchRolloutStatus_SyncLoop_KubeError covers the err != nil return inside
// watchRolloutSync after waiting on a poll tick.
func TestWatchRolloutStatus_SyncLoop_KubeError(t *testing.T) {
	desired := int32(3)
	kube := k8sfake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 0},
	})
	var gets atomic.Int32
	kube.PrependReactor("get", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		if gets.Add(1) >= 3 {
			return true, nil, apierrors.NewNotFound(appsv1.Resource("deployments"), "web")
		}
		return false, nil, nil
	})

	deps := makeFullDeps(kube)
	deps.Jobs = nil // force sync path
	clock := &fakeTickerClock{base: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	deps.Clock = clock

	tool := k8stools.WatchRolloutStatusTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","kind":"Deployment","name":"web","timeout_seconds":5,"poll_interval_seconds":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	// not-found maps to OutcomeNotFound
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Equal(t, int32(3), gets.Load())
	require.Equal(t, int32(1), clock.tickerCalls.Load())
	require.True(t, clock.stopped.Load())
}
