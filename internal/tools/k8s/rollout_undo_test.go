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
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stypes "k8s.io/apimachinery/pkg/types"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

func makeTestDeps(kube *k8sfake.Clientset, auditSink *testfakes.CaptureAudit, runID string) tools.Deps {
	logger, _ := testfakes.NewCaptureLogger()
	if kube == nil {
		kube = k8sfake.NewSimpleClientset()
	}
	var emitter audit.Emitter
	if auditSink != nil {
		emitter = auditSink
	}
	return tools.Deps{
		Kube:    kube,
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "test-cluster", Namespace: "default", WriteNamespaces: []string{"default"}},
		Limits:  tools.Limits{MaxToolBytes: 64 * 1024, MaxLogBytes: 64 * 1024, MaxItems: 50},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{},
		Audit:   emitter,
		RunID:   runID,
		Logger:  logger,
	}
}

func assertAuditEvent(t *testing.T, auditSink *testfakes.CaptureAudit, expected audit.Event) {
	t.Helper()
	require.Len(t, auditSink.Events, 1)
	ev := auditSink.Events[0]
	require.Equal(t, expected.Action, ev.Action)
	require.Equal(t, expected.Cluster, ev.Cluster)
	require.Equal(t, expected.Namespace, ev.Namespace)
	require.Equal(t, expected.Kind, ev.Kind)
	require.Equal(t, expected.Name, ev.Name)
	require.NotEmpty(t, ev.PromptHash)
	require.Equal(t, expected.RunID, ev.RunID)
}

func runRolloutUndoErr(workload runtime.Object, args string) (tools.Envelope, error) {
	kube := k8sfake.NewSimpleClientset(workload)
	tool := k8stools.RolloutUndoTool{}
	a, _ := tool.Validate(json.RawMessage(args))
	return tool.Execute(context.Background(), a, makeUndoDeps(kube))
}

func makeUndoDeps(kube *k8sfake.Clientset) tools.Deps {
	return makeTestDeps(kube, nil, "")
}

func makeUndoDepsWithAudit(kube *k8sfake.Clientset, auditSink *testfakes.CaptureAudit) tools.Deps {
	return makeTestDeps(kube, auditSink, "run-undo-xyz")
}

func crData(t *testing.T, template corev1.PodTemplateSpec) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"spec": map[string]any{"template": template},
	})
	require.NoError(t, err)
	return data
}

func makeCR(uid k8stypes.UID, name string, revision int64, data []byte) *appsv1.ControllerRevision {
	return &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{UID: uid}},
		},
		Revision: revision,
		Data:     runtime.RawExtension{Raw: data},
	}
}

func makeDeployment(uid k8stypes.UID, name, label string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: uid},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": label}}},
	}
}

func makeRS(depUID k8stypes.UID, name, label, revNum string) *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       "default",
			Labels:          map[string]string{"app": label},
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": revNum},
			OwnerReferences: []metav1.OwnerReference{{UID: depUID}},
		},
	}
}

func parsePatchTemplate(t *testing.T, actions []k8stesting.Action, resource string) corev1.PodTemplateSpec {
	t.Helper()
	var patchAction k8stesting.PatchAction
	for _, action := range actions {
		if action.GetVerb() == "patch" && action.GetResource().Resource == resource {
			patchAction = action.(k8stesting.PatchAction)
			break
		}
	}
	require.NotNil(t, patchAction, "patch action for %s not found", resource)

	var patch []map[string]any
	err := json.Unmarshal(patchAction.GetPatch(), &patch)
	require.NoError(t, err)
	require.Len(t, patch, 1)

	valBytes, err := json.Marshal(patch[0]["value"])
	require.NoError(t, err)

	var template corev1.PodTemplateSpec
	err = json.Unmarshal(valBytes, &template)
	require.NoError(t, err)

	return template
}

func TestRolloutUndo_Validate_InvalidJSON(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`not json`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestRolloutUndo_Validate_BadNamespace(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"UPPER","kind":"Deployment","name":"web"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestRolloutUndo_Validate_BadName(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"UPPER_INVALID"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestRolloutUndo_Validate_InvalidKind(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"CronJob","name":"x"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestRolloutUndo_Validate_MissingName(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestRolloutUndo_Validate_NegativeRevision(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web","revision":-1}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestRolloutUndo_Deployment_Success(t *testing.T) {
	dep := makeDeployment("dep-uid-1", "web", "web")
	rs1 := makeRS("dep-uid-1", "web-rs1", "web", "1")
	rs2 := makeRS("dep-uid-1", "web-rs2", "web", "2")

	kube := k8sfake.NewSimpleClientset(dep, rs1, rs2)
	tool := k8stools.RolloutUndoTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "revision 1")
}

func TestRolloutUndo_Deployment_SpecificRevision(t *testing.T) {
	dep := makeDeployment("dep-uid-2", "api", "api")
	rs1 := makeRS("dep-uid-2", "api-rs1", "api", "1")
	rs3 := makeRS("dep-uid-2", "api-rs3", "api", "3")

	kube := k8sfake.NewSimpleClientset(dep, rs1, rs3)
	tool := k8stools.RolloutUndoTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api","revision":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "revision 1")
}

func TestRolloutUndo_Deployment_SpecificRevisionNotFound(t *testing.T) {
	dep := makeDeployment("dep-uid-rev-miss", "api", "api")
	rs1 := makeRS("dep-uid-rev-miss", "api-rs1", "api", "1")

	kube := k8sfake.NewSimpleClientset(dep, rs1)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api","revision":5}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Error, "revision 5 not found")
	require.Contains(t, env.Summary, "revision 5 not found")
	require.Equal(t, env.Summary, env.Error)
	require.False(t, env.Retryable)
}

func TestRolloutUndo_Deployment_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"missing"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestRolloutUndo_Deployment_NoHistory(t *testing.T) {
	dep := makeDeployment("dep-uid-3", "web", "web")
	rs := makeRS("dep-uid-3", "web-only", "web", "1")

	kube := k8sfake.NewSimpleClientset(dep, rs)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Error, "no previous revision")
	require.Contains(t, env.Summary, "no previous revision")
	require.Equal(t, env.Summary, env.Error)
	require.False(t, env.Retryable)
}

func TestRolloutUndo_Deployment_RBACDenied(t *testing.T) {
	dep := makeDeployment("dep-uid-4", "web", "web")
	rs1 := makeRS("dep-uid-4", "web-rs1", "web", "1")
	rs2 := makeRS("dep-uid-4", "web-rs2", "web", "2")

	kube := k8sfake.NewSimpleClientset(dep, rs1, rs2)
	kube.PrependReactor("patch", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(
			schema.GroupResource{Group: "apps", Resource: "deployments"}, "web", errors.New("access denied"))
	})

	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBlocked, env.Outcome)
}

func TestRolloutUndo_ControllerRevision_Success(t *testing.T) {
	prevTemplate := corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "app:v1"}}},
	}
	uid := k8stypes.UID("wl-uid-1")

	tests := []struct {
		name        string
		workload    runtime.Object
		label       string
		validateArg string
	}{
		{
			name:  "StatefulSet",
			label: "db",
			workload: &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default", UID: uid},
				Spec:       appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "db"}}},
			},
			validateArg: `{"namespace":"default","kind":"StatefulSet","name":"db"}`,
		},
		{
			name:  "DaemonSet",
			label: "agent",
			workload: &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: uid},
				Spec:       appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "agent"}}},
			},
			validateArg: `{"namespace":"default","kind":"DaemonSet","name":"agent"}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cr1 := makeCR(uid, "wl-cr1", 1, crData(t, prevTemplate))
			cr1.Labels = map[string]string{"app": tc.label}
			cr2 := makeCR(uid, "wl-cr2", 2, crData(t, corev1.PodTemplateSpec{}))
			cr2.Labels = map[string]string{"app": tc.label}

			kube := k8sfake.NewSimpleClientset(tc.workload, cr1, cr2)
			tool := k8stools.RolloutUndoTool{}
			args, failEnv := tool.Validate(json.RawMessage(tc.validateArg))
			require.Nil(t, failEnv)

			env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
			require.NoError(t, err)
			require.Equal(t, tools.OutcomeOK, env.Outcome)
			require.Contains(t, env.Summary, "revision 1")
		})
	}
}

func TestRolloutUndo_ControllerRevision_SpecificRevision(t *testing.T) {
	uid := k8stypes.UID("sts-uid-specrev")
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default", UID: uid},
		Spec:       appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "db"}}},
	}
	prevTemplate := corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "db", Image: "postgres:13"}}},
	}
	cr1 := makeCR(uid, "db-cr1", 1, crData(t, prevTemplate))
	cr1.Labels = map[string]string{"app": "db"}
	cr3 := makeCR(uid, "db-cr3", 3, crData(t, corev1.PodTemplateSpec{}))
	cr3.Labels = map[string]string{"app": "db"}

	kube := k8sfake.NewSimpleClientset(sts, cr1, cr3)
	tool := k8stools.RolloutUndoTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"StatefulSet","name":"db","revision":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "revision 1")
}

func TestRolloutUndo_ControllerRevision_ErrorCases(t *testing.T) {
	validData := crData(t, corev1.PodTemplateSpec{})
	emptySpecData, _ := json.Marshal(map[string]any{"spec": map[string]any{}})

	tests := []struct {
		name        string
		workload    runtime.Object
		label       string
		crs         []*appsv1.ControllerRevision
		validateArg string
		wantError   string
	}{
		{
			name:  "no_history",
			label: "agent",
			workload: &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: "ds-uid-nohist"},
				Spec:       appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "agent"}}},
			},
			crs:         []*appsv1.ControllerRevision{makeCR("ds-uid-nohist", "agent-cr1", 1, validData)},
			validateArg: `{"namespace":"default","kind":"DaemonSet","name":"agent"}`,
			wantError:   "no previous revision",
		},
		{
			name:  "revision_not_found",
			label: "agent",
			workload: &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: "ds-uid-revmiss"},
				Spec:       appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "agent"}}},
			},
			crs:         []*appsv1.ControllerRevision{makeCR("ds-uid-revmiss", "agent-cr1", 1, validData)},
			validateArg: `{"namespace":"default","kind":"DaemonSet","name":"agent","revision":5}`,
			wantError:   "revision 5 not found",
		},
		{
			name:  "bad_cr_data",
			label: "db",
			workload: &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default", UID: "sts-uid-baddata"},
				Spec:       appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "db"}}},
			},
			crs: []*appsv1.ControllerRevision{
				makeCR("sts-uid-baddata", "db-cr1", 1, []byte(`not json`)),
				makeCR("sts-uid-baddata", "db-cr2", 2, validData),
			},
			validateArg: `{"namespace":"default","kind":"StatefulSet","name":"db"}`,
			wantError:   "failed to decode",
		},
		{
			name:  "empty_template",
			label: "agent",
			workload: &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: "ds-uid-emptytpl"},
				Spec:       appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "agent"}}},
			},
			crs: []*appsv1.ControllerRevision{
				makeCR("ds-uid-emptytpl", "agent-cr1", 1, emptySpecData),
				makeCR("ds-uid-emptytpl", "agent-cr2", 2, validData),
			},
			validateArg: `{"namespace":"default","kind":"DaemonSet","name":"agent"}`,
			wantError:   "does not contain spec.template",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			objs := []runtime.Object{tc.workload}
			for _, cr := range tc.crs {
				cr.Labels = map[string]string{"app": tc.label}
				objs = append(objs, cr)
			}
			kube := k8sfake.NewSimpleClientset(objs...)
			tool := k8stools.RolloutUndoTool{}
			args, _ := tool.Validate(json.RawMessage(tc.validateArg))

			env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
			require.NoError(t, err)
			require.Equal(t, tools.OutcomeError, env.Outcome)
			require.Contains(t, env.Error, tc.wantError)
			require.Contains(t, env.Summary, tc.wantError)
			require.False(t, env.Retryable)
		})
	}
}

func TestRolloutUndo_StatefulSet_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"StatefulSet","name":"missing"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestRolloutUndo_AuditEmitted(t *testing.T) {
	auditSink := &testfakes.CaptureAudit{}
	kube := k8sfake.NewSimpleClientset()
	deps := makeUndoDepsWithAudit(kube, auditSink)

	tool := k8stools.RolloutUndoTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)

	assertAuditEvent(t, auditSink, audit.Event{
		Action:    "k8s_rollout_undo",
		Cluster:   "test-cluster",
		Namespace: "default",
		Kind:      "Deployment",
		Name:      "api",
		RunID:     "run-undo-xyz",
	})
}

func TestRolloutUndo_NoAuditWithNilEmitter(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := makeUndoDeps(kube)
	deps.Audit = nil

	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"x"}`))
	_, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err) // must not panic
}

// TestRolloutUndo_AuditOutcomeOnContextCanceled verifies that the deferred audit event
// carries a non-empty Outcome even when Execute returns early due to context cancellation.
func TestRolloutUndo_AuditOutcomeOnContextCanceled(t *testing.T) {
	auditSink := &testfakes.CaptureAudit{}
	kube := k8sfake.NewSimpleClientset()
	kube.PrependReactor("get", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})
	deps := makeUndoDepsWithAudit(kube, auditSink)

	tool := k8stools.RolloutUndoTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)

	_, err := tool.Execute(context.Background(), args, deps)
	require.ErrorIs(t, err, context.Canceled)

	// The deferred audit must have fired and must carry a non-empty Outcome.
	require.Len(t, auditSink.Events, 1)
	require.NotEmpty(t, auditSink.Events[0].Outcome, "audit Outcome must not be empty on context cancellation")
}

func TestRolloutUndo_Deployment_NilSelector(t *testing.T) {
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", UID: "dep-nilsel"},
	}
	kube := k8sfake.NewSimpleClientset(dep)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Error, "has no selector")
}

func TestRolloutUndo_Deployment_EmptySelector(t *testing.T) {
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", UID: "dep-emptysel"},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{}},
	}
	kube := k8sfake.NewSimpleClientset(dep)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Error, "empty selector")
}

func TestRolloutUndo_Deployment_InvalidSelector(t *testing.T) {
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", UID: "dep-invalidsel"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{
					{
						Key:      "app",
						Operator: "invalid-operator",
					},
				},
			},
		},
	}
	kube := k8sfake.NewSimpleClientset(dep)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.False(t, env.Retryable)
	require.Contains(t, env.Error, "invalid selector for Deployment default/web")
	require.Contains(t, env.Summary, "invalid selector for Deployment default/web")
	require.NotEqual(t, "kubernetes error", env.Summary)
	require.Equal(t, env.Error, env.Summary)
}

func TestRolloutUndo_Deployment_RSListError(t *testing.T) {
	dep := makeDeployment("dep-rslist", "web", "web")
	kube := k8sfake.NewSimpleClientset(dep)
	kube.PrependReactor("list", "replicasets", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("etcd unavailable")
	})
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "etcd unavailable")
	require.Equal(t, env.Summary, env.Error)
	require.False(t, env.Retryable)
}

func TestRolloutUndo_Deployment_SkipsWrongOwnerAndBadAnnotation(t *testing.T) {
	dep := makeDeployment("dep-uid-filt", "web", "web")
	rsWrong := makeRS("other-uid", "web-wrong", "web", "3")
	rsBad := makeRS("dep-uid-filt", "web-bad", "web", "bad")
	rs1 := makeRS("dep-uid-filt", "web-rs1", "web", "1")
	rs2 := makeRS("dep-uid-filt", "web-rs2", "web", "2")
	kube := k8sfake.NewSimpleClientset(dep, rsWrong, rsBad, rs1, rs2)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "revision 1")
}

func TestRolloutUndo_DaemonSet_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"DaemonSet","name":"missing"}`))
	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestRolloutUndo_NilSelector(t *testing.T) {
	tests := []struct {
		name     string
		workload runtime.Object
		args     string
	}{
		{
			name: "DaemonSet",
			workload: &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: "ds-nilsel"},
			},
			args: `{"namespace":"default","kind":"DaemonSet","name":"agent"}`,
		},
		{
			name: "StatefulSet",
			workload: &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default", UID: "sts-nilsel"},
			},
			args: `{"namespace":"default","kind":"StatefulSet","name":"db"}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env, err := runRolloutUndoErr(tc.workload, tc.args)
			require.NoError(t, err)
			require.Equal(t, tools.OutcomeError, env.Outcome)
			require.Contains(t, env.Error, "has no selector")
		})
	}
}

func TestRolloutUndo_DaemonSet_EmptySelector(t *testing.T) {
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: "ds-emptysel"},
		Spec:       appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{}},
	}
	kube := k8sfake.NewSimpleClientset(ds)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"DaemonSet","name":"agent"}`))
	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Error, "empty selector")
}

func TestRolloutUndo_DaemonSet_InvalidSelector(t *testing.T) {
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: "ds-invalidsel"},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{
					{
						Key:      "app",
						Operator: "invalid-operator",
					},
				},
			},
		},
	}
	kube := k8sfake.NewSimpleClientset(ds)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"DaemonSet","name":"agent"}`))
	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Error, "invalid selector")
}

func TestRolloutUndo_DaemonSet_CRListError(t *testing.T) {
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: "ds-crlist"},
		Spec:       appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "agent"}}},
	}
	kube := k8sfake.NewSimpleClientset(ds)
	kube.PrependReactor("list", "controllerrevisions", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("etcd unavailable")
	})
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"DaemonSet","name":"agent"}`))
	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Summary, "etcd unavailable")
	require.Equal(t, env.Summary, env.Error)
	require.False(t, env.Retryable)
}

func TestRolloutUndo_BreakerOpen(t *testing.T) {
	breakers := guard.NewBreakers()
	for range 5 {
		_, _ = guard.Execute(breakers.Kubernetes, func() (any, error) {
			return nil, errors.New("injected failure")
		})
	}

	kube := k8sfake.NewSimpleClientset()
	deps := makeUndoDeps(kube)
	deps.Breakers = breakers

	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

func TestRolloutUndo_UnsupportedKind(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.RolloutUndoTool{}
	args := k8stools.RolloutUndoArgs{
		Namespace: "default",
		Kind:      "Pod",
		Name:      "web",
	}
	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Contains(t, env.Error, "unsupported workload kind")
}

func TestRolloutUndo_LabelStripping_Deployment(t *testing.T) {
	dep := makeDeployment("dep-uid-labels", "web", "web")
	rs1 := makeRS("dep-uid-labels", "web-old", "web", "1")
	rs1.Spec.Template = corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{
			Labels: map[string]string{
				"app":                           "web",
				"pod-template-hash":             "12345",
				"controller.kubernetes.io/hash": "abc",
			},
		},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.20"}}},
	}
	rs2 := makeRS("dep-uid-labels", "web-new", "web", "2")
	rs2.Spec.Template = corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{
			Labels: map[string]string{
				"app":                           "web",
				"pod-template-hash":             "67890",
				"controller.kubernetes.io/hash": "def",
			},
		},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.21"}}},
	}

	kube := k8sfake.NewSimpleClientset(dep, rs1, rs2)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))

	_, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)

	template := parsePatchTemplate(t, kube.Actions(), "deployments")

	require.Equal(t, "nginx:1.20", template.Spec.Containers[0].Image)
	require.Equal(t, "web", template.Labels["app"])
	require.NotContains(t, template.Labels, "pod-template-hash")
	require.NotContains(t, template.Labels, "controller.kubernetes.io/hash")
	require.NotContains(t, template.Labels, "controller-revision-hash")
}

func TestRolloutUndo_LabelStripping_ControllerRevision(t *testing.T) {
	uid := k8stypes.UID("sts-uid-labels")
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default", UID: uid},
		Spec:       appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "db"}}},
	}

	prevTemplate := corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{
			Labels: map[string]string{
				"app":                           "db",
				"controller-revision-hash":      "cr-123",
				"controller.kubernetes.io/hash": "cr-abc",
			},
		},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "db", Image: "postgres:13"}}},
	}

	cr1 := makeCR(uid, "db-cr1", 1, crData(t, prevTemplate))
	cr1.Labels = map[string]string{"app": "db"}
	cr2 := makeCR(uid, "db-cr2", 2, crData(t, corev1.PodTemplateSpec{}))
	cr2.Labels = map[string]string{"app": "db"}

	kube := k8sfake.NewSimpleClientset(sts, cr1, cr2)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"StatefulSet","name":"db"}`))

	_, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)

	template := parsePatchTemplate(t, kube.Actions(), "statefulsets")

	require.Equal(t, "postgres:13", template.Spec.Containers[0].Image)
	require.Equal(t, "db", template.Labels["app"])
	require.NotContains(t, template.Labels, "controller-revision-hash")
	require.NotContains(t, template.Labels, "controller.kubernetes.io/hash")
	require.NotContains(t, template.Labels, "pod-template-hash")
}

// TestRolloutUndo_Execute_ErrorBranches verifies Execute classifies undo failures
// per the non-StatusError branch (descriptive summaries) and the StatusError
// branch routed through TryMapKubeError (transient errors marked retryable).
func TestRolloutUndo_Execute_ErrorBranches(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(t *testing.T) (*k8sfake.Clientset, string)
		wantSummary string
		wantRetry   bool
	}{
		{
			name: "domain_error_no_previous_revision",
			setup: func(t *testing.T) (*k8sfake.Clientset, string) {
				dep := makeDeployment("dep-uid-exec-branch", "web", "web")
				rs := makeRS("dep-uid-exec-branch", "web-only", "web", "1")
				return k8sfake.NewSimpleClientset(dep, rs),
					`{"namespace":"default","kind":"Deployment","name":"web"}`
			},
			wantSummary: "no previous revision",
			wantRetry:   false,
		},
		{
			name: "domain_error_revision_not_found",
			setup: func(t *testing.T) (*k8sfake.Clientset, string) {
				dep := makeDeployment("dep-uid-exec-rev", "api", "api")
				rs := makeRS("dep-uid-exec-rev", "api-rs1", "api", "1")
				return k8sfake.NewSimpleClientset(dep, rs),
					`{"namespace":"default","kind":"Deployment","name":"api","revision":5}`
			},
			wantSummary: "revision 5 not found",
			wantRetry:   false,
		},
		{
			name: "transient_status_error",
			setup: func(t *testing.T) (*k8sfake.Clientset, string) {
				dep := makeDeployment("dep-uid-exec-transient", "web", "web")
				rs1 := makeRS("dep-uid-exec-transient", "web-rs1", "web", "1")
				rs2 := makeRS("dep-uid-exec-transient", "web-rs2", "web", "2")
				kube := k8sfake.NewSimpleClientset(dep, rs1, rs2)
				kube.PrependReactor("patch", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, k8serrors.NewServerTimeout(
						schema.GroupResource{Group: "apps", Resource: "deployments"}, "web", 5,
					)
				})
				return kube, `{"namespace":"default","kind":"Deployment","name":"web"}`
			},
			wantSummary: "transient error",
			wantRetry:   true,
		},
		{
			name: "non_status_error_preserves_message",
			setup: func(t *testing.T) (*k8sfake.Clientset, string) {
				dep := makeDeployment("dep-uid-exec-generic", "web", "web")
				rs1 := makeRS("dep-uid-exec-generic", "web-rs1", "web", "1")
				rs2 := makeRS("dep-uid-exec-generic", "web-rs2", "web", "2")
				kube := k8sfake.NewSimpleClientset(dep, rs1, rs2)
				kube.PrependReactor("patch", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, errors.New("custom patch error message")
				})
				return kube, `{"namespace":"default","kind":"Deployment","name":"web"}`
			},
			wantSummary: "custom patch error message",
			wantRetry:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kube, argsJSON := tc.setup(t)
			tool := k8stools.RolloutUndoTool{}
			args, failEnv := tool.Validate(json.RawMessage(argsJSON))
			require.Nil(t, failEnv)

			env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
			require.NoError(t, err)
			require.Equal(t, tools.OutcomeError, env.Outcome)
			require.Contains(t, env.Summary, tc.wantSummary)
			require.Equal(t, tc.wantRetry, env.Retryable)
			if !tc.wantRetry {
				require.Equal(t, env.Summary, env.Error)
			}
		})
	}
}

func TestRolloutUndo_Deployment_PatchTransientError(t *testing.T) {
	dep := makeDeployment("dep-uid-patch-transient", "web", "web")
	rs1 := makeRS("dep-uid-patch-transient", "web-rs1", "web", "1")
	rs2 := makeRS("dep-uid-patch-transient", "web-rs2", "web", "2")

	kube := k8sfake.NewSimpleClientset(dep, rs1, rs2)
	kube.PrependReactor("patch", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewServerTimeout(
			schema.GroupResource{Group: "apps", Resource: "deployments"}, "web", 5,
		)
	})

	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Equal(t, "transient error", env.Summary)
	require.True(t, env.Retryable)
}

func TestRolloutUndo_Deployment_PatchGenericError(t *testing.T) {
	dep := makeDeployment("dep-uid-patch-generic", "web", "web")
	rs1 := makeRS("dep-uid-patch-generic", "web-rs1", "web", "1")
	rs2 := makeRS("dep-uid-patch-generic", "web-rs2", "web", "2")

	kube := k8sfake.NewSimpleClientset(dep, rs1, rs2)
	kube.PrependReactor("patch", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("custom patch error message")
	})

	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.False(t, env.Retryable)
	require.Equal(t, "custom patch error message", env.Summary)
	require.Equal(t, env.Summary, env.Error)
}

func TestRolloutUndo_DaemonSet_PatchTransientError(t *testing.T) {
	uid := k8stypes.UID("ds-uid-patch-transient")
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: uid},
		Spec:       appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "agent"}}},
	}
	cr1 := makeCR(uid, "agent-cr1", 1, crData(t, corev1.PodTemplateSpec{}))
	cr1.Labels = map[string]string{"app": "agent"}
	cr2 := makeCR(uid, "agent-cr2", 2, crData(t, corev1.PodTemplateSpec{}))
	cr2.Labels = map[string]string{"app": "agent"}

	kube := k8sfake.NewSimpleClientset(ds, cr1, cr2)
	kube.PrependReactor("patch", "daemonsets", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewServerTimeout(
			schema.GroupResource{Group: "apps", Resource: "daemonsets"}, "agent", 5,
		)
	})

	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"DaemonSet","name":"agent"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Equal(t, "transient error", env.Summary)
	require.True(t, env.Retryable)
}
