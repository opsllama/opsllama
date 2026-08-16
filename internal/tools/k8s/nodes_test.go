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
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

func makeReadyNode(name string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{
				{Type: corev1.NodeReady, Status: corev1.ConditionTrue, Reason: "KubeletReady"},
				{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionFalse},
				{Type: corev1.NodeDiskPressure, Status: corev1.ConditionFalse},
			},
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("3800m"),
				corev1.ResourceMemory: resource.MustParse("7Gi"),
			},
			NodeInfo: corev1.NodeSystemInfo{
				KubeletVersion: "v1.29.0",
				OSImage:        "Ubuntu 22.04",
				Architecture:   "amd64",
				KernelVersion:  "5.15.0-generic",
			},
		},
	}
}

func makePressureNode(name string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{
				{Type: corev1.NodeReady, Status: corev1.ConditionFalse, Reason: "KubeletNotReady", Message: "node is under memory pressure"},
				{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionTrue, Reason: "MemoryThresholdExceeded", Message: "memory usage above threshold"},
			},
			NodeInfo: corev1.NodeSystemInfo{KubeletVersion: "v1.29.0"},
		},
	}
}

func makeDepsTiny(kube *fake.Clientset) tools.Deps {
	d := makeDeps(kube)
	d.Limits.MaxToolBytes = 10
	return d
}

func parseFieldSelector(sel string) map[string]string {
	m := make(map[string]string)
	for _, part := range strings.Split(sel, ",") {
		if k, v, ok := strings.Cut(part, "="); ok {
			m[k] = v
		}
	}
	return m
}

// filterEventsByFieldSelector simulates server-side field filtering for the
// core/v1 Events list, which the fake client does not enforce.
func filterEventsByFieldSelector(action k8stesting.Action, all []*corev1.Event) (bool, runtime.Object, error) {
	la := action.(k8stesting.ListAction)
	fields := parseFieldSelector(la.GetListRestrictions().Fields.String())
	var items []corev1.Event
	for _, ev := range all {
		if wantKind, ok := fields["involvedObject.kind"]; ok && ev.InvolvedObject.Kind != wantKind {
			continue
		}
		if wantName, ok := fields["involvedObject.name"]; ok && ev.InvolvedObject.Name != wantName {
			continue
		}
		if wantType, ok := fields["type"]; ok && ev.Type != wantType {
			continue
		}
		items = append(items, *ev)
	}
	return true, &corev1.EventList{Items: items}, nil
}

// ─── k8s_list_nodes ──────────────────────────────────────────────────────────

func TestListNodes_Empty(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.ListNodesTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 node(s)")
}

func TestListNodes_ReadyNode(t *testing.T) {
	kube := fake.NewSimpleClientset(makeReadyNode("node-1"))
	tool := k8stools.ListNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 node(s)")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	require.Equal(t, "node-1", entries[0]["name"])
	require.Equal(t, true, entries[0]["ready"])
	require.Equal(t, "v1.29.0", entries[0]["kubelet_version"])
}

func TestListNodes_PressureNode(t *testing.T) {
	kube := fake.NewSimpleClientset(makePressureNode("node-bad"))
	tool := k8stools.ListNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	require.Equal(t, false, entries[0]["ready"])

	conds := entries[0]["conditions"].([]any)
	var memPressure map[string]any
	for _, c := range conds {
		cm := c.(map[string]any)
		if cm["type"] == "MemoryPressure" {
			memPressure = cm
		}
	}
	require.NotNil(t, memPressure, "MemoryPressure condition should be present")
	require.Equal(t, "True", memPressure["status"])
}

func TestListNodes_NodeWithTaints(t *testing.T) {
	node := makeReadyNode("node-1")
	node.Spec.Taints = []corev1.Taint{
		{Key: "node-role.kubernetes.io/control-plane", Effect: corev1.TaintEffectNoSchedule},
	}
	kube := fake.NewSimpleClientset(node)
	tool := k8stools.ListNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	taints := entries[0]["taints"].([]any)
	require.Len(t, taints, 1)
	taint := taints[0].(map[string]any)
	require.Equal(t, "node-role.kubernetes.io/control-plane", taint["key"])
	require.Equal(t, "NoSchedule", taint["effect"])
}

func TestListNodes_Validate_NoArgs(t *testing.T) {
	tool := k8stools.ListNodesTool{}
	_, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
}

func TestListNodes_Validate_InvalidJSON(t *testing.T) {
	tool := k8stools.ListNodesTool{}
	_, failEnv := tool.Validate([]byte(`not json`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestListNodes_Execute_KubeError(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("list", "nodes", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("server error")
	})
	tool := k8stools.ListNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestListNodes_Execute_Truncated(t *testing.T) {
	kube := fake.NewSimpleClientset(makeReadyNode("node-1"), makeReadyNode("node-2"))
	tool := k8stools.ListNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, makeDepsTiny(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "(truncated)")
}

func TestListNodes_Execute_AllNodesCollected(t *testing.T) {
	kube := fake.NewSimpleClientset(makeReadyNode("node-1"), makeReadyNode("node-2"), makeReadyNode("node-3"))
	tool := k8stools.ListNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "3 node(s)")
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 3)
}

func TestListNodes_Execute_Paginated(t *testing.T) {
	kube := fake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		if calls == 1 {
			require.Empty(t, la.ListOptions.Continue)
			require.Equal(t, int64(100), la.ListOptions.Limit)
			return true, &corev1.NodeList{
				ListMeta: metav1.ListMeta{Continue: "token-page-2"},
				Items:    []corev1.Node{*makeReadyNode("node-1"), *makeReadyNode("node-2")},
			}, nil
		}
		require.Equal(t, "token-page-2", la.ListOptions.Continue)
		require.Equal(t, int64(100), la.ListOptions.Limit)
		return true, &corev1.NodeList{
			Items: []corev1.Node{*makeReadyNode("node-3")},
		}, nil
	})

	tool := k8stools.ListNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "3 node(s)")
	require.Equal(t, 2, calls)

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 3)
	require.Equal(t, "node-1", entries[0]["name"])
	require.Equal(t, "node-2", entries[1]["name"])
	require.Equal(t, "node-3", entries[2]["name"])
}

// ─── k8s_describe_node ───────────────────────────────────────────────────────

func TestDescribeNode_MaxOutputHint(t *testing.T) {
	require.Equal(t, tools.OutputHintCategoryTruncated, k8stools.DescribeNodeTool{}.MaxOutputHint())
}

func TestDescribeNode_Found(t *testing.T) {
	kube := fake.NewSimpleClientset(makeReadyNode("node-1"))
	tool := k8stools.DescribeNodeTool{}
	args, failEnv := tool.Validate([]byte(`{"name":"node-1"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "node-1")
	require.Contains(t, env.Summary, "ready=true")

	var detail map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &detail))
	require.Equal(t, "node-1", detail["name"])
	require.Equal(t, true, detail["ready"])
	require.Equal(t, "v1.29.0", detail["kubelet_version"])
	require.Equal(t, "Ubuntu 22.04", detail["os_image"])
	require.Equal(t, "amd64", detail["architecture"])
	require.Equal(t, "5.15.0-generic", detail["kernel_version"])
}

func TestDescribeNode_NotFound(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.DescribeNodeTool{}
	args, _ := tool.Validate([]byte(`{"name":"ghost-node"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestDescribeNode_Execute_Truncated(t *testing.T) {
	kube := fake.NewSimpleClientset(makeReadyNode("node-1"))
	tool := k8stools.DescribeNodeTool{}
	args, _ := tool.Validate([]byte(`{"name":"node-1"}`))
	env, err := tool.Execute(context.Background(), args, makeDepsTiny(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "(truncated)")
}

func TestDescribeNode_Validate_MissingName(t *testing.T) {
	tool := k8stools.DescribeNodeTool{}
	_, failEnv := tool.Validate([]byte(`{}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestDescribeNode_Validate_InvalidName(t *testing.T) {
	tool := k8stools.DescribeNodeTool{}
	_, failEnv := tool.Validate([]byte(`{"name":"INVALID_NODE!"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestDescribeNode_Validate_InvalidJSON(t *testing.T) {
	tool := k8stools.DescribeNodeTool{}
	_, failEnv := tool.Validate([]byte(`not json`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

// ─── k8s_get_node_events ─────────────────────────────────────────────────────

func TestGetNodeEvents_Empty(t *testing.T) {
	kube := fake.NewSimpleClientset()
	tool := k8stools.GetNodeEventsTool{}
	args, failEnv := tool.Validate([]byte(`{"name":"node-1"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 warning event(s)")
	require.Contains(t, env.Summary, "node-1")
}

func TestGetNodeEvents_FiltersToMatchingNode(t *testing.T) {
	matchingWarning := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-warn-node1"},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "NodeNotReady",
		Message:        "node is not ready",
		Type:           "Warning",
		Count:          3,
	}
	normalEvent := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-normal-node1"},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "Starting",
		Message:        "kubelet started",
		Type:           "Normal",
		Count:          1,
	}
	otherNodeWarning := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-warn-node2"},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-2"},
		Reason:         "NodeNotReady",
		Message:        "other node not ready",
		Type:           "Warning",
		Count:          1,
	}
	podWarning := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-warn-pod-node1"},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "node-1"},
		Reason:         "Failed",
		Message:        "pod failed",
		Type:           "Warning",
		Count:          1,
	}
	all := []*corev1.Event{matchingWarning, normalEvent, otherNodeWarning, podWarning}
	kube := fake.NewSimpleClientset(matchingWarning, normalEvent, otherNodeWarning, podWarning)
	kube.PrependReactor("list", "events", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return filterEventsByFieldSelector(action, all)
	})

	tool := k8stools.GetNodeEventsTool{}
	args, _ := tool.Validate([]byte(`{"name":"node-1"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "1 warning event(s)")

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	require.Equal(t, "NodeNotReady", entries[0]["reason"])
}

func TestGetNodeEvents_Execute_KubeError(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("list", "events", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("server error")
	})
	tool := k8stools.GetNodeEventsTool{}
	args, _ := tool.Validate([]byte(`{"name":"node-1"}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestGetNodeEvents_Execute_Truncated(t *testing.T) {
	ev := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev1"},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "NodeNotReady",
		Message:        "node is not ready",
		Type:           "Warning",
		Count:          1,
	}
	kube := fake.NewSimpleClientset(ev)
	tool := k8stools.GetNodeEventsTool{}
	args, _ := tool.Validate([]byte(`{"name":"node-1"}`))
	env, err := tool.Execute(context.Background(), args, makeDepsTiny(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "(truncated)")
}

func TestGetNodeEvents_SortedNewestFirst(t *testing.T) {
	now := time.Now()
	older := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-old"},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "OlderReason",
		Type:           "Warning",
		LastTimestamp:  metav1.NewTime(now.Add(-2 * time.Hour)),
	}
	newer := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-new"},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "NewerReason",
		Type:           "Warning",
		LastTimestamp:  metav1.NewTime(now.Add(-1 * time.Hour)),
	}
	kube := fake.NewSimpleClientset(older, newer)
	tool := k8stools.GetNodeEventsTool{}
	args, _ := tool.Validate([]byte(`{"name":"node-1","limit":1}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 1)
	require.Equal(t, "NewerReason", entries[0]["reason"])
}

func TestGetNodeEvents_SortsByFallbackTimestamp(t *testing.T) {
	now := time.Now()
	// LastTimestamp set — should sort by it.
	withLast := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-last", CreationTimestamp: metav1.NewTime(now.Add(-5 * time.Hour))},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "HasLast",
		Type:           "Warning",
		LastTimestamp:  metav1.NewTime(now.Add(-1 * time.Hour)),
	}
	// LastTimestamp zero, FirstTimestamp set — falls back to FirstTimestamp.
	withFirst := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-first", CreationTimestamp: metav1.NewTime(now.Add(-6 * time.Hour))},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "HasFirst",
		Type:           "Warning",
		FirstTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)),
	}
	// Both zero — falls back to CreationTimestamp.
	withCreation := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-creation", CreationTimestamp: metav1.NewTime(now.Add(-3 * time.Hour))},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "HasCreation",
		Type:           "Warning",
	}
	kube := fake.NewSimpleClientset(withCreation, withFirst, withLast)
	tool := k8stools.GetNodeEventsTool{}
	args, _ := tool.Validate([]byte(`{"name":"node-1","limit":3}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 3)
	require.Equal(t, "HasLast", entries[0]["reason"])
	require.Equal(t, "HasFirst", entries[1]["reason"])
	require.Equal(t, "HasCreation", entries[2]["reason"])
}

func TestGetNodeEvents_Validate_MissingName(t *testing.T) {
	tool := k8stools.GetNodeEventsTool{}
	_, failEnv := tool.Validate([]byte(`{}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestGetNodeEvents_Validate_InvalidName(t *testing.T) {
	tool := k8stools.GetNodeEventsTool{}
	_, failEnv := tool.Validate([]byte(`{"name":"INVALID!"}`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestGetNodeEvents_Validate_InvalidJSON(t *testing.T) {
	tool := k8stools.GetNodeEventsTool{}
	_, failEnv := tool.Validate([]byte(`not json`))
	require.NotNil(t, failEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestGetNodeEvents_Validate_DefaultLimit(t *testing.T) {
	tool := k8stools.GetNodeEventsTool{}
	args, failEnv := tool.Validate([]byte(`{"name":"node-1"}`))
	require.Nil(t, failEnv)
	require.Equal(t, 30, args.(k8stools.GetNodeEventsArgs).Limit)
}

func TestGetNodeEvents_Validate_OverLimitClamped(t *testing.T) {
	tool := k8stools.GetNodeEventsTool{}
	args, failEnv := tool.Validate([]byte(`{"name":"node-1","limit":999}`))
	require.Nil(t, failEnv)
	require.Equal(t, 200, args.(k8stools.GetNodeEventsArgs).Limit)
}

func TestGetNodeEvents_Execute_Paginated(t *testing.T) {
	kube := fake.NewSimpleClientset()
	now := time.Now()

	// Create mixed-timestamp events to verify cross-page sorting.
	// Page 1:
	//   Event A: 1 hour ago (newest)
	//   Event C: 3 hours ago
	// Page 2:
	//   Event B: 2 hours ago
	//   Event D: 4 hours ago (oldest)
	evA := corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-a"},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "ReasonA",
		Type:           "Warning",
		LastTimestamp:  metav1.NewTime(now.Add(-1 * time.Hour)),
	}
	evC := corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-c"},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "ReasonC",
		Type:           "Warning",
		LastTimestamp:  metav1.NewTime(now.Add(-3 * time.Hour)),
	}
	evB := corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-b"},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "ReasonB",
		Type:           "Warning",
		LastTimestamp:  metav1.NewTime(now.Add(-2 * time.Hour)),
	}
	evD := corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "ev-d"},
		InvolvedObject: corev1.ObjectReference{Kind: "Node", Name: "node-1"},
		Reason:         "ReasonD",
		Type:           "Warning",
		LastTimestamp:  metav1.NewTime(now.Add(-4 * time.Hour)),
	}

	calls := 0
	kube.PrependReactor("list", "events", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++

		// Verify Limit is passed as nodeEventFetchCap (500)
		require.Equal(t, int64(500), la.ListOptions.Limit)

		switch {
		case calls == 1:
			require.Empty(t, la.ListOptions.Continue)
			return true, &corev1.EventList{
				ListMeta: metav1.ListMeta{Continue: "token-page-2"},
				Items:    []corev1.Event{evA, evC},
			}, nil
		case calls < 10:
			// Intermediate pages return empty to keep test fast but simulate continue loop
			require.Equal(t, fmt.Sprintf("token-page-%d", calls), la.ListOptions.Continue)
			return true, &corev1.EventList{
				ListMeta: metav1.ListMeta{Continue: fmt.Sprintf("token-page-%d", calls+1)},
				Items:    []corev1.Event{},
			}, nil
		case calls == 10:
			// 10th call: return evB and evD, and still return a Continue token to hit pageCapped limit
			require.Equal(t, "token-page-10", la.ListOptions.Continue)
			return true, &corev1.EventList{
				ListMeta: metav1.ListMeta{Continue: "token-page-11"},
				Items:    []corev1.Event{evB, evD},
			}, nil
		}

		t.Fatalf("Reactor called more than 10 times: %d", calls)
		return true, nil, nil
	})

	tool := k8stools.GetNodeEventsTool{}
	// Ask for limit of 4 so we get A, B, C, D in order
	args, _ := tool.Validate([]byte(`{"name":"node-1","limit":4}`))
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	// Assert pageCapped causes summary to contain "fetch limit reached"
	require.Contains(t, env.Summary, "4 warning event(s) for node node-1")
	require.Contains(t, env.Summary, "(fetch limit reached)")

	// Assert Truncated is true due to pageCapped
	require.True(t, env.Truncated)
	require.Equal(t, 10, calls)

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 4)

	// Verify chronological sorting across pages worked: evA (1h), evB (2h), evC (3h), evD (4h)
	require.Equal(t, "ReasonA", entries[0]["reason"])
	require.Equal(t, "ReasonB", entries[1]["reason"])
	require.Equal(t, "ReasonC", entries[2]["reason"])
	require.Equal(t, "ReasonD", entries[3]["reason"])
}
