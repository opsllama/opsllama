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

package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/opsllama/opsllama/internal/audit"
	"github.com/opsllama/opsllama/internal/tools"
)

// rollout summary format strings shared across sync and async paths.
const (
	rolloutCompleteFormat   = "%s %s/%s rollout complete: %d/%d ready"
	rolloutIncompleteFormat = "%s %s/%s rollout not complete after %ds: %d/%d ready"
)

// RolloutRestartArgs holds the arguments for the k8s_rollout_restart tool.
type RolloutRestartArgs struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Cluster   string `json:"cluster,omitempty"`
}

// RolloutRestartTool implements tools.Tool for k8s_rollout_restart.
type RolloutRestartTool struct{}

// Name returns the tool identifier.
func (RolloutRestartTool) Name() string { return "k8s_rollout_restart" }

// Description returns a short summary for the model.
func (RolloutRestartTool) Description() string {
	return "Trigger a rolling restart of a Deployment, DaemonSet, or StatefulSet by patching the restartedAt annotation. Non-destructive."
}

// Schema returns the JSON Schema for the tool's arguments.
func (RolloutRestartTool) Schema() json.RawMessage {
	return json.RawMessage(schemaWorkloadRefRequired)
}

// Validate parses and validates raw JSON arguments.
func (RolloutRestartTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[RolloutRestartArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateWorkloadRef(a.Namespace, a.Kind, a.Name); env != nil {
		return nil, env
	}
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (RolloutRestartTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(RolloutRestartArgs)
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

	if scopeEnv := tools.CheckWriteNamespaceScope(a.Namespace, deps); scopeEnv != nil {
		emitRolloutAudit(ctx, deps, auditParams{
			action:    "k8s_rollout_restart",
			namespace: a.Namespace,
			kind:      a.Kind,
			name:      a.Name,
			outcome:   scopeEnv.Outcome,
		})
		return *scopeEnv, nil
	}

	now := deps.Clock.Now().UTC().Format(time.RFC3339)
	patch := []byte(fmt.Sprintf(
		`{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":%q}}}}}`,
		now,
	))

	var patchErr error
	switch a.Kind {
	case "Deployment":
		_, patchErr = deps.Kube.AppsV1().Deployments(a.Namespace).Patch(
			ctx, a.Name, types.MergePatchType, patch, metav1.PatchOptions{},
		)
	case "DaemonSet":
		_, patchErr = deps.Kube.AppsV1().DaemonSets(a.Namespace).Patch(
			ctx, a.Name, types.MergePatchType, patch, metav1.PatchOptions{},
		)
	case "StatefulSet":
		_, patchErr = deps.Kube.AppsV1().StatefulSets(a.Namespace).Patch(
			ctx, a.Name, types.MergePatchType, patch, metav1.PatchOptions{},
		)
	}

	var env tools.Envelope
	if patchErr != nil {
		var execErr error
		env, execErr = tools.TryMapKubeError(patchErr)
		if execErr != nil {
			return tools.Envelope{}, execErr
		}
	} else {
		env = tools.Envelope{
			Outcome: tools.OutcomeOK,
			Summary: fmt.Sprintf("Rollout restart triggered for %s %s/%s at %s", a.Kind, a.Namespace, a.Name, now),
		}
	}

	emitRolloutAudit(ctx, deps, auditParams{
		action:    "k8s_rollout_restart",
		namespace: a.Namespace,
		kind:      a.Kind,
		name:      a.Name,
		outcome:   env.Outcome,
		err:       patchErr,
	})
	return env, nil
}

// WatchRolloutStatusArgs holds the arguments for the k8s_watch_rollout_status tool.
type WatchRolloutStatusArgs struct {
	Namespace        string `json:"namespace"`
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	TimeoutSecs      int    `json:"timeout_seconds,omitempty"`
	PollIntervalSecs int    `json:"poll_interval_seconds,omitempty"`
	Cluster          string `json:"cluster,omitempty"`
}

// WatchRolloutStatusTool implements tools.Tool for k8s_watch_rollout_status.
type WatchRolloutStatusTool struct{}

// Name returns the tool identifier.
func (WatchRolloutStatusTool) Name() string { return "k8s_watch_rollout_status" }

// Description returns a short summary for the model.
func (WatchRolloutStatusTool) Description() string {
	return "Poll rollout status for a Deployment, DaemonSet, or StatefulSet until ready or timeout."
}

// Schema returns the JSON Schema for the tool's arguments.
func (WatchRolloutStatusTool) Schema() json.RawMessage {
	return json.RawMessage(schemaWatchRolloutStatus)
}

// Validate parses and validates raw JSON arguments.
func (WatchRolloutStatusTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[WatchRolloutStatusArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateWorkloadRef(a.Namespace, a.Kind, a.Name); env != nil {
		return nil, env
	}
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	if a.TimeoutSecs <= 0 {
		a.TimeoutSecs = 120
	}
	if a.TimeoutSecs > 300 {
		a.TimeoutSecs = 300
	}
	if a.PollIntervalSecs <= 0 {
		a.PollIntervalSecs = 5
	}
	if a.PollIntervalSecs > 60 {
		a.PollIntervalSecs = 60
	}
	if a.PollIntervalSecs > a.TimeoutSecs {
		a.PollIntervalSecs = a.TimeoutSecs
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
// If deps.Jobs is non-nil the rollout is watched asynchronously: the tool
// returns immediately with an operation_id and next_poll_after, and the agent
// loop transparently calls k8s_poll_operation until the rollout completes.
// When deps.Jobs is nil the original blocking behaviour is preserved.
func (WatchRolloutStatusTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(WatchRolloutStatusArgs)
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

	// Fast-path: check once before deciding whether to block or go async.
	ready, desired, current, err := rolloutReady(ctx, deps, a.Kind, a.Namespace, a.Name)
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	if ready {
		return tools.Envelope{
			Outcome: tools.OutcomeOK,
			Summary: fmt.Sprintf(rolloutCompleteFormat, a.Kind, a.Namespace, a.Name, current, desired),
		}, nil
	}

	if deps.Jobs != nil {
		return watchRolloutAsync(ctx, a, deps)
	}
	return watchRolloutSync(ctx, a, deps)
}

// watchRolloutAsync submits a background goroutine and returns an operation ID
// immediately. The agent loop transparently polls k8s_poll_operation until done.
func watchRolloutAsync(ctx context.Context, a WatchRolloutStatusArgs, deps tools.Deps) (tools.Envelope, error) {
	interval := time.Duration(a.PollIntervalSecs) * time.Second
	id, nextPollAfter, submitErr := deps.Jobs.Submit(ctx, asyncRolloutFn(a, deps), interval)
	if submitErr != nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("failed to start async rollout watch: %v", submitErr),
			Error:     submitErr.Error(),
			Retryable: false,
		}, nil
	}
	nextStr := nextPollAfter.UTC().Format(time.RFC3339)
	return tools.Envelope{
		Outcome:       tools.OutcomePending,
		Summary:       fmt.Sprintf("%s %s/%s rollout not yet ready; watching asynchronously (operation_id=%s, poll after %s)", a.Kind, a.Namespace, a.Name, id, nextStr),
		OperationID:   &id,
		NextPollAfter: &nextStr,
	}, nil
}

// tickerClock is optionally implemented by a tools.Clocker (typically in tests)
// to replace real wall-clock polling ticks with a deterministic channel.
type tickerClock interface {
	NewTicker(d time.Duration) (<-chan time.Time, func())
}

func newPollTicker(clock tools.Clocker, d time.Duration) (<-chan time.Time, func()) {
	if tc, ok := clock.(tickerClock); ok {
		return tc.NewTicker(d)
	}
	t := time.NewTicker(d)
	return t.C, t.Stop
}

// asyncRolloutFn returns the goroutine body passed to Jobs.Submit. It polls
// the rollout status until ready, timed out, or the goroutine context is cancelled.
func asyncRolloutFn(a WatchRolloutStatusArgs, deps tools.Deps) func(context.Context) (tools.Envelope, error) {
	return func(goroutineCtx context.Context) (tools.Envelope, error) {
		deadline := deps.Clock.Now().Add(time.Duration(a.TimeoutSecs) * time.Second)
		ticks, stop := newPollTicker(deps.Clock, time.Duration(a.PollIntervalSecs)*time.Second)
		defer stop()
		for {
			r, des, cur, rerr := rolloutReady(goroutineCtx, deps, a.Kind, a.Namespace, a.Name)
			if rerr != nil {
				env, execErr := tools.TryMapKubeError(rerr)
				if execErr != nil {
					return tools.Envelope{}, execErr
				}
				return env, nil
			}
			if r {
				return tools.Envelope{
					Outcome: tools.OutcomeOK,
					Summary: fmt.Sprintf(rolloutCompleteFormat, a.Kind, a.Namespace, a.Name, cur, des),
				}, nil
			}
			if deps.Clock.Now().After(deadline) {
				return tools.Envelope{
					Outcome:   tools.OutcomeError,
					Summary:   fmt.Sprintf(rolloutIncompleteFormat, a.Kind, a.Namespace, a.Name, a.TimeoutSecs, cur, des),
					Retryable: false,
				}, nil
			}
			select {
			case <-goroutineCtx.Done():
				return tools.Envelope{}, goroutineCtx.Err()
			case <-ticks:
			}
		}
	}
}

// watchRolloutSync is the blocking fallback used when deps.Jobs is nil.
// It uses time.NewTicker by default, or tickerClock.NewTicker when deps.Clock
// implements it so tests can drive poll ticks deterministically.
func watchRolloutSync(ctx context.Context, a WatchRolloutStatusArgs, deps tools.Deps) (tools.Envelope, error) {
	deadline := deps.Clock.Now().Add(time.Duration(a.TimeoutSecs) * time.Second)
	ticks, stop := newPollTicker(deps.Clock, time.Duration(a.PollIntervalSecs)*time.Second)
	defer stop()
	for {
		ready, desired, current, err := rolloutReady(ctx, deps, a.Kind, a.Namespace, a.Name)
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		if ready {
			return tools.Envelope{
				Outcome: tools.OutcomeOK,
				Summary: fmt.Sprintf(rolloutCompleteFormat, a.Kind, a.Namespace, a.Name, current, desired),
			}, nil
		}
		if deps.Clock.Now().After(deadline) {
			return tools.Envelope{
				Outcome:   tools.OutcomeError,
				Summary:   fmt.Sprintf(rolloutIncompleteFormat, a.Kind, a.Namespace, a.Name, a.TimeoutSecs, current, desired),
				Retryable: false,
			}, nil
		}
		select {
		case <-ctx.Done():
			return tools.Envelope{}, ctx.Err()
		case <-ticks:
		}
	}
}

func rolloutReady(ctx context.Context, deps tools.Deps, kind, ns, name string) (ready bool, desired, current int32, err error) {
	rep, err := getWorkloadReplicas(ctx, deps, kind, ns, name)
	if err != nil {
		return false, 0, 0, err
	}
	return isWorkloadRolloutReady(rep, kind), rep.Desired, rep.Ready, nil
}

// auditParams groups parameters for emitRolloutAudit.
type auditParams struct {
	action    string
	namespace string
	kind      string
	name      string
	outcome   tools.Outcome
	err       error
}

// emitRolloutAudit emits an audit event for a rollout action.
// Shared by RolloutRestartTool and RolloutUndoTool to avoid repeating the
// sha256/OTel/Emit boilerplate.
func emitRolloutAudit(ctx context.Context, deps tools.Deps, p auditParams) {
	if deps.Audit == nil {
		return
	}
	errStr, runHash, traceID, spanID := deps.ParseAuditParams(ctx, p.err)
	deps.Audit.Emit(&audit.Event{
		Action:     p.action,
		Cluster:    deps.Target.Cluster,
		Namespace:  p.namespace,
		Kind:       p.kind,
		Name:       p.name,
		Outcome:    string(p.outcome),
		Error:      errStr,
		PromptHash: runHash,
		RunID:      deps.RunID,
		TraceID:    traceID,
		SpanID:     spanID,
	})
}
