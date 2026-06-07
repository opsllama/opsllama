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
	corev1 "k8s.io/api/core/v1"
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
	Cluster   string `json:"cluster,omitempty"`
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
	return json.RawMessage(schemaRolloutUndo)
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
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (RolloutUndoTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(RolloutUndoArgs)
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

	var undoErr error
	var targetRev int64
	var env tools.Envelope

	defer func() {
		emitRolloutAudit(ctx, deps, auditParams{
			action:    "k8s_rollout_undo",
			namespace: a.Namespace,
			kind:      a.Kind,
			name:      a.Name,
			outcome:   env.Outcome,
			err:       undoErr,
		})
	}()

	if scopeEnv := tools.CheckWriteNamespaceScope(a.Namespace, deps); scopeEnv != nil {
		env = *scopeEnv
		return env, nil
	}

	switch a.Kind {
	case "Deployment":
		targetRev, undoErr = undoDeployment(ctx, deps, a.Namespace, a.Name, a.Revision)
	case "DaemonSet":
		targetRev, undoErr = undoDaemonSet(ctx, deps, a.Namespace, a.Name, a.Revision)
	case "StatefulSet":
		targetRev, undoErr = undoStatefulSet(ctx, deps, a.Namespace, a.Name, a.Revision)
	default:
		undoErr = fmt.Errorf("unsupported workload kind: %s", a.Kind)
	}

	if undoErr != nil {
		if errors.Is(undoErr, context.Canceled) || errors.Is(undoErr, context.DeadlineExceeded) {
			// Ensure env.Outcome is set before returning on cancellation.
			env.Outcome = tools.OutcomeError
			return tools.Envelope{}, undoErr
		}
		if guard.IsOpenCircuit(undoErr) {
			env = tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: undoErr.Error(), Retryable: false}
			return env, nil
		}

		// Only real Kubernetes API StatusErrors are classified via TryMapKubeError.
		// Domain-logic failures (no previous revision, revision not found, decode
		// errors, etc.) carry their own descriptive message and would otherwise be
		// flattened to a generic "kubernetes error" summary.
		var statusErr *k8serrors.StatusError
		if !errors.As(undoErr, &statusErr) {
			env = tools.Envelope{
				Outcome:   tools.OutcomeError,
				Summary:   undoErr.Error(),
				Error:     undoErr.Error(),
				Retryable: false,
			}
			return env, nil
		}

		var execErr error
		env, execErr = tools.TryMapKubeError(undoErr)
		return env, execErr
	}

	env = tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: fmt.Sprintf("Rolled back %s %s/%s to revision %d", a.Kind, a.Namespace, a.Name, targetRev),
	}
	return env, nil
}

type rolloutUndoQuery struct {
	kind          string
	namespace     string
	name          string
	revision      int64
	uid           types.UID
	labelSelector string
}

type revRS struct {
	rev int64
	rs  appsv1.ReplicaSet
}

func stripControllerLabels(labels map[string]string) map[string]string {
	if labels == nil {
		return nil
	}
	cleaned := make(map[string]string, len(labels))
	for k, v := range labels {
		// Remove controller-managed labels to better match kubectl behavior.
		if k != "pod-template-hash" && k != "controller-revision-hash" && k != "controller.kubernetes.io/hash" {
			cleaned[k] = v
		}
	}
	return cleaned
}

// undoDeployment finds the target ReplicaSet for a Deployment and patches its pod template back.
// ReplicaSets are scoped using the Deployment's label selector to avoid a full-namespace scan.
// RSes with missing or invalid revision annotations are skipped.
func undoDeployment(ctx context.Context, deps tools.Deps, ns, name string, revision int64) (int64, error) {
	dep, selStr, err := getDeploymentAndSelector(ctx, deps, ns, name)
	if err != nil {
		return 0, err
	}

	owned, err := getSortedOwnedReplicaSets(ctx, deps, ns, selStr, dep.UID)
	if err != nil {
		return 0, err
	}

	target, targetRev, err := findTargetReplicaSet(owned, revision, ns, name)
	if err != nil {
		return 0, err
	}

	templateCopy := target.Spec.Template.DeepCopy()
	templateCopy.Labels = stripControllerLabels(templateCopy.Labels)

	// Use JSON Patch (replace) to ensure the workload template exactly matches the revision.
	patchBytes, marshalErr := json.Marshal([]map[string]any{
		{"op": "replace", "path": "/spec/template", "value": templateCopy},
	})
	if marshalErr != nil {
		return 0, fmt.Errorf("failed to marshal pod template: %w", marshalErr)
	}

	_, err = withKubeBreaker(deps, func() (any, error) {
		return deps.Kube.AppsV1().Deployments(ns).Patch(ctx, name, types.JSONPatchType, patchBytes, metav1.PatchOptions{})
	})
	return targetRev, err
}

func getDeploymentAndSelector(ctx context.Context, deps tools.Deps, ns, name string) (*appsv1.Deployment, string, error) {
	result, err := withKubeBreaker(deps, func() (any, error) {
		return deps.Kube.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	})
	if err != nil {
		return nil, "", err
	}
	dep := result.(*appsv1.Deployment)

	// Explicitly guard against nil or empty selectors.
	if dep.Spec.Selector == nil {
		return nil, "", fmt.Errorf("deployment %s/%s has no selector", ns, name)
	}
	sel, selErr := metav1.LabelSelectorAsSelector(dep.Spec.Selector)
	if selErr != nil {
		return nil, "", fmt.Errorf("invalid selector for Deployment %s/%s: %w", ns, name, selErr)
	}
	selStr := sel.String()
	if selStr == "" {
		return nil, "", fmt.Errorf("empty selector for Deployment %s/%s would list all ReplicaSets", ns, name)
	}
	return dep, selStr, nil
}

func getSortedOwnedReplicaSets(ctx context.Context, deps tools.Deps, ns, selStr string, depUID types.UID) ([]revRS, error) {
	listResult, err := withKubeBreaker(deps, func() (any, error) {
		return deps.Kube.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{LabelSelector: selStr})
	})
	if err != nil {
		return nil, err
	}
	rsList := listResult.(*appsv1.ReplicaSetList)

	var owned []revRS
	for _, rs := range rsList.Items {
		for _, ref := range rs.OwnerReferences {
			if ref.UID != depUID {
				continue
			}
			// Explicitly handle ParseInt errors for revision history.
			rev, parseErr := strconv.ParseInt(rs.Annotations[deploymentRevisionAnnotation], 10, 64)
			if parseErr != nil || rev <= 0 {
				break
			}
			owned = append(owned, revRS{rev, rs})
			break
		}
	}
	sort.Slice(owned, func(i, j int) bool { return owned[i].rev < owned[j].rev })
	return owned, nil
}

func findTargetReplicaSet(owned []revRS, revision int64, ns, name string) (*appsv1.ReplicaSet, int64, error) {
	if revision == 0 {
		if len(owned) < 2 {
			// Include identity in "no previous revision" error.
			return nil, 0, fmt.Errorf("no previous revision available for Deployment %s/%s", ns, name)
		}
		return &owned[len(owned)-2].rs, owned[len(owned)-2].rev, nil
	}
	for i := range owned {
		if owned[i].rev == revision {
			return &owned[i].rs, owned[i].rev, nil
		}
	}
	// Include identity in "revision not found" error.
	return nil, 0, fmt.Errorf("revision %d not found for Deployment %s/%s", revision, ns, name)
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
	q := rolloutUndoQuery{
		kind:      "DaemonSet",
		namespace: ns,
		name:      name,
		revision:  revision,
		uid:       ds.UID,
	}
	return undoWithControllerRevision(ctx, deps, q, ds.Spec.Selector,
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
	q := rolloutUndoQuery{
		kind:      "StatefulSet",
		namespace: ns,
		name:      name,
		revision:  revision,
		uid:       sts.UID,
	}
	return undoWithControllerRevision(ctx, deps, q, sts.Spec.Selector,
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
func undoWithControllerRevision(ctx context.Context, deps tools.Deps, q rolloutUndoQuery, selector *metav1.LabelSelector, applyPatch func([]byte) error) (int64, error) {
	// Explicitly guard against nil or empty selectors.
	if selector == nil {
		return 0, fmt.Errorf("%s %s/%s has no selector", q.kind, q.namespace, q.name)
	}
	sel, selErr := metav1.LabelSelectorAsSelector(selector)
	if selErr != nil {
		return 0, fmt.Errorf("invalid selector for %s %s/%s: %w", q.kind, q.namespace, q.name, selErr)
	}
	q.labelSelector = sel.String()
	if q.labelSelector == "" {
		return 0, fmt.Errorf("empty selector for %s %s/%s would list all ControllerRevisions", q.kind, q.namespace, q.name)
	}

	targetRev, patch, err := undoViaControllerRevision(ctx, deps, q)
	if err != nil {
		return 0, err
	}
	return targetRev, applyPatch(patch)
}

// undoViaControllerRevision finds the target ControllerRevision owned by ownerUID,
// extracts spec.template from its stored data, and returns a JSON patch and revision number.
// labelSelector narrows the List call to avoid a full-namespace scan.
func undoViaControllerRevision(ctx context.Context, deps tools.Deps, q rolloutUndoQuery) (int64, []byte, error) {
	owned, err := getSortedOwnedControllerRevisions(ctx, deps, q)
	if err != nil {
		return 0, nil, err
	}

	target, targetRev, err := findTargetControllerRevision(owned, q)
	if err != nil {
		return 0, nil, err
	}

	var snapshot struct {
		Spec struct {
			Template json.RawMessage `json:"template"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(target.Data.Raw, &snapshot); err != nil {
		return 0, nil, fmt.Errorf("failed to decode revision %d data for %s %s/%s: %w", targetRev, q.kind, q.namespace, q.name, err)
	}
	if len(snapshot.Spec.Template) == 0 {
		return 0, nil, fmt.Errorf("revision %d data does not contain spec.template for %s %s/%s", targetRev, q.kind, q.namespace, q.name)
	}

	var template corev1.PodTemplateSpec
	if err := json.Unmarshal(snapshot.Spec.Template, &template); err != nil {
		return 0, nil, fmt.Errorf("failed to decode revision %d template: %w", targetRev, err)
	}
	template.Labels = stripControllerLabels(template.Labels)

	templateBytes, marshalErr := json.Marshal(template)
	if marshalErr != nil {
		return 0, nil, fmt.Errorf("failed to marshal cleaned template: %w", marshalErr)
	}

	// Use JSON Patch (replace) to ensure the workload template exactly matches the revision.
	patch := []byte(fmt.Sprintf(`[{"op":"replace","path":"/spec/template","value":%s}]`, string(templateBytes)))
	return targetRev, patch, nil
}

func getSortedOwnedControllerRevisions(ctx context.Context, deps tools.Deps, q rolloutUndoQuery) ([]appsv1.ControllerRevision, error) {
	listResult, err := withKubeBreaker(deps, func() (any, error) {
		return deps.Kube.AppsV1().ControllerRevisions(q.namespace).List(ctx, metav1.ListOptions{
			LabelSelector: q.labelSelector,
		})
	})
	if err != nil {
		return nil, err
	}
	crList := listResult.(*appsv1.ControllerRevisionList)

	var owned []appsv1.ControllerRevision
	for _, cr := range crList.Items {
		for _, ref := range cr.OwnerReferences {
			if ref.UID == q.uid {
				owned = append(owned, cr)
				break
			}
		}
	}
	sort.Slice(owned, func(i, j int) bool { return owned[i].Revision < owned[j].Revision })
	return owned, nil
}

func findTargetControllerRevision(owned []appsv1.ControllerRevision, q rolloutUndoQuery) (*appsv1.ControllerRevision, int64, error) {
	if q.revision == 0 {
		if len(owned) < 2 {
			// Include identity in "no previous revision" error.
			return nil, 0, fmt.Errorf("no previous revision available for %s %s/%s", q.kind, q.namespace, q.name)
		}
		target := &owned[len(owned)-2]
		return target, target.Revision, nil
	}
	for i := range owned {
		if owned[i].Revision == q.revision {
			return &owned[i], owned[i].Revision, nil
		}
	}
	// Include identity in "revision not found" error.
	return nil, 0, fmt.Errorf("revision %d not found for %s %s/%s", q.revision, q.kind, q.namespace, q.name)
}
