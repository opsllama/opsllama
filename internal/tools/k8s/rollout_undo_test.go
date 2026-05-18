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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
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

	"github.com/devops-thiago/opsllama/internal/testutil"
	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

func makeUndoDeps(kube *k8sfake.Clientset) tools.Deps {
	logger, _ := testutil.NewCaptureLogger()
	return tools.Deps{
		Kube:    kube,
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "test-cluster", Namespace: "default"},
		Limits:  tools.Limits{MaxToolBytes: 64 * 1024, MaxLogBytes: 64 * 1024, MaxItems: 50},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{},
		Logger:  logger,
	}
}

func makeUndoDepsWithAudit(kube *k8sfake.Clientset, auditSink *testutil.CaptureAudit) tools.Deps {
	deps := makeUndoDeps(kube)
	deps.Audit = auditSink
	deps.RunID = "run-undo-xyz"
	return deps
}

func crData(t *testing.T, template corev1.PodTemplateSpec) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"spec": map[string]any{"template": template},
	})
	require.NoError(t, err)
	return data
}

// --- Validate tests ---

func TestRolloutUndo_Validate_InvalidJSON(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`not json`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestRolloutUndo_Validate_BadNamespace(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"UPPER","kind":"Deployment","name":"web"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestRolloutUndo_Validate_BadName(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"UPPER_INVALID"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestRolloutUndo_Validate_InvalidKind(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"CronJob","name":"x"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestRolloutUndo_Validate_MissingName(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestRolloutUndo_Validate_NegativeRevision(t *testing.T) {
	tool := k8stools.RolloutUndoTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web","revision":-1}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

// --- Execute context cancellation ---

func TestRolloutUndo_Execute_ContextCanceled(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	kube.PrependReactor("get", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})

	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))

	_, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	assert.ErrorIs(t, err, context.Canceled)
}

// --- Deployment tests ---

func TestRolloutUndo_Deployment_Success(t *testing.T) {
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", UID: "dep-uid-1"},
	}
	rs1 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "web-old",
			Namespace:       "default",
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": "1"},
			OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-1"}},
		},
		Spec: appsv1.ReplicaSetSpec{Template: corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.20"}}},
		}},
	}
	rs2 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "web-new",
			Namespace:       "default",
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": "2"},
			OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-1"}},
		},
		Spec: appsv1.ReplicaSetSpec{Template: corev1.PodTemplateSpec{
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1.21"}}},
		}},
	}

	kube := k8sfake.NewSimpleClientset(dep, rs1, rs2)
	tool := k8stools.RolloutUndoTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "revision 1")
}

func TestRolloutUndo_Deployment_WithSelector(t *testing.T) {
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", UID: "dep-uid-sel"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
		},
	}
	rs1 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "web-rs1",
			Namespace:       "default",
			Labels:          map[string]string{"app": "web"},
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": "1"},
			OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-sel"}},
		},
	}
	rs2 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "web-rs2",
			Namespace:       "default",
			Labels:          map[string]string{"app": "web"},
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": "2"},
			OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-sel"}},
		},
	}

	kube := k8sfake.NewSimpleClientset(dep, rs1, rs2)
	tool := k8stools.RolloutUndoTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "revision 1")
}

func TestRolloutUndo_Deployment_SpecificRevision(t *testing.T) {
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default", UID: "dep-uid-2"},
	}
	rs1 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "api-rs1",
			Namespace:       "default",
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": "1"},
			OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-2"}},
		},
	}
	rs3 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "api-rs3",
			Namespace:       "default",
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": "3"},
			OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-2"}},
		},
	}

	kube := k8sfake.NewSimpleClientset(dep, rs1, rs3)
	tool := k8stools.RolloutUndoTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api","revision":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "revision 1")
}

func TestRolloutUndo_Deployment_SpecificRevisionNotFound(t *testing.T) {
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "default", UID: "dep-uid-rev-miss"},
	}
	rs1 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "api-rs1",
			Namespace:       "default",
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": "1"},
			OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-rev-miss"}},
		},
	}

	kube := k8sfake.NewSimpleClientset(dep, rs1)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api","revision":5}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "revision 5 not found")
}

func TestRolloutUndo_Deployment_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"missing"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestRolloutUndo_Deployment_NoHistory(t *testing.T) {
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", UID: "dep-uid-3"},
	}
	rs := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "web-only",
			Namespace:       "default",
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": "1"},
			OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-3"}},
		},
	}

	kube := k8sfake.NewSimpleClientset(dep, rs)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "no previous revision")
}

func TestRolloutUndo_Deployment_RBACDenied(t *testing.T) {
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", UID: "dep-uid-4"},
	}
	rs1 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "web-rs1",
			Namespace:       "default",
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": "1"},
			OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-4"}},
		},
	}
	rs2 := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "web-rs2",
			Namespace:       "default",
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": "2"},
			OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-4"}},
		},
	}

	kube := k8sfake.NewSimpleClientset(dep, rs1, rs2)
	kube.PrependReactor("patch", "deployments", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(
			schema.GroupResource{Group: "apps", Resource: "deployments"}, "web", fmt.Errorf("access denied"))
	})

	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"web"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
}

// --- ControllerRevision-based tests (DaemonSet + StatefulSet) ---

func TestRolloutUndo_ControllerRevision_Success(t *testing.T) {
	prevTemplate := corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "app:v1"}}},
	}
	uid := k8stypes.UID("wl-uid-1")

	tests := []struct {
		name        string
		workload    runtime.Object
		validateArg string
	}{
		{
			name: "StatefulSet",
			workload: &appsv1.StatefulSet{
				ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default", UID: uid},
			},
			validateArg: `{"namespace":"default","kind":"StatefulSet","name":"db"}`,
		},
		{
			name: "DaemonSet",
			workload: &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: uid},
			},
			validateArg: `{"namespace":"default","kind":"DaemonSet","name":"agent"}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cr1 := &appsv1.ControllerRevision{
				ObjectMeta: metav1.ObjectMeta{
					Name:            "wl-cr1",
					Namespace:       "default",
					OwnerReferences: []metav1.OwnerReference{{UID: uid}},
				},
				Revision: 1,
				Data:     runtime.RawExtension{Raw: crData(t, prevTemplate)},
			}
			cr2 := &appsv1.ControllerRevision{
				ObjectMeta: metav1.ObjectMeta{
					Name:            "wl-cr2",
					Namespace:       "default",
					OwnerReferences: []metav1.OwnerReference{{UID: uid}},
				},
				Revision: 2,
				Data:     runtime.RawExtension{Raw: crData(t, corev1.PodTemplateSpec{})},
			}

			kube := k8sfake.NewSimpleClientset(tc.workload, cr1, cr2)
			tool := k8stools.RolloutUndoTool{}
			args, failEnv := tool.Validate(json.RawMessage(tc.validateArg))
			require.Nil(t, failEnv)

			env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
			require.NoError(t, err)
			assert.Equal(t, tools.OutcomeOK, env.Outcome)
			assert.Contains(t, env.Summary, "revision 1")
		})
	}
}

func TestRolloutUndo_ControllerRevision_WithSelector(t *testing.T) {
	uid := k8stypes.UID("ds-uid-selector")
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: uid},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "agent"}},
		},
	}
	prevTemplate := corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "agent", Image: "agent:v1"}}},
	}
	cr1 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "agent-cr1",
			Namespace:       "default",
			Labels:          map[string]string{"app": "agent"},
			OwnerReferences: []metav1.OwnerReference{{UID: uid}},
		},
		Revision: 1,
		Data:     runtime.RawExtension{Raw: crData(t, prevTemplate)},
	}
	cr2 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "agent-cr2",
			Namespace:       "default",
			Labels:          map[string]string{"app": "agent"},
			OwnerReferences: []metav1.OwnerReference{{UID: uid}},
		},
		Revision: 2,
		Data:     runtime.RawExtension{Raw: crData(t, corev1.PodTemplateSpec{})},
	}

	kube := k8sfake.NewSimpleClientset(ds, cr1, cr2)
	tool := k8stools.RolloutUndoTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"DaemonSet","name":"agent"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "revision 1")
}

func TestRolloutUndo_ControllerRevision_SpecificRevision(t *testing.T) {
	uid := k8stypes.UID("sts-uid-specrev")
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default", UID: uid},
	}
	prevTemplate := corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "db", Image: "postgres:13"}}},
	}
	cr1 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "db-cr1",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{UID: uid}},
		},
		Revision: 1,
		Data:     runtime.RawExtension{Raw: crData(t, prevTemplate)},
	}
	cr3 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "db-cr3",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{UID: uid}},
		},
		Revision: 3,
		Data:     runtime.RawExtension{Raw: crData(t, corev1.PodTemplateSpec{})},
	}

	kube := k8sfake.NewSimpleClientset(sts, cr1, cr3)
	tool := k8stools.RolloutUndoTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"StatefulSet","name":"db","revision":1}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "revision 1")
}

func TestRolloutUndo_ControllerRevision_NoHistory(t *testing.T) {
	uid := k8stypes.UID("ds-uid-nohist")
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: uid},
	}
	cr1 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "agent-cr1",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{UID: uid}},
		},
		Revision: 1,
		Data:     runtime.RawExtension{Raw: crData(t, corev1.PodTemplateSpec{})},
	}

	kube := k8sfake.NewSimpleClientset(ds, cr1)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"DaemonSet","name":"agent"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "no previous revision")
}

func TestRolloutUndo_ControllerRevision_SpecificRevisionNotFound(t *testing.T) {
	uid := k8stypes.UID("ds-uid-revmiss")
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: uid},
	}
	cr1 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "agent-cr1",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{UID: uid}},
		},
		Revision: 1,
		Data:     runtime.RawExtension{Raw: crData(t, corev1.PodTemplateSpec{})},
	}

	kube := k8sfake.NewSimpleClientset(ds, cr1)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"DaemonSet","name":"agent","revision":5}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "revision 5 not found")
}

func TestRolloutUndo_ControllerRevision_BadCRData(t *testing.T) {
	uid := k8stypes.UID("sts-uid-baddata")
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "default", UID: uid},
	}
	cr1 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "db-cr1",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{UID: uid}},
		},
		Revision: 1,
		Data:     runtime.RawExtension{Raw: []byte(`not json`)},
	}
	cr2 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "db-cr2",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{UID: uid}},
		},
		Revision: 2,
		Data:     runtime.RawExtension{Raw: crData(t, corev1.PodTemplateSpec{})},
	}

	kube := k8sfake.NewSimpleClientset(sts, cr1, cr2)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"StatefulSet","name":"db"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "failed to decode")
}

func TestRolloutUndo_ControllerRevision_EmptyTemplate(t *testing.T) {
	uid := k8stypes.UID("ds-uid-emptytpl")
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default", UID: uid},
	}
	emptyData, _ := json.Marshal(map[string]any{"spec": map[string]any{}})
	cr1 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "agent-cr1",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{UID: uid}},
		},
		Revision: 1,
		Data:     runtime.RawExtension{Raw: emptyData},
	}
	cr2 := &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "agent-cr2",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{UID: uid}},
		},
		Revision: 2,
		Data:     runtime.RawExtension{Raw: crData(t, corev1.PodTemplateSpec{})},
	}

	kube := k8sfake.NewSimpleClientset(ds, cr1, cr2)
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"DaemonSet","name":"agent"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "does not contain spec.template")
}

func TestRolloutUndo_StatefulSet_NotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	tool := k8stools.RolloutUndoTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"StatefulSet","name":"missing"}`))

	env, err := tool.Execute(context.Background(), args, makeUndoDeps(kube))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

// --- Audit tests ---

func TestRolloutUndo_AuditEmitted(t *testing.T) {
	auditSink := &testutil.CaptureAudit{}
	kube := k8sfake.NewSimpleClientset()
	deps := makeUndoDepsWithAudit(kube, auditSink)

	tool := k8stools.RolloutUndoTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)

	require.Len(t, auditSink.Events, 1)
	ev := auditSink.Events[0]
	assert.Equal(t, "k8s_rollout_undo", ev.Action)
	assert.Equal(t, "test-cluster", ev.Cluster)
	assert.Equal(t, "default", ev.Namespace)
	assert.Equal(t, "Deployment", ev.Kind)
	assert.Equal(t, "api", ev.Name)
	assert.NotEmpty(t, ev.PromptHash)
	assert.Equal(t, "run-undo-xyz", ev.RunID)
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
