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

package keda

import (
	"context"
	"errors"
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

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

type mockAPIStatus struct{}

func (mockAPIStatus) Error() string { return "mock status error" }
func (mockAPIStatus) Status() metav1.Status {
	return metav1.Status{Reason: metav1.StatusReasonNotFound}
}

func TestIsCRDAbsent_EdgeCases(t *testing.T) {
	// Non-NotFound error
	err1 := errors.New("some other error")
	assert.False(t, isCRDAbsent(err1))

	// NotFound error but not StatusError
	err2 := k8serrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "mypod")
	// Clean the details to make sure it doesn't match standard status error details logic
	var statusErr *k8serrors.StatusError
	if errors.As(err2, &statusErr) {
		statusErr.ErrStatus.Details = nil
	}
	assert.True(t, isCRDAbsent(err2))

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
	assert.False(t, isCRDAbsent(err3))

	// Custom APIStatus error that implements IsNotFound but is not *k8serrors.StatusError
	err4 := mockAPIStatus{}
	assert.True(t, k8serrors.IsNotFound(err4))
	assert.False(t, isCRDAbsent(err4))
}

func TestStrField_EdgeCases(t *testing.T) {
	// Nil map
	assert.Empty(t, strField(nil, "key"))

	// Missing key
	m := map[string]any{"other": "value"}
	assert.Empty(t, strField(m, "key"))

	// Non-string value
	m2 := map[string]any{"key": 123}
	assert.Empty(t, strField(m2, "key"))

	// Normal case
	m3 := map[string]any{"key": "val"}
	assert.Equal(t, "val", strField(m3, "key"))
}

func TestInt64Field_EdgeCases(t *testing.T) {
	// Nil map
	assert.Equal(t, int64(0), int64Field(nil, "key"))

	// Missing key
	m := map[string]any{"other": int64(10)}
	assert.Equal(t, int64(0), int64Field(m, "key"))

	// float64
	assert.Equal(t, int64(42), int64Field(map[string]any{"key": float64(42.5)}, "key"))

	// int
	assert.Equal(t, int64(42), int64Field(map[string]any{"key": int(42)}, "key"))

	// int32
	assert.Equal(t, int64(42), int64Field(map[string]any{"key": int32(42)}, "key"))

	// Unsupported type (string)
	assert.Equal(t, int64(0), int64Field(map[string]any{"key": "42"}, "key"))
}

func TestAllConditions_EdgeCases(t *testing.T) {
	// Nil status
	assert.Nil(t, allConditions(nil))

	// Wrong conditions type
	assert.Nil(t, allConditions(map[string]any{"conditions": "not-an-array"}))

	// Wrong element type in array
	status := map[string]any{
		"conditions": []any{
			"string-element-instead-of-map",
			map[string]any{"type": "Ready", "status": "True"},
		},
	}
	conds := allConditions(status)
	require.Len(t, conds, 1)
	assert.Equal(t, "Ready", conds[0].Type)
}

func TestWithKubeBreaker_EdgeCases(t *testing.T) {
	// deps.Breakers is nil
	deps := tools.Deps{}
	val, err := withKubeBreaker(deps, func() (any, error) {
		return "ok", nil
	})
	require.NoError(t, err)
	assert.Equal(t, "ok", val)

	// deps.Breakers is not nil
	breakers := guard.NewBreakers()
	deps.Breakers = breakers

	val2, err2 := withKubeBreaker(deps, func() (any, error) {
		return "breaker-ok", nil
	})
	require.NoError(t, err2)
	assert.Equal(t, "breaker-ok", val2)
}

func TestListDynamic_KubeErrorMapping(t *testing.T) {
	s := runtime.NewScheme()
	gvr := schema.GroupVersionResource{Group: "keda.sh", Version: "v1alpha1", Resource: "scaledobjects"}
	s.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: gvr.Group, Version: gvr.Version, Kind: "ScaledObjectList"},
		&unstructured.UnstructuredList{},
	)
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(s,
		map[schema.GroupVersionResource]string{gvr: "ScaledObjectList"},
	)
	dc.PrependReactor("list", "scaledobjects", func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewUnauthorized("unauthorized")
	})
	deps := tools.Deps{Dynamic: dc}

	list, env, err := listDynamic(
		context.Background(),
		deps,
		gvr,
		"default",
		metav1.ListOptions{},
		"CRD absent",
	)
	require.NoError(t, err)
	assert.Nil(t, list)
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
}
