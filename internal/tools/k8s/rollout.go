package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/thiago-gonzaga/sre-agent/internal/audit"
	"github.com/thiago-gonzaga/sre-agent/internal/tools"
)

// AuditEmitter is the interface accepted by rollout tools for audit output.
type AuditEmitter interface {
	Emit(ev audit.Event)
}

// RolloutDeps extends tools.Deps with audit for operational tools.
type RolloutDeps struct {
	tools.Deps
	Audit      AuditEmitter
	PromptHash string
}

// ─── k8s_rollout_restart ─────────────────────────────────────────────────────

type RolloutRestartArgs struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
}

type RolloutRestartTool struct{}

func (RolloutRestartTool) Name() string { return "k8s_rollout_restart" }
func (RolloutRestartTool) Description() string {
	return "Trigger a rolling restart of a Deployment, DaemonSet, or StatefulSet by patching the restartedAt annotation. Non-destructive."
}
func (RolloutRestartTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"properties":{
			"namespace":{"type":"string"},
			"kind":{"type":"string","enum":["Deployment","DaemonSet","StatefulSet"]},
			"name":{"type":"string"}
		},
		"required":["namespace","kind","name"]
	}`)
}
func (RolloutRestartTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a RolloutRestartArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.Namespace == "" || a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and name are required"}
	}
	switch a.Kind {
	case "Deployment", "DaemonSet", "StatefulSet":
	default:
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "kind must be Deployment, DaemonSet, or StatefulSet"}
	}
	return a, nil
}
func (RolloutRestartTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(RolloutRestartArgs)
	return ExecRolloutRestart(ctx, a, deps, nil, "")
}

// ExecRolloutRestart is the implementation with audit support, called by
// the CLI wiring that has access to an AuditEmitter.
func ExecRolloutRestart(ctx context.Context, a RolloutRestartArgs, deps tools.Deps, au AuditEmitter, promptHash string) (tools.Envelope, error) {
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

	env := tools.Envelope{}
	if patchErr != nil {
		env = tools.MapKubeError(patchErr)
	} else {
		env = tools.Envelope{
			Outcome: tools.OutcomeOK,
			Summary: fmt.Sprintf("Rollout restart triggered for %s %s/%s at %s", a.Kind, a.Namespace, a.Name, now),
		}
	}

	if au != nil {
		errStr := ""
		if patchErr != nil {
			errStr = patchErr.Error()
		}
		au.Emit(audit.Event{
			Action:     "k8s_rollout_restart",
			Cluster:    deps.Target.Cluster,
			Namespace:  a.Namespace,
			Kind:       a.Kind,
			Name:       a.Name,
			Outcome:    string(env.Outcome),
			Error:      errStr,
			PromptHash: promptHash,
		})
	}
	return env, nil
}

// ─── k8s_watch_rollout_status ────────────────────────────────────────────────

type WatchRolloutStatusArgs struct {
	Namespace        string `json:"namespace"`
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	TimeoutSecs      int    `json:"timeout_seconds,omitempty"`
	PollIntervalSecs int    `json:"poll_interval_seconds,omitempty"`
}

type WatchRolloutStatusTool struct{}

func (WatchRolloutStatusTool) Name() string { return "k8s_watch_rollout_status" }
func (WatchRolloutStatusTool) Description() string {
	return "Poll rollout status for a Deployment, DaemonSet, or StatefulSet until ready or timeout."
}
func (WatchRolloutStatusTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"properties":{
			"namespace":{"type":"string"},
			"kind":{"type":"string","enum":["Deployment","DaemonSet","StatefulSet"]},
			"name":{"type":"string"},
			"timeout_seconds":{"type":"integer","description":"Max seconds to wait (default 120, max 300)"},
			"poll_interval_seconds":{"type":"integer","description":"Poll interval in seconds (default 5)"}
		},
		"required":["namespace","kind","name"]
	}`)
}
func (WatchRolloutStatusTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a WatchRolloutStatusArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.Namespace == "" || a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and name are required"}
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
	return a, nil
}
func (WatchRolloutStatusTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(WatchRolloutStatusArgs)
	deadline := deps.Clock.Now().Add(time.Duration(a.TimeoutSecs) * time.Second)
	for {
		ready, desired, current, err := rolloutReady(ctx, deps, a.Kind, a.Namespace, a.Name)
		if err != nil {
			return tools.MapKubeError(err), nil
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
			return tools.Envelope{Outcome: tools.OutcomeError, Summary: "context cancelled during rollout watch", Retryable: false}, nil
		case <-time.After(time.Duration(a.PollIntervalSecs) * time.Second):
		}
	}
}

func rolloutReady(ctx context.Context, deps tools.Deps, kind, ns, name string) (ready bool, desired, current int32, err error) {
	switch kind {
	case "Deployment":
		d, e := deps.Kube.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if e != nil {
			return false, 0, 0, e
		}
		desired = derefInt32(d.Spec.Replicas)
		current = d.Status.ReadyReplicas
		return d.Status.UpdatedReplicas == desired && d.Status.ReadyReplicas == desired, desired, current, nil
	case "DaemonSet":
		d, e := deps.Kube.AppsV1().DaemonSets(ns).Get(ctx, name, metav1.GetOptions{})
		if e != nil {
			return false, 0, 0, e
		}
		desired = d.Status.DesiredNumberScheduled
		current = d.Status.NumberReady
		return d.Status.NumberReady == desired && d.Status.UpdatedNumberScheduled == desired, desired, current, nil
	case "StatefulSet":
		d, e := deps.Kube.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if e != nil {
			return false, 0, 0, e
		}
		desired = derefInt32(d.Spec.Replicas)
		current = d.Status.ReadyReplicas
		return d.Status.ReadyReplicas == desired && d.Status.UpdatedReplicas == desired, desired, current, nil
	}
	return false, 0, 0, fmt.Errorf("unsupported kind: %q", kind)
}
