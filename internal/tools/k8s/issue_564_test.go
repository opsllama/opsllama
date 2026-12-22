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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/opsllama/opsllama/internal/tools"
	k8stools "github.com/opsllama/opsllama/internal/tools/k8s"
)

func makeNodeMetric(name, cpu, mem string) metricsv1beta1.NodeMetrics {
	return metricsv1beta1.NodeMetrics{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Usage: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(cpu),
			corev1.ResourceMemory: resource.MustParse(mem),
		},
	}
}

func makePodMetric(ns, name, container, cpu, mem string) metricsv1beta1.PodMetrics {
	return metricsv1beta1.PodMetrics{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Containers: []metricsv1beta1.ContainerMetrics{
			{
				Name: container,
				Usage: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse(cpu),
					corev1.ResourceMemory: resource.MustParse(mem),
				},
			},
		},
	}
}

func makeWarningEvent(ns, name, reason string) corev1.Event {
	return corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Namespace: ns, Name: name},
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "app"},
		Type:           "Warning",
		Reason:         reason,
		Message:        "something failed",
		Count:          1,
	}
}

// ─── TopNodesTool ────────────────────────────────────────────────────────────

func TestTopNodes_PaginatedExactLimit(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	calls := 0
	mfake.PrependReactor("list", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		require.Equal(t, int64(3), la.ListOptions.Limit)
		if calls == 1 {
			require.Empty(t, la.ListOptions.Continue)
			return true, &metricsv1beta1.NodeMetricsList{
				ListMeta: metav1.ListMeta{Continue: "token-2"},
				Items: []metricsv1beta1.NodeMetrics{
					makeNodeMetric("node-1", "500m", "256Mi"),
					makeNodeMetric("node-2", "1000m", "512Mi"),
				},
			}, nil
		}
		require.Equal(t, "token-2", la.ListOptions.Continue)
		return true, &metricsv1beta1.NodeMetricsList{
			Items: []metricsv1beta1.NodeMetrics{
				makeNodeMetric("node-3", "250m", "128Mi"),
			},
		}, nil
	})

	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)
	deps.Limits.MaxItems = 3

	tool := k8stools.TopNodesTool{}
	args, failEnv := tool.Validate([]byte(`{}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.False(t, env.Truncated)
	require.Equal(t, "3 node metric(s)", env.Summary)
	require.Equal(t, 2, calls)

	var entries []struct {
		Node      string `json:"node"`
		CPUCores  string `json:"cpu_cores"`
		MemoryMiB int64  `json:"memory_mib"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 3)
	require.Equal(t, "node-1", entries[0].Node)
	require.Equal(t, "0.500", entries[0].CPUCores)
	require.Equal(t, int64(256), entries[0].MemoryMiB)
	require.Equal(t, "node-2", entries[1].Node)
	require.Equal(t, "node-3", entries[2].Node)
}

func TestTopNodes_ContinueAfterLimitSetsTruncated(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	calls := 0
	mfake.PrependReactor("list", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		if calls == 1 {
			require.Equal(t, int64(2), la.ListOptions.Limit)
			return true, &metricsv1beta1.NodeMetricsList{
				ListMeta: metav1.ListMeta{Continue: "more-nodes"},
				Items: []metricsv1beta1.NodeMetrics{
					makeNodeMetric("node-1", "100m", "64Mi"),
					makeNodeMetric("node-2", "200m", "128Mi"),
				},
			}, nil
		}
		t.Fatal("should not fetch another page after limit is reached")
		return true, nil, nil
	})

	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)
	deps.Limits.MaxItems = 2

	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Equal(t, "2 node metric(s) (truncated)", env.Summary)
	require.Equal(t, 1, calls)
}

func TestTopNodes_ServerIgnoresLimitSetsTruncated(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	mfake.PrependReactor("list", "nodes", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, &metricsv1beta1.NodeMetricsList{
			Items: []metricsv1beta1.NodeMetrics{
				makeNodeMetric("node-1", "100m", "64Mi"),
				makeNodeMetric("node-2", "200m", "128Mi"),
				makeNodeMetric("node-3", "300m", "256Mi"),
			},
		}, nil
	})

	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)
	deps.Limits.MaxItems = 2

	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Equal(t, "2 node metric(s) (truncated)", env.Summary)

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 2)
}

func TestTopNodes_PageSizeCapped(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	var seenLimit int64
	mfake.PrependReactor("list", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		seenLimit = action.(k8stesting.ListActionImpl).ListOptions.Limit
		return true, &metricsv1beta1.NodeMetricsList{}, nil
	})

	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)
	deps.Limits.MaxItems = 600

	tool := k8stools.TopNodesTool{}
	args, _ := tool.Validate([]byte(`{}`))
	_, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, int64(500), seenLimit)
}

// ─── TopPodsTool ─────────────────────────────────────────────────────────────

func TestTopPods_PaginatedExactLimit(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	calls := 0
	mfake.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		require.Equal(t, int64(3), la.ListOptions.Limit)
		if calls == 1 {
			require.Empty(t, la.ListOptions.Continue)
			return true, &metricsv1beta1.PodMetricsList{
				ListMeta: metav1.ListMeta{Continue: "pod-page-2"},
				Items: []metricsv1beta1.PodMetrics{
					makePodMetric("default", "pod-1", "app", "250m", "128Mi"),
					makePodMetric("default", "pod-2", "app", "500m", "256Mi"),
				},
			}, nil
		}
		require.Equal(t, "pod-page-2", la.ListOptions.Continue)
		return true, &metricsv1beta1.PodMetricsList{
			Items: []metricsv1beta1.PodMetrics{
				makePodMetric("default", "pod-3", "sidecar", "100m", "64Mi"),
			},
		}, nil
	})

	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)

	tool := k8stools.TopPodsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","limit":3}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.False(t, env.Truncated)
	require.Equal(t, `3 pod metric(s) in namespace "default"`, env.Summary)
	require.Equal(t, 2, calls)

	var entries []struct {
		Pod        string `json:"pod"`
		Containers []struct {
			Name      string `json:"name"`
			CPUCores  string `json:"cpu_cores"`
			MemoryMiB int64  `json:"memory_mib"`
		} `json:"containers"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 3)
	require.Equal(t, "pod-1", entries[0].Pod)
	require.Equal(t, "pod-2", entries[1].Pod)
	require.Equal(t, "pod-3", entries[2].Pod)
	require.Len(t, entries[0].Containers, 1)
	require.Equal(t, "app", entries[0].Containers[0].Name)
	require.Equal(t, "0.250", entries[0].Containers[0].CPUCores)
	require.Equal(t, int64(128), entries[0].Containers[0].MemoryMiB)
}

func TestTopPods_ContinueAfterLimitSetsTruncated(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	calls := 0
	mfake.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		if calls == 1 {
			require.Equal(t, int64(2), la.ListOptions.Limit)
			return true, &metricsv1beta1.PodMetricsList{
				ListMeta: metav1.ListMeta{Continue: "more-pods"},
				Items: []metricsv1beta1.PodMetrics{
					makePodMetric("default", "pod-1", "app", "100m", "64Mi"),
					makePodMetric("default", "pod-2", "app", "200m", "128Mi"),
				},
			}, nil
		}
		t.Fatal("should not fetch another page after limit is reached")
		return true, nil, nil
	})

	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)

	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":2}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Equal(t, `2 pod metric(s) in namespace "default" (truncated)`, env.Summary)
	require.Equal(t, 1, calls)
}

func TestTopPods_ServerIgnoresLimitSetsTruncated(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	mfake.PrependReactor("list", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, &metricsv1beta1.PodMetricsList{
			Items: []metricsv1beta1.PodMetrics{
				makePodMetric("default", "pod-1", "app", "100m", "64Mi"),
				makePodMetric("default", "pod-2", "app", "200m", "128Mi"),
				makePodMetric("default", "pod-3", "app", "300m", "256Mi"),
			},
		}, nil
	})

	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)

	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":2}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Equal(t, `2 pod metric(s) in namespace "default" (truncated)`, env.Summary)

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 2)
}

func TestTopPods_ZeroLimitSkipsList(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	mfake.PrependReactor("list", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		t.Fatal("should not call list when limit <= 0")
		return true, nil, nil
	})

	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)

	tool := k8stools.TopPodsTool{}
	env, err := tool.Execute(context.Background(), k8stools.TopPodsArgs{Namespace: "default", Limit: 0}, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.False(t, env.Truncated)
	require.Equal(t, `0 pod metric(s) in namespace "default"`, env.Summary)
}

func TestTopPods_PaginatedError(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	mfake := metricsfake.NewSimpleClientset()
	calls := 0
	mfake.PrependReactor("list", "pods", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		if calls == 1 {
			return true, &metricsv1beta1.PodMetricsList{
				ListMeta: metav1.ListMeta{Continue: "pod-page-2"},
				Items:    []metricsv1beta1.PodMetrics{makePodMetric("default", "pod-1", "app", "100m", "64Mi")},
			}, nil
		}
		return true, nil, errors.New("metrics server unavailable")
	})

	deps := makeFullDeps(kube)
	deps.Metrics = mfake
	deps.State = toolStateWithMetrics(true)

	tool := k8stools.TopPodsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":5}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Equal(t, 2, calls)
}

// ─── ListWarningEventsTool ───────────────────────────────────────────────────

func TestListWarningEvents_PaginatedExactLimit(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "events", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		require.Equal(t, "type=Warning", la.ListOptions.FieldSelector)
		require.Equal(t, int64(3), la.ListOptions.Limit)
		if calls == 1 {
			require.Empty(t, la.ListOptions.Continue)
			return true, &corev1.EventList{
				ListMeta: metav1.ListMeta{Continue: "ev-page-2"},
				Items: []corev1.Event{
					makeWarningEvent("default", "ev-1", "BackOff"),
					makeWarningEvent("default", "ev-2", "OOMKilling"),
				},
			}, nil
		}
		require.Equal(t, "ev-page-2", la.ListOptions.Continue)
		return true, &corev1.EventList{
			Items: []corev1.Event{
				makeWarningEvent("default", "ev-3", "FailedMount"),
			},
		}, nil
	})

	tool := k8stools.ListWarningEventsTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"default","limit":3}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeFullDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.False(t, env.Truncated)
	require.Equal(t, `3 warning event(s) in namespace "default"`, env.Summary)
	require.Equal(t, 2, calls)

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 3)
	require.Equal(t, "BackOff", entries[0]["reason"])
	require.Equal(t, "OOMKilling", entries[1]["reason"])
	require.Equal(t, "FailedMount", entries[2]["reason"])
}

func TestListWarningEvents_ContinueAfterLimitSetsTruncated(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "events", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		require.Equal(t, "type=Warning", la.ListOptions.FieldSelector)
		if calls == 1 {
			require.Equal(t, int64(2), la.ListOptions.Limit)
			return true, &corev1.EventList{
				ListMeta: metav1.ListMeta{Continue: "more-events"},
				Items: []corev1.Event{
					makeWarningEvent("default", "ev-1", "BackOff"),
					makeWarningEvent("default", "ev-2", "OOMKilling"),
				},
			}, nil
		}
		t.Fatal("should not fetch another page after limit is reached")
		return true, nil, nil
	})

	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":2}`))
	env, err := tool.Execute(context.Background(), args, makeFullDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Equal(t, `2 warning event(s) in namespace "default" (truncated)`, env.Summary)
	require.Equal(t, 1, calls)
}

func TestListWarningEvents_ServerIgnoresLimitSetsTruncated(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	kube.PrependReactor("list", "events", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, &corev1.EventList{
			Items: []corev1.Event{
				makeWarningEvent("default", "ev-1", "BackOff"),
				makeWarningEvent("default", "ev-2", "OOMKilling"),
				makeWarningEvent("default", "ev-3", "FailedMount"),
			},
		}, nil
	})

	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":2}`))
	env, err := tool.Execute(context.Background(), args, makeFullDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Equal(t, `2 warning event(s) in namespace "default" (truncated)`, env.Summary)

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 2)
}

func TestListWarningEvents_PaginatedSecondPageOverflow(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "events", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la := action.(k8stesting.ListActionImpl)
		calls++
		if calls == 1 {
			return true, &corev1.EventList{
				ListMeta: metav1.ListMeta{Continue: "ev-page-2"},
				Items: []corev1.Event{
					makeWarningEvent("default", "ev-1", "BackOff"),
				},
			}, nil
		}
		require.Equal(t, "ev-page-2", la.ListOptions.Continue)
		return true, &corev1.EventList{
			Items: []corev1.Event{
				makeWarningEvent("default", "ev-2", "OOMKilling"),
				makeWarningEvent("default", "ev-3", "FailedMount"),
			},
		}, nil
	})

	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":2}`))
	env, err := tool.Execute(context.Background(), args, makeFullDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Equal(t, `2 warning event(s) in namespace "default" (truncated)`, env.Summary)
	require.Equal(t, 2, calls)

	var entries []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &entries))
	require.Len(t, entries, 2)
	require.Equal(t, "BackOff", entries[0]["reason"])
	require.Equal(t, "OOMKilling", entries[1]["reason"])
}

func TestListWarningEvents_PageSizeCapped(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	var seenLimit int64
	kube.PrependReactor("list", "events", func(action k8stesting.Action) (bool, runtime.Object, error) {
		seenLimit = action.(k8stesting.ListActionImpl).ListOptions.Limit
		return true, &corev1.EventList{}, nil
	})

	tool := k8stools.ListWarningEventsTool{}
	// Bypass Validate (which clamps to 200) to verify per-page capping in Execute.
	_, err := tool.Execute(context.Background(), k8stools.ListWarningEventsArgs{Namespace: "default", Limit: 600}, makeFullDeps(kube))
	require.NoError(t, err)
	require.Equal(t, int64(500), seenLimit)
}

func TestListWarningEvents_PaginatedError(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	calls := 0
	kube.PrependReactor("list", "events", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		if calls == 1 {
			return true, &corev1.EventList{
				ListMeta: metav1.ListMeta{Continue: "ev-page-2"},
				Items:    []corev1.Event{makeWarningEvent("default", "ev-1", "BackOff")},
			}, nil
		}
		return true, nil, errors.New("api server unavailable")
	})

	tool := k8stools.ListWarningEventsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","limit":5}`))
	env, err := tool.Execute(context.Background(), args, makeFullDeps(kube))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, env.Outcome)
	require.Equal(t, 2, calls)
}
