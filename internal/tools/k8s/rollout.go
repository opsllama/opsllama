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
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// validateRolloutKindArgs validates the common namespace/name/kind fields shared by all rollout tools.
func validateRolloutKindArgs(ns, name, kind string) *tools.Envelope {
	if ns == "" || name == "" {
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and name are required"}
	}
	if env := validateNamespaceLabel(ns); env != nil {
		return env
	}
	if env := validateDNS1123Subdomain("name", name); env != nil {
		return env
	}
	switch kind {
	case "Deployment", "DaemonSet", "StatefulSet":
	default:
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "kind must be Deployment, DaemonSet, or StatefulSet"}
	}
	return nil
}

// RolloutRestartArgs holds the arguments for the k8s_rollout_restart tool.
type RolloutRestartArgs struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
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
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (RolloutRestartTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(RolloutRestartArgs)

	now := deps.Clock.Now().UTC().Format(time.RFC3339)
	patch := []byte(fmt.Sprintf(
		`{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":%q}}}}}`,
		now,
	))

	var patchErr error
	switch a.Kind {
	case "Deployment":
		_, patchErr = deps.Kube.AppsV1().Deployments(a.Namespace).Patch(
			ctx, a.Name, types.MergePatchType, patch, metav1.PatchOptions{})
	case "DaemonSet":
		_, patchErr = deps.Kube.AppsV1().DaemonSets(a.Namespace).Patch(
			ctx, a.Name, types.MergePatchType, patch, metav1.PatchOptions{})
	case "StatefulSet":
		_, patchErr = deps.Kube.AppsV1().StatefulSets(a.Namespace).Patch(
			ctx, a.Name, types.MergePatchType, patch, metav1.PatchOptions{})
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

	emitRolloutAudit(ctx, deps, "k8s_rollout_restart", a.Namespace, a.Kind, a.Name, env.Outcome, patchErr)
	return env, nil
}

// WatchRolloutStatusArgs holds the arguments for the k8s_watch_rollout_status tool.
type WatchRolloutStatusArgs struct {
	Namespace        string `json:"namespace"`
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	TimeoutSecs      int    `json:"timeout_seconds,omitempty"`
	PollIntervalSecs int    `json:"poll_interval_seconds,omitempty"`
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
func (WatchRolloutStatusTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(WatchRolloutStatusArgs)
	deadline := deps.Clock.Now().Add(time.Duration(a.TimeoutSecs) * time.Second)
	// time.NewTicker uses real wall-clock time; deps.Clock.Now() is used only
	// to evaluate the deadline so tests can control timeout behaviour.
	ticker := time.NewTicker(time.Duration(a.PollIntervalSecs) * time.Second)
	defer ticker.Stop()
	for {
		ready, desired, current, err := rolloutReady(ctx, deps, a.Kind, a.Namespace, a.Name)
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		if ready {
			return tools.Envelope{
				Outcome: tools.OutcomeOK,
				Summary: fmt.Sprintf("%s %s/%s rollout complete: %d/%d ready", a.Kind, a.Namespace, a.Name, current, desired),
			}, nil
		}
		if deps.Clock.Now().After(deadline) {
			return tools.Envelope{
				Outcome:   tools.OutcomeError,
				Summary:   fmt.Sprintf("%s %s/%s rollout not complete after %ds: %d/%d ready", a.Kind, a.Namespace, a.Name, a.TimeoutSecs, current, desired),
				Retryable: false,
			}, nil
		}
		select {
		case <-ctx.Done():
			return tools.Envelope{}, ctx.Err()
		case <-ticker.C:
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

// emitRolloutAudit emits an audit event for a rollout action.
// Shared by RolloutRestartTool and RolloutUndoTool to avoid repeating the
// sha256/OTel/Emit boilerplate.
func emitRolloutAudit(ctx context.Context, deps tools.Deps, action, ns, kind, name string, outcome tools.Outcome, actionErr error) {
	if deps.Audit == nil {
		return
	}
	errStr := ""
	if actionErr != nil {
		errStr = actionErr.Error()
	}
	ph := ""
	if deps.RunID != "" {
		sum := sha256.Sum256([]byte(deps.RunID))
		ph = fmt.Sprintf("%x", sum[:8])
	}
	sc := trace.SpanFromContext(ctx).SpanContext()
	traceID, spanID := "", ""
	if sc.IsValid() {
		traceID = sc.TraceID().String()
		spanID = sc.SpanID().String()
	}
	deps.Audit.Emit(audit.Event{
		Action:     action,
		Cluster:    deps.Target.Cluster,
		Namespace:  ns,
		Kind:       kind,
		Name:       name,
		Outcome:    string(outcome),
		Error:      errStr,
		PromptHash: ph,
		RunID:      deps.RunID,
		TraceID:    traceID,
		SpanID:     spanID,
	})
}
