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

package crd_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/sony/gobreaker/v2"
	"github.com/stretchr/testify/require"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/k8s/crd"
)

// ---------------------------------------------------------------------------
// shared test infrastructure
// ---------------------------------------------------------------------------

var testGVR = schema.GroupVersionResource{Group: "test.example.com", Version: "v1", Resource: "testresources"}

func makeTestDeps(maxItems int, objs ...runtime.Object) tools.Deps {
	s := runtime.NewScheme()
	s.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: testGVR.Group, Version: testGVR.Version, Kind: "TestResourceList"},
		&unstructured.UnstructuredList{},
	)
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		s,
		map[schema.GroupVersionResource]string{testGVR: "TestResourceList"},
		objs...,
	)
	return tools.Deps{
		Dynamic: dc,
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024, MaxItems: maxItems},
	}
}

func makeTestObject(ns, name string) runtime.Object {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "test.example.com/v1",
		"kind":       "TestResource",
		"metadata":   map[string]any{"name": name, "namespace": ns},
	}}
}

func crdAbsentErr() error {
	return &k8serrors.StatusError{
		ErrStatus: metav1.Status{
			Status:  metav1.StatusFailure,
			Code:    http.StatusNotFound,
			Reason:  metav1.StatusReasonNotFound,
			Message: "the server could not find the requested resource",
		},
	}
}

// ---------------------------------------------------------------------------
// IsCRDAbsent
// ---------------------------------------------------------------------------

type mockAPIStatus struct{}

func (mockAPIStatus) Error() string { return "mock status error" }
func (mockAPIStatus) Status() metav1.Status {
	return metav1.Status{Reason: metav1.StatusReasonNotFound}
}

func TestIsCRDAbsent_EdgeCases(t *testing.T) {
	// Non-NotFound error
	err1 := errors.New("some other error")
	require.False(t, crd.IsCRDAbsent(err1))

	// StatusError with nil Details (a NotFound status error)
	err2 := k8serrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "mypod")
	var statusErr *k8serrors.StatusError
	if errors.As(err2, &statusErr) {
		statusErr.ErrStatus.Details = nil
	}
	require.True(t, crd.IsCRDAbsent(err2))

	// StatusError with non-empty details name/kind
	err3 := &k8serrors.StatusError{
		ErrStatus: metav1.Status{
			Reason: metav1.StatusReasonNotFound,
			Code:   http.StatusNotFound,
			Details: &metav1.StatusDetails{
				Name: "my-crd",
				Kind: "CustomResourceDefinition",
			},
		},
	}
	require.False(t, crd.IsCRDAbsent(err3))

	// Custom APIStatus error that implements IsNotFound but is not *k8serrors.StatusError
	err4 := mockAPIStatus{}
	require.True(t, k8serrors.IsNotFound(err4))
	require.False(t, crd.IsCRDAbsent(err4))
}

// ---------------------------------------------------------------------------
// StrField
// ---------------------------------------------------------------------------

func TestStrField_EdgeCases(t *testing.T) {
	require.Empty(t, crd.StrField(nil, "key"))

	m := map[string]any{"other": "value"}
	require.Empty(t, crd.StrField(m, "key"))

	m2 := map[string]any{"key": 123}
	require.Empty(t, crd.StrField(m2, "key"))

	m3 := map[string]any{"key": "val"}
	require.Equal(t, "val", crd.StrField(m3, "key"))
}

// ---------------------------------------------------------------------------
// Int64Field
// ---------------------------------------------------------------------------

func TestInt64Field_EdgeCases(t *testing.T) {
	require.Equal(t, int64(0), crd.Int64Field(nil, "key"))

	m := map[string]any{"other": int64(10)}
	require.Equal(t, int64(0), crd.Int64Field(m, "key"))

	m2 := map[string]any{"key": int64(42)}
	require.Equal(t, int64(42), crd.Int64Field(m2, "key"))

	m3 := map[string]any{"key": float64(43.5)}
	require.Equal(t, int64(43), crd.Int64Field(m3, "key"))

	m4 := map[string]any{"key": int(44)}
	require.Equal(t, int64(44), crd.Int64Field(m4, "key"))

	m5 := map[string]any{"key": int32(45)}
	require.Equal(t, int64(45), crd.Int64Field(m5, "key"))

	m6 := map[string]any{"key": "string"}
	require.Equal(t, int64(0), crd.Int64Field(m6, "key"))
}

// ---------------------------------------------------------------------------
// NestedMap
// ---------------------------------------------------------------------------

func TestNestedMap_EdgeCases(t *testing.T) {
	m := map[string]any{"other": "value"}
	_, ok := crd.NestedMap(m, "key")
	require.False(t, ok)

	m2 := map[string]any{"key": "not-a-map"}
	_, ok = crd.NestedMap(m2, "key")
	require.False(t, ok)

	inner := map[string]any{"nested": "value"}
	m3 := map[string]any{"key": inner}
	res, ok := crd.NestedMap(m3, "key")
	require.True(t, ok)
	require.Equal(t, inner, res)
}

// ---------------------------------------------------------------------------
// WithKubeBreaker
// ---------------------------------------------------------------------------

func TestWithKubeBreaker_EdgeCases(t *testing.T) {
	deps := tools.Deps{}
	res, err := crd.WithKubeBreaker(deps, func() (any, error) {
		return "ok", nil
	})
	require.NoError(t, err)
	require.Equal(t, "ok", res)
}

func TestWithKubeBreaker_WithBreakers(t *testing.T) {
	deps := tools.Deps{Breakers: guard.NewBreakers()}
	called := false
	res, err := crd.WithKubeBreaker(deps, func() (any, error) {
		called = true
		return "value", nil
	})
	require.NoError(t, err)
	require.True(t, called)
	require.Equal(t, "value", res)
}

// ---------------------------------------------------------------------------
// EffectiveLimit
// ---------------------------------------------------------------------------

func TestEffectiveLimit_Default(t *testing.T) {
	deps := tools.Deps{Limits: tools.Limits{MaxItems: 0}}
	n, n64 := crd.EffectiveLimit(deps)
	require.Equal(t, 100, n)
	require.Equal(t, int64(100), n64)
}

func TestEffectiveLimit_Custom(t *testing.T) {
	deps := tools.Deps{Limits: tools.Limits{MaxItems: 50}}
	n, n64 := crd.EffectiveLimit(deps)
	require.Equal(t, 50, n)
	require.Equal(t, int64(50), n64)
}

// ---------------------------------------------------------------------------
// WrapListResult
// ---------------------------------------------------------------------------

func TestWrapListResult_NoTruncation(t *testing.T) {
	env, err := crd.WrapListResult([]string{"a", "b"}, 2, "items", 1024*1024, false)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Equal(t, "2 items", env.Summary)
	require.False(t, env.Truncated)
}

func TestWrapListResult_ItemTruncated(t *testing.T) {
	env, err := crd.WrapListResult([]string{"a"}, 1, "items", 1024*1024, true)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "truncated")
	require.True(t, env.Truncated)
}

func TestWrapListResult_ByteTruncated(t *testing.T) {
	env, err := crd.WrapListResult([]string{"a", "b", "c"}, 3, "items", 1, false)
	require.NoError(t, err)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated")
}

// ---------------------------------------------------------------------------
// MapDynamicError
// ---------------------------------------------------------------------------

func TestMapDynamicError_Nil(t *testing.T) {
	env, ctxErr := crd.MapDynamicError(nil, "msg")
	require.Nil(t, env)
	require.NoError(t, ctxErr)
}

func TestMapDynamicError_BreakerOpen(t *testing.T) {
	breakerErr := fmt.Errorf("circuit breaker open: %w", gobreaker.ErrOpenState)
	env, ctxErr := crd.MapDynamicError(breakerErr, "msg")
	require.NoError(t, ctxErr)
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

func TestMapDynamicError_CRDAbsent_WithMsg(t *testing.T) {
	env, ctxErr := crd.MapDynamicError(crdAbsentErr(), "CRD not installed")
	require.NoError(t, ctxErr)
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Equal(t, "CRD not installed", env.Summary)
}

func TestMapDynamicError_CRDAbsent_NoMsg(t *testing.T) {
	env, ctxErr := crd.MapDynamicError(crdAbsentErr(), "")
	require.NoError(t, ctxErr)
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestMapDynamicError_ContextCancelled(t *testing.T) {
	env, ctxErr := crd.MapDynamicError(context.Canceled, "msg")
	require.Nil(t, env)
	require.Error(t, ctxErr)
	require.ErrorIs(t, ctxErr, context.Canceled)
}

func TestMapDynamicError_GenericError(t *testing.T) {
	env, ctxErr := crd.MapDynamicError(errors.New("connection refused"), "msg")
	require.NoError(t, ctxErr)
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeError, env.Outcome)
}

// ---------------------------------------------------------------------------
// ListDynamic
// ---------------------------------------------------------------------------

func TestListDynamic_Normal(t *testing.T) {
	deps := makeTestDeps(100, makeTestObject("ns", "obj1"), makeTestObject("ns", "obj2"))
	list, env, err := crd.ListDynamic(context.Background(), deps, testGVR, "ns", metav1.ListOptions{}, "CRD not installed")
	require.NoError(t, err)
	require.Nil(t, env)
	require.NotNil(t, list)
	require.Len(t, list.Items, 2)
}

func TestListDynamic_AllNamespaces(t *testing.T) {
	deps := makeTestDeps(100, makeTestObject("ns1", "obj1"), makeTestObject("ns2", "obj2"))
	list, env, err := crd.ListDynamic(context.Background(), deps, testGVR, "", metav1.ListOptions{}, "CRD not installed")
	require.NoError(t, err)
	require.Nil(t, env)
	require.NotNil(t, list)
	require.Len(t, list.Items, 2)
}

func TestListDynamic_CRDAbsent(t *testing.T) {
	deps := makeTestDeps(100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "testresources", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, crdAbsentErr()
	})
	list, env, err := crd.ListDynamic(context.Background(), deps, testGVR, "ns", metav1.ListOptions{}, "CRD not installed")
	require.NoError(t, err)
	require.Nil(t, list)
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Equal(t, "CRD not installed", env.Summary)
}

func TestListDynamic_ContextCancelled(t *testing.T) {
	deps := makeTestDeps(100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "testresources", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})
	list, env, err := crd.ListDynamic(context.Background(), deps, testGVR, "ns", metav1.ListOptions{}, "CRD not installed")
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, list)
	require.Nil(t, env)
}

func TestListDynamic_BreakerOpen(t *testing.T) {
	deps := makeTestDeps(100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "testresources", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	deps.Breakers = guard.NewBreakers()
	for i := 0; i < 5; i++ {
		_, _, _ = crd.ListDynamic(context.Background(), deps, testGVR, "ns", metav1.ListOptions{}, "")
	}
	list, env, err := crd.ListDynamic(context.Background(), deps, testGVR, "ns", metav1.ListOptions{}, "")
	require.NoError(t, err)
	require.Nil(t, list)
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

// ---------------------------------------------------------------------------
// GetDynamic
// ---------------------------------------------------------------------------

func TestGetDynamic_Normal(t *testing.T) {
	deps := makeTestDeps(100, makeTestObject("ns", "myobj"))
	obj, env, err := crd.GetDynamic(context.Background(), deps, testGVR, "ns", "myobj", "CRD not installed")
	require.NoError(t, err)
	require.Nil(t, env)
	require.NotNil(t, obj)
	require.Equal(t, "myobj", obj.GetName())
}

func TestGetDynamic_NamedNotFound(t *testing.T) {
	deps := makeTestDeps(100)
	obj, env, err := crd.GetDynamic(context.Background(), deps, testGVR, "ns", "nonexistent", "CRD not installed")
	require.NoError(t, err)
	require.Nil(t, obj)
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.NotContains(t, env.Summary, "CRD not installed")
}

func TestGetDynamic_CRDAbsent(t *testing.T) {
	deps := makeTestDeps(100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("get", "testresources", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, crdAbsentErr()
	})
	obj, env, err := crd.GetDynamic(context.Background(), deps, testGVR, "ns", "myobj", "CRD not installed")
	require.NoError(t, err)
	require.Nil(t, obj)
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Equal(t, "CRD not installed", env.Summary)
}

func TestGetDynamic_ContextCancelled(t *testing.T) {
	deps := makeTestDeps(100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("get", "testresources", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})
	obj, env, err := crd.GetDynamic(context.Background(), deps, testGVR, "ns", "myobj", "CRD not installed")
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, obj)
	require.Nil(t, env)
}

func TestGetDynamic_BreakerOpen(t *testing.T) {
	deps := makeTestDeps(100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("get", "testresources", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	deps.Breakers = guard.NewBreakers()
	for i := 0; i < 5; i++ {
		_, _, _ = crd.GetDynamic(context.Background(), deps, testGVR, "ns", "obj", "")
	}
	obj, env, err := crd.GetDynamic(context.Background(), deps, testGVR, "ns", "obj", "")
	require.NoError(t, err)
	require.Nil(t, obj)
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

// ---------------------------------------------------------------------------
// ListAndSummarize
// ---------------------------------------------------------------------------

func TestListAndSummarize_Empty(t *testing.T) {
	deps := makeTestDeps(100)
	env, err := crd.ListAndSummarize(
		context.Background(), deps, testGVR, "ns", "CRD not installed", "items",
		func(u unstructured.Unstructured) string { return u.GetName() },
	)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "0 items")
}

func TestListAndSummarize_HappyPath(t *testing.T) {
	deps := makeTestDeps(100, makeTestObject("ns", "a"), makeTestObject("ns", "b"))
	env, err := crd.ListAndSummarize(
		context.Background(), deps, testGVR, "ns", "CRD not installed", "widgets",
		func(u unstructured.Unstructured) string { return u.GetName() },
	)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "2 widgets")
}

func TestListAndSummarize_CRDAbsent(t *testing.T) {
	deps := makeTestDeps(100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "testresources", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, crdAbsentErr()
	})
	env, err := crd.ListAndSummarize(
		context.Background(), deps, testGVR, "ns", "CRD not installed", "items",
		func(u unstructured.Unstructured) string { return u.GetName() },
	)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeNotFound, env.Outcome)
	require.Equal(t, "CRD not installed", env.Summary)
}

func TestListAndSummarize_ContextCancelled(t *testing.T) {
	deps := makeTestDeps(100)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	dc.PrependReactor("list", "testresources", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, context.Canceled
	})
	_, err := crd.ListAndSummarize(
		context.Background(), deps, testGVR, "ns", "CRD not installed", "items",
		func(u unstructured.Unstructured) string { return u.GetName() },
	)
	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
}

func TestListAndSummarize_ItemTruncated(t *testing.T) {
	deps := makeTestDeps(1, makeTestObject("ns", "a"), makeTestObject("ns", "b"))
	env, err := crd.ListAndSummarize(
		context.Background(), deps, testGVR, "ns", "CRD not installed", "items",
		func(u unstructured.Unstructured) string { return u.GetName() },
	)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated")
}

func TestListAndSummarize_TwoPages(t *testing.T) {
	deps := makeTestDeps(10)
	dc := deps.Dynamic.(*dynamicfake.FakeDynamicClient)
	obj1 := makeTestObject("ns", "obj1").(*unstructured.Unstructured)
	obj2 := makeTestObject("ns", "obj2").(*unstructured.Unstructured)
	calls := 0
	dc.PrependReactor("list", "testresources", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		if calls == 1 {
			result := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*obj1}}
			result.SetContinue("page2-token")
			return true, result, nil
		}
		return true, &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*obj2}}, nil
	})
	env, err := crd.ListAndSummarize(
		context.Background(), deps, testGVR, "ns", "CRD not installed", "items",
		func(u unstructured.Unstructured) string { return u.GetName() },
	)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.False(t, env.Truncated)
	require.Contains(t, env.Summary, "2 items")
	require.Equal(t, 2, calls)
}
