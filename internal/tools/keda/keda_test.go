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

package keda_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/keda"
	"github.com/sony/gobreaker/v2"
)

var (
	testScaledObjectGVR = schema.GroupVersionResource{Group: "keda.sh", Version: "v1alpha1", Resource: "scaledobjects"}
	testScaledJobGVR    = schema.GroupVersionResource{Group: "keda.sh", Version: "v1alpha1", Resource: "scaledjobs"}
)

func makeUnstructured(obj map[string]any) runtime.Object {
	return &unstructured.Unstructured{Object: obj}
}

func serverNotFoundErr() error {
	return &k8serrors.StatusError{
		ErrStatus: metav1.Status{
			Status:  metav1.StatusFailure,
			Code:    http.StatusNotFound,
			Reason:  metav1.StatusReasonNotFound,
			Message: "the server could not find the requested resource",
		},
	}
}

func makeDynDeps(gvr schema.GroupVersionResource, listKind string, maxItems int, objs ...runtime.Object) tools.Deps {
	s := runtime.NewScheme()
	s.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: gvr.Group, Version: gvr.Version, Kind: listKind},
		&unstructured.UnstructuredList{},
	)
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(s,
		map[schema.GroupVersionResource]string{gvr: listKind},
		objs...,
	)
	return tools.Deps{
		Dynamic: dc,
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024, MaxItems: maxItems},
	}
}

func makeCRDAbsentDeps(gvr schema.GroupVersionResource, listKind, resource string) tools.Deps {
	s := runtime.NewScheme()
	s.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: gvr.Group, Version: gvr.Version, Kind: listKind},
		&unstructured.UnstructuredList{},
	)
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(s,
		map[schema.GroupVersionResource]string{gvr: listKind},
	)
	dc.PrependReactor("list", resource, func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, serverNotFoundErr()
	})
	return tools.Deps{Dynamic: dc, Limits: tools.Limits{MaxToolBytes: 1024 * 1024}}
}

func makeCRDAbsentGetDeps(gvr schema.GroupVersionResource, listKind, resource string) tools.Deps {
	deps := makeDynDeps(gvr, listKind, 100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("get", resource, func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, serverNotFoundErr()
	})
	return deps
}

func makeScaledObjectDeps(objs ...runtime.Object) tools.Deps {
	return makeDynDeps(testScaledObjectGVR, "ScaledObjectList", 100, objs...)
}

func makeScaledJobDeps(objs ...runtime.Object) tools.Deps {
	return makeDynDeps(testScaledJobGVR, "ScaledJobList", 100, objs...)
}

func makeCondition(typ, status, reason, message string) map[string]any {
	return map[string]any{
		"type":    typ,
		"status":  status,
		"reason":  reason,
		"message": message,
	}
}

func makeScaledObject(ns, name string, minReplicas, maxReplicas, currentReplicas, desiredReplicas int64, conditions []any) runtime.Object {
	obj := map[string]any{
		"apiVersion": "keda.sh/v1alpha1",
		"kind":       "ScaledObject",
		"metadata": map[string]any{
			"name":      name,
			"namespace": ns,
		},
		"spec": map[string]any{
			"minReplicaCount": minReplicas,
			"maxReplicaCount": maxReplicas,
		},
		"status": map[string]any{
			"currentReplicas": currentReplicas,
			"desiredReplicas": desiredReplicas,
		},
	}
	if conditions != nil {
		obj["status"].(map[string]any)["conditions"] = conditions
	}
	return makeUnstructured(obj)
}

// keda_list_scaledobjects tests

func TestListScaledObjects_Empty(t *testing.T) {
	deps := makeScaledObjectDeps()
	tool := keda.ListScaledObjectsTool{}
	args, env := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "0")
}

func TestListScaledObjects_HappyPath(t *testing.T) {
	conds := []any{
		makeCondition("Ready", "True", "ScalerReady", ""),
		makeCondition("Active", "True", "ScalerActive", ""),
	}
	deps := makeScaledObjectDeps(
		makeScaledObject("default", "app-so", 0, 10, 3, 5, conds),
	)

	tool := keda.ListScaledObjectsTool{}
	args, env := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "1")

	var items []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &items))
	require.Len(t, items, 1)
	assert.Equal(t, "app-so", items[0]["name"])
	assert.Equal(t, float64(10), items[0]["max_replicas"])
	assert.Equal(t, float64(3), items[0]["current_replicas"])
}

func TestListScaledObjects_AllNamespaces(t *testing.T) {
	deps := makeScaledObjectDeps(
		makeScaledObject("ns1", "so1", 0, 5, 1, 1, nil),
		makeScaledObject("ns2", "so2", 1, 10, 2, 3, nil),
	)

	tool := keda.ListScaledObjectsTool{}
	args, env := tool.Validate([]byte(`{}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "2")
}

func TestListScaledObjects_CRDAbsent(t *testing.T) {
	deps := makeCRDAbsentDeps(testScaledObjectGVR, "ScaledObjectList", "scaledobjects")

	tool := keda.ListScaledObjectsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
	assert.Contains(t, result.Summary, "KEDA ScaledObject CRD not installed")
}

// keda_list_scaledjobs tests

func TestListScaledJobs_Empty(t *testing.T) {
	deps := makeScaledJobDeps()
	tool := keda.ListScaledJobsTool{}
	args, env := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "0")
}

func TestListScaledJobs_HappyPath(t *testing.T) {
	conds := []any{makeCondition("Ready", "True", "ScalerReady", "OK")}
	sj := makeUnstructured(map[string]any{
		"apiVersion": "keda.sh/v1alpha1",
		"kind":       "ScaledJob",
		"metadata": map[string]any{
			"name":      "batch-job",
			"namespace": "default",
		},
		"spec": map[string]any{},
		"status": map[string]any{
			"lastActiveTime": "2026-01-01T00:00:00Z",
			"conditions":     conds,
		},
	})
	deps := makeScaledJobDeps(sj)

	tool := keda.ListScaledJobsTool{}
	args, env := tool.Validate([]byte(`{"namespace":"default"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "1")

	var items []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &items))
	require.Len(t, items, 1)
	assert.Equal(t, "batch-job", items[0]["name"])
	assert.Equal(t, "2026-01-01T00:00:00Z", items[0]["last_active_time"])
}

func TestListScaledJobs_CRDAbsent(t *testing.T) {
	deps := makeCRDAbsentDeps(testScaledJobGVR, "ScaledJobList", "scaledjobs")

	tool := keda.ListScaledJobsTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default"}`))

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
	assert.Contains(t, result.Summary, "KEDA ScaledJob CRD not installed")
}

// keda_get_scaledobject tests

func TestGetScaledObject_HappyPath(t *testing.T) {
	conds := []any{
		makeCondition("Ready", "True", "ScalerReady", ""),
		makeCondition("Active", "False", "ScalerNotActive", "No triggers active"),
		makeCondition("Fallback", "False", "", ""),
	}
	deps := makeScaledObjectDeps(
		makeScaledObject("prod", "api-so", 1, 20, 5, 8, conds),
	)

	tool := keda.GetScaledObjectTool{}
	args, env := tool.Validate([]byte(`{"namespace":"prod","name":"api-so"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.Contains(t, result.Summary, "prod/api-so")

	var detail map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &detail))
	assert.Equal(t, "api-so", detail["name"])
	assert.Equal(t, "prod", detail["namespace"])
	assert.Equal(t, float64(1), detail["min_replicas"])
	assert.Equal(t, float64(20), detail["max_replicas"])

	gotConds, ok := detail["conditions"].([]any)
	require.True(t, ok)
	assert.Len(t, gotConds, 3)
}

func TestGetScaledObject_NotFound(t *testing.T) {
	deps := makeScaledObjectDeps()

	tool := keda.GetScaledObjectTool{}
	args, env := tool.Validate([]byte(`{"namespace":"default","name":"missing"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
}

func TestGetScaledObject_CRDAbsent(t *testing.T) {
	deps := makeCRDAbsentGetDeps(testScaledObjectGVR, "ScaledObjectList", "scaledobjects")

	tool := keda.GetScaledObjectTool{}
	args, env := tool.Validate([]byte(`{"namespace":"default","name":"so"}`))
	require.Nil(t, env)

	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, result.Outcome)
	assert.Contains(t, result.Summary, "KEDA ScaledObject CRD not installed")
}

func TestGetScaledObject_ValidateRequiresFields(t *testing.T) {
	tool := keda.GetScaledObjectTool{}

	_, env := tool.Validate([]byte(`{"namespace":"default"}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	_, env = tool.Validate([]byte(`{"name":"so"}`))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// Metadata and validation tests

type toolMetadata interface {
	Name() string
	Description() string
	Schema() json.RawMessage
}

func TestToolMetadata(t *testing.T) {
	subjects := []toolMetadata{
		keda.ListScaledObjectsTool{},
		keda.ListScaledJobsTool{},
		keda.GetScaledObjectTool{},
	}
	for _, subject := range subjects {
		name := subject.Name()
		assert.NotEmpty(t, name)
		assert.NotEmpty(t, subject.Description())
		rawSchema := subject.Schema()
		assert.NotEmpty(t, rawSchema)
		var schemaObj map[string]any
		require.NoError(t, json.Unmarshal(rawSchema, &schemaObj), "tool %s schema is not valid JSON", name)
	}
}

type validator interface {
	Validate(raw json.RawMessage) (any, *tools.Envelope)
}

func TestValidateInvalidJSON(t *testing.T) {
	subjects := []validator{
		keda.ListScaledObjectsTool{},
		keda.ListScaledJobsTool{},
		keda.GetScaledObjectTool{},
	}
	for _, subject := range subjects {
		_, env := subject.Validate([]byte("not json"))
		require.NotNil(t, env)
		assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	}
}

//nolint:gosec // G101: mock credentials for redaction test
func TestKEDATools_Redaction(t *testing.T) {
	// A condition containing secret details
	conds := []any{
		makeCondition("Ready", "False", "AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE", "password=s3cr3tP@ss"),
	}

	// Trigger with sensitive metadata
	soMap := map[string]any{
		"apiVersion": "keda.sh/v1alpha1",
		"kind":       "ScaledObject",
		"metadata": map[string]any{
			"name":      "api-so",
			"namespace": "prod",
		},
		"spec": map[string]any{
			"minReplicaCount": int64(1),
			"maxReplicaCount": int64(20),
			"triggers": []any{
				map[string]any{
					"type": "aws-sqs",
					"name": "sqs-trigger",
					"metadata": map[string]any{
						"awsAccessKeyId": "AKIAIOSFODNN7EXAMPLE", //nolint:gosec // G101: mock credentials for redaction test
						"queueURL":       "https://sqs.us-east-1.amazonaws.com/123456789012/my-queue",
					},
				},
			},
		},
		"status": map[string]any{
			"currentReplicas": int64(5),
			"desiredReplicas": int64(8),
			"conditions":      conds,
		},
	}
	so := makeUnstructured(soMap)
	deps := makeScaledObjectDeps(so)

	t.Run("ListScaledObjects redacts condition fields", func(t *testing.T) {
		tool := keda.ListScaledObjectsTool{}
		args, env := tool.Validate([]byte(`{"namespace":"prod"}`))
		require.Nil(t, env)

		result, err := tool.Execute(context.Background(), args, deps)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeOK, result.Outcome)

		var items []map[string]any
		require.NoError(t, json.Unmarshal(result.Data, &items))
		require.Len(t, items, 1)

		gotConds, ok := items[0]["conditions"].([]any)
		require.True(t, ok)
		require.Len(t, gotConds, 1)

		cond := gotConds[0].(map[string]any)
		assert.NotContains(t, cond["reason"].(string), "AKIAIOSFODNN7EXAMPLE")
		assert.Contains(t, cond["reason"].(string), "[REDACTED]")
		assert.NotContains(t, cond["message"].(string), "s3cr3tP@ss")
		assert.Contains(t, cond["message"].(string), "[REDACTED]")
	})

	t.Run("GetScaledObject redacts condition and trigger metadata fields", func(t *testing.T) {
		tool := keda.GetScaledObjectTool{}
		args, env := tool.Validate([]byte(`{"namespace":"prod","name":"api-so"}`))
		require.Nil(t, env)

		result, err := tool.Execute(context.Background(), args, deps)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeOK, result.Outcome)

		var detail map[string]any
		require.NoError(t, json.Unmarshal(result.Data, &detail))
		assert.Equal(t, "api-so", detail["name"])

		gotConds, ok := detail["conditions"].([]any)
		require.True(t, ok)
		require.Len(t, gotConds, 1)

		cond := gotConds[0].(map[string]any)
		assert.NotContains(t, cond["reason"].(string), "AKIAIOSFODNN7EXAMPLE")
		assert.Contains(t, cond["reason"].(string), "[REDACTED]")
		assert.NotContains(t, cond["message"].(string), "s3cr3tP@ss")
		assert.Contains(t, cond["message"].(string), "[REDACTED]")

		gotTriggers, ok := detail["triggers"].([]any)
		require.True(t, ok)
		require.Len(t, gotTriggers, 1)

		trig := gotTriggers[0].(map[string]any)
		metaStr := trig["metadata"].(string)
		assert.NotContains(t, metaStr, "AKIAIOSFODNN7EXAMPLE")
		assert.Contains(t, metaStr, "[REDACTED]")
	})
}

func TestListScaledObjects_CircuitBreaker(t *testing.T) {
	deps := makeScaledObjectDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "scaledobjects", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, gobreaker.ErrOpenState
	})

	tool := keda.ListScaledObjectsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBreakerOpen, result.Outcome)
}

func TestGetScaledObject_CircuitBreaker(t *testing.T) {
	deps := makeScaledObjectDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("get", "scaledobjects", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, gobreaker.ErrOpenState
	})

	tool := keda.GetScaledObjectTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","name":"so"}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBreakerOpen, result.Outcome)
}

func TestListScaledObjects_TruncationAndLimit(t *testing.T) {
	deps := makeScaledObjectDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "scaledobjects", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		list := &unstructured.UnstructuredList{
			Object: map[string]any{
				"apiVersion": "keda.sh/v1alpha1",
				"kind":       "ScaledObjectList",
				"metadata": map[string]any{
					"continue": "token",
				},
			},
			Items: []unstructured.Unstructured{
				{
					Object: map[string]any{
						"apiVersion": "keda.sh/v1alpha1",
						"kind":       "ScaledObject",
						"metadata": map[string]any{
							"name":      "so1",
							"namespace": "default",
						},
					},
				},
			},
		}
		return true, list, nil
	})
	deps.Limits.MaxItems = 1 // Limit to 1 item to trigger truncation

	tool := keda.ListScaledObjectsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.True(t, result.Truncated)
}

func TestListScaledJobs_TruncationAndLimit(t *testing.T) {
	deps := makeScaledJobDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "scaledjobs", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		list := &unstructured.UnstructuredList{
			Object: map[string]any{
				"apiVersion": "keda.sh/v1alpha1",
				"kind":       "ScaledJobList",
				"metadata": map[string]any{
					"continue": "token",
				},
			},
			Items: []unstructured.Unstructured{
				{
					Object: map[string]any{
						"apiVersion": "keda.sh/v1alpha1",
						"kind":       "ScaledJob",
						"metadata": map[string]any{
							"name":      "sj1",
							"namespace": "default",
						},
					},
				},
			},
		}
		return true, list, nil
	})
	deps.Limits.MaxItems = 1 // Limit to 1 item to trigger truncation

	tool := keda.ListScaledJobsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.True(t, result.Truncated)
}

func TestGetScaledObject_Truncation(t *testing.T) {
	deps := makeScaledObjectDeps(
		makeScaledObject("default", "so", 0, 10, 1, 1, nil),
	)
	deps.Limits.MaxToolBytes = 5 // Very small budget to trigger truncation

	tool := keda.GetScaledObjectTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","name":"so"}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)
	assert.True(t, result.Truncated)
}

func TestListScaledObjects_ContextError(t *testing.T) {
	deps := makeScaledObjectDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "scaledobjects", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.DeadlineExceeded
	})

	tool := keda.ListScaledObjectsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	_, err := tool.Execute(context.Background(), args, deps)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestGetScaledObject_ContextError(t *testing.T) {
	deps := makeScaledObjectDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("get", "scaledobjects", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.DeadlineExceeded
	})

	tool := keda.GetScaledObjectTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"default","name":"so"}`))
	_, err := tool.Execute(context.Background(), args, deps)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestListScaledJobs_ContextError(t *testing.T) {
	deps := makeScaledJobDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "scaledjobs", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.DeadlineExceeded
	})

	tool := keda.ListScaledJobsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	_, err := tool.Execute(context.Background(), args, deps)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestListScaledObjects_PaginationLoop(t *testing.T) {
	// Construct deps where listing returns a continue token, then a next page
	deps := makeScaledObjectDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	callCount := 0
	dc.PrependReactor("list", "scaledobjects", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		callCount++
		if callCount == 1 {
			// First call returns a list with a continue token
			list := &unstructured.UnstructuredList{
				Object: map[string]any{
					"apiVersion": "keda.sh/v1alpha1",
					"kind":       "ScaledObjectList",
					"metadata": map[string]any{
						"continue": "next-page-token-123",
					},
				},
				Items: []unstructured.Unstructured{
					{
						Object: map[string]any{
							"apiVersion": "keda.sh/v1alpha1",
							"kind":       "ScaledObject",
							"metadata": map[string]any{
								"name":      "so-page-1",
								"namespace": "default",
							},
							"spec": map[string]any{
								"minReplicaCount": int64(1),
								"maxReplicaCount": int64(10),
							},
							"status": map[string]any{
								"currentReplicas": int64(2),
								"desiredReplicas": int64(2),
							},
						},
					},
				},
			}
			return true, list, nil
		}
		// Second call returns empty continue
		list := &unstructured.UnstructuredList{
			Object: map[string]any{
				"apiVersion": "keda.sh/v1alpha1",
				"kind":       "ScaledObjectList",
				"metadata": map[string]any{
					"continue": "",
				},
			},
			Items: []unstructured.Unstructured{
				{
					Object: map[string]any{
						"apiVersion": "keda.sh/v1alpha1",
						"kind":       "ScaledObject",
						"metadata": map[string]any{
							"name":      "so-page-2",
							"namespace": "default",
						},
						"spec": map[string]any{
							"minReplicaCount": int64(1),
							"maxReplicaCount": int64(10),
						},
						"status": map[string]any{
							"currentReplicas": int64(3),
							"desiredReplicas": int64(3),
						},
					},
				},
			},
		}
		return true, list, nil
	})

	tool := keda.ListScaledObjectsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)

	var items []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &items))
	assert.Len(t, items, 2)
	assert.Equal(t, "so-page-1", items[0]["name"])
	assert.Equal(t, "so-page-2", items[1]["name"])
}

func TestListScaledJobs_PaginationLoop(t *testing.T) {
	deps := makeScaledJobDeps()
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	callCount := 0
	dc.PrependReactor("list", "scaledjobs", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		callCount++
		if callCount == 1 {
			list := &unstructured.UnstructuredList{
				Object: map[string]any{
					"apiVersion": "keda.sh/v1alpha1",
					"kind":       "ScaledJobList",
					"metadata": map[string]any{
						"continue": "next-page-token-123",
					},
				},
				Items: []unstructured.Unstructured{
					{
						Object: map[string]any{
							"apiVersion": "keda.sh/v1alpha1",
							"kind":       "ScaledJob",
							"metadata": map[string]any{
								"name":      "sj-page-1",
								"namespace": "default",
							},
						},
					},
				},
			}
			return true, list, nil
		}
		list := &unstructured.UnstructuredList{
			Object: map[string]any{
				"apiVersion": "keda.sh/v1alpha1",
				"kind":       "ScaledJobList",
				"metadata": map[string]any{
					"continue": "",
				},
			},
			Items: []unstructured.Unstructured{
				{
					Object: map[string]any{
						"apiVersion": "keda.sh/v1alpha1",
						"kind":       "ScaledJob",
						"metadata": map[string]any{
							"name":      "sj-page-2",
							"namespace": "default",
						},
					},
				},
			},
		}
		return true, list, nil
	})

	tool := keda.ListScaledJobsTool{}
	args, _ := tool.Validate([]byte(`{}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)

	var items []map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &items))
	assert.Len(t, items, 2)
	assert.Equal(t, "sj-page-1", items[0]["name"])
	assert.Equal(t, "sj-page-2", items[1]["name"])
}

func TestGetScaledObject_InvalidTrigger(t *testing.T) {
	// A trigger element that is not a map
	soMap := map[string]any{
		"apiVersion": "keda.sh/v1alpha1",
		"kind":       "ScaledObject",
		"metadata": map[string]any{
			"name":      "api-so",
			"namespace": "prod",
		},
		"spec": map[string]any{
			"triggers": []any{
				"string-trigger-instead-of-map",
			},
		},
	}
	so := makeUnstructured(soMap)
	deps := makeScaledObjectDeps(so)

	tool := keda.GetScaledObjectTool{}
	args, _ := tool.Validate([]byte(`{"namespace":"prod","name":"api-so"}`))
	result, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, result.Outcome)

	var detail map[string]any
	require.NoError(t, json.Unmarshal(result.Data, &detail))
	assert.Empty(t, detail["triggers"])
}
