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
	"errors"
	"fmt"
	"sort"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const deploymentRevisionAnnotation = "deployment.kubernetes.io/revision"

// RolloutUndoArgs holds the arguments for the k8s_rollout_undo tool.
type RolloutUndoArgs struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Revision  int64  `json:"revision,omitempty"`
}

// RolloutUndoTool implements tools.Tool for k8s_rollout_undo.
type RolloutUndoTool struct{}

// Name returns the tool identifier.
func (RolloutUndoTool) Name() string { return "k8s_rollout_undo" }

// Description returns a short summary for the model.
func (RolloutUndoTool) Description() string {
	return "Roll back a Deployment, DaemonSet, or StatefulSet to a previous or specific revision. Use only after confirming the current rollout is degraded."
}

// Schema returns the JSON Schema for the tool's arguments.
func (RolloutUndoTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","minLength":1,"maxLength":63,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"},
			"kind":{"type":"string","enum":["Deployment","DaemonSet","StatefulSet"]},
			"name":{"type":"string","minLength":1,"maxLength":253},
			"revision":{"type":"integer","minimum":0,"description":"Target revision number; 0 (default) means the previous revision"}
		},
		"required":["namespace","kind","name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (RolloutUndoTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[RolloutUndoArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateWorkloadRef(a.Namespace, a.Kind, a.Name); env != nil {
		return nil, env
	}
	if a.Revision < 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "revision must be >= 0"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (RolloutUndoTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(RolloutUndoArgs)

	var undoErr error
	var targetRev int64
	var env tools.Envelope

	defer func() {
		emitRolloutAudit(ctx, deps, "k8s_rollout_undo", a.Namespace, a.Kind, a.Name, env.Outcome, undoErr)
	}()

	switch a.Kind {
	case "Deployment":
		targetRev, undoErr = undoDeployment(ctx, deps, a.Namespace, a.Name, a.Revision)
	case "DaemonSet":
		targetRev, undoErr = undoDaemonSet(ctx, deps, a.Namespace, a.Name, a.Revision)
	case "StatefulSet":
		targetRev, undoErr = undoStatefulSet(ctx, deps, a.Namespace, a.Name, a.Revision)
	}

	if undoErr != nil {
		if errors.Is(undoErr, context.Canceled) || errors.Is(undoErr, context.DeadlineExceeded) {
			env = tools.Envelope{Outcome: tools.OutcomeError}
			return tools.Envelope{}, undoErr
		}
		if guard.IsOpenCircuit(undoErr) {
			env = tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: undoErr.Error(), Retryable: false}
			return env, nil
		}
		var statusErr *k8serrors.StatusError
		if errors.As(undoErr, &statusErr) {
			var execErr error
			env, execErr = tools.TryMapKubeError(undoErr)
			if execErr != nil {
				return tools.Envelope{}, execErr
			}
		} else {
			env = tools.Envelope{Outcome: tools.OutcomeError, Summary: undoErr.Error(), Error: undoErr.Error(), Retryable: false}
		}
		return env, nil
	}

	env = tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: fmt.Sprintf("Rolled back %s %s/%s to revision %d", a.Kind, a.Namespace, a.Name, targetRev),
	}
	return env, nil
}

// undoDeployment finds the target ReplicaSet for a Deployment and patches its pod template back.
// ReplicaSets are scoped using the Deployment's label selector to avoid a full-namespace scan.
// RSes with missing or invalid revision annotations are skipped.
func undoDeployment(ctx context.Context, deps tools.Deps, ns, name string, revision int64) (int64, error) {
	result, err := withKubeBreaker(deps, func() (any, error) {
		return deps.Kube.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	})
	if err != nil {
		return 0, err
	}
	dep := result.(*appsv1.Deployment)

	if dep.Spec.Selector == nil {
		return 0, fmt.Errorf("deployment %s/%s has no selector", ns, name)
	}
	sel, selErr := metav1.LabelSelectorAsSelector(dep.Spec.Selector)
	if selErr != nil {
		return 0, fmt.Errorf("invalid selector for Deployment %s/%s: %w", ns, name, selErr)
	}
	if sel.String() == "" {
		return 0, fmt.Errorf("empty selector for Deployment %s/%s would list all ReplicaSets", ns, name)
	}

	listResult, err := withKubeBreaker(deps, func() (any, error) {
		return deps.Kube.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{LabelSelector: sel.String()})
	})
	if err != nil {
		return 0, err
	}
	rsList := listResult.(*appsv1.ReplicaSetList)

	type revRS struct {
		rev int64
		rs  appsv1.ReplicaSet
	}
	var owned []revRS
	for _, rs := range rsList.Items {
		for _, ref := range rs.OwnerReferences {
			if ref.UID != dep.UID {
				continue
			}
			rev, parseErr := strconv.ParseInt(rs.Annotations[deploymentRevisionAnnotation], 10, 64)
			if parseErr != nil || rev <= 0 {
				break // skip RSes with missing or invalid revision annotations
			}
			owned = append(owned, revRS{rev, rs})
			break
		}
	}
	sort.Slice(owned, func(i, j int) bool { return owned[i].rev < owned[j].rev })

	var target *appsv1.ReplicaSet
	var targetRev int64
	if revision == 0 {
		if len(owned) < 2 {
			return 0, fmt.Errorf("no previous revision available for Deployment %s/%s", ns, name)
		}
		target = &owned[len(owned)-2].rs
		targetRev = owned[len(owned)-2].rev
	} else {
		for i := range owned {
			if owned[i].rev == revision {
				target = &owned[i].rs
				targetRev = owned[i].rev
				break
			}
		}
		if target == nil {
			return 0, fmt.Errorf("revision %d not found for Deployment %s/%s", revision, ns, name)
		}
	}

	patchBytes, marshalErr := json.Marshal([]map[string]any{
		{"op": "replace", "path": "/spec/template", "value": target.Spec.Template},
	})
	if marshalErr != nil {
		return 0, fmt.Errorf("failed to marshal pod template: %w", marshalErr)
	}

	_, err = withKubeBreaker(deps, func() (any, error) {
		return deps.Kube.AppsV1().Deployments(ns).Patch(ctx, name, types.JSONPatchType, patchBytes, metav1.PatchOptions{})
	})
	return targetRev, err
}

// undoDaemonSet finds the target ControllerRevision for a DaemonSet and patches its pod template back.
func undoDaemonSet(ctx context.Context, deps tools.Deps, ns, name string, revision int64) (int64, error) {
	result, err := withKubeBreaker(deps, func() (any, error) {
		return deps.Kube.AppsV1().DaemonSets(ns).Get(ctx, name, metav1.GetOptions{})
	})
	if err != nil {
		return 0, err
	}
	ds := result.(*appsv1.DaemonSet)
	return undoWithControllerRevision(ctx, deps, "DaemonSet", ns, name, revision, ds.UID, ds.Spec.Selector,
		func(patch []byte) error {
			_, err := withKubeBreaker(deps, func() (any, error) {
				return deps.Kube.AppsV1().DaemonSets(ns).Patch(ctx, name, types.JSONPatchType, patch, metav1.PatchOptions{})
			})
			return err
		})
}

// undoStatefulSet finds the target ControllerRevision for a StatefulSet and patches its pod template back.
func undoStatefulSet(ctx context.Context, deps tools.Deps, ns, name string, revision int64) (int64, error) {
	result, err := withKubeBreaker(deps, func() (any, error) {
		return deps.Kube.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
	})
	if err != nil {
		return 0, err
	}
	sts := result.(*appsv1.StatefulSet)
	return undoWithControllerRevision(ctx, deps, "StatefulSet", ns, name, revision, sts.UID, sts.Spec.Selector,
		func(patch []byte) error {
			_, err := withKubeBreaker(deps, func() (any, error) {
				return deps.Kube.AppsV1().StatefulSets(ns).Patch(ctx, name, types.JSONPatchType, patch, metav1.PatchOptions{})
			})
			return err
		})
}

// undoWithControllerRevision converts the selector to a label selector string,
// locates the target ControllerRevision via undoViaControllerRevision, and applies the
// resulting patch via applyPatch.
func undoWithControllerRevision(ctx context.Context, deps tools.Deps, kind, ns, name string, revision int64, uid types.UID, selector *metav1.LabelSelector, applyPatch func([]byte) error) (int64, error) {
	if selector == nil {
		return 0, fmt.Errorf("%s %s/%s has no selector", kind, ns, name)
	}
	sel, selErr := metav1.LabelSelectorAsSelector(selector)
	if selErr != nil {
		return 0, fmt.Errorf("invalid selector for %s %s/%s: %w", kind, ns, name, selErr)
	}
	targetRev, patch, err := undoViaControllerRevision(ctx, deps, kind, ns, name, sel.String(), uid, revision)
	if err != nil {
		return 0, err
	}
	return targetRev, applyPatch(patch)
}

// undoViaControllerRevision finds the target ControllerRevision owned by ownerUID,
// extracts spec.template from its stored data, and returns a JSON patch and revision number.
// labelSelector narrows the List call to avoid a full-namespace scan.
func undoViaControllerRevision(ctx context.Context, deps tools.Deps, kind, ns, name, labelSelector string, ownerUID types.UID, revision int64) (int64, []byte, error) {
	if labelSelector == "" {
		return 0, nil, fmt.Errorf("empty selector for %s %s/%s would list all ControllerRevisions", kind, ns, name)
	}
	listResult, err := withKubeBreaker(deps, func() (any, error) {
		return deps.Kube.AppsV1().ControllerRevisions(ns).List(ctx, metav1.ListOptions{
			LabelSelector: labelSelector,
		})
	})
	if err != nil {
		return 0, nil, err
	}
	crList := listResult.(*appsv1.ControllerRevisionList)

	var owned []appsv1.ControllerRevision
	for _, cr := range crList.Items {
		for _, ref := range cr.OwnerReferences {
			if ref.UID == ownerUID {
				owned = append(owned, cr)
				break
			}
		}
	}
	sort.Slice(owned, func(i, j int) bool { return owned[i].Revision < owned[j].Revision })

	var target *appsv1.ControllerRevision
	var targetRev int64
	if revision == 0 {
		if len(owned) < 2 {
			return 0, nil, fmt.Errorf("no previous revision available for %s %s/%s", kind, ns, name)
		}
		target = &owned[len(owned)-2]
		targetRev = target.Revision
	} else {
		for i := range owned {
			if owned[i].Revision == revision {
				target = &owned[i]
				targetRev = owned[i].Revision
				break
			}
		}
		if target == nil {
			return 0, nil, fmt.Errorf("revision %d not found for %s %s/%s", revision, kind, ns, name)
		}
	}

	// ControllerRevision.Data contains the serialized workload snapshot.
	// Extract spec.template to build a JSON replace patch.
	var snapshot struct {
		Spec struct {
			Template json.RawMessage `json:"template"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(target.Data.Raw, &snapshot); err != nil {
		return 0, nil, fmt.Errorf("failed to decode revision %d data for %s %s/%s: %w", targetRev, kind, ns, name, err)
	}
	if len(snapshot.Spec.Template) == 0 {
		return 0, nil, fmt.Errorf("revision %d data does not contain spec.template for %s %s/%s", targetRev, kind, ns, name)
	}

	patch := []byte(fmt.Sprintf(`[{"op":"replace","path":"/spec/template","value":%s}]`, string(snapshot.Spec.Template)))
	return targetRev, patch, nil
}
