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
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/k8s/crd"
)

type mockAPIStatus struct{}

func (mockAPIStatus) Error() string { return "mock status error" }
func (mockAPIStatus) Status() metav1.Status {
	return metav1.Status{Reason: metav1.StatusReasonNotFound}
}

func TestIsCRDAbsent_EdgeCases(t *testing.T) {
	// Non-NotFound error
	err1 := errors.New("some other error")
	assert.False(t, crd.IsCRDAbsent(err1))

	// StatusError with nil Details (a NotFound status error)
	err2 := k8serrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "mypod")
	var statusErr *k8serrors.StatusError
	if errors.As(err2, &statusErr) {
		statusErr.ErrStatus.Details = nil
	}
	assert.True(t, crd.IsCRDAbsent(err2))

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
	assert.False(t, crd.IsCRDAbsent(err3))

	// Custom APIStatus error that implements IsNotFound but is not *k8serrors.StatusError
	err4 := mockAPIStatus{}
	assert.True(t, k8serrors.IsNotFound(err4))
	assert.False(t, crd.IsCRDAbsent(err4))
}

func TestStrField_EdgeCases(t *testing.T) {
	// Nil map
	assert.Empty(t, crd.StrField(nil, "key"))

	// Missing key
	m := map[string]any{"other": "value"}
	assert.Empty(t, crd.StrField(m, "key"))

	// Non-string value
	m2 := map[string]any{"key": 123}
	assert.Empty(t, crd.StrField(m2, "key"))

	// Normal case
	m3 := map[string]any{"key": "val"}
	assert.Equal(t, "val", crd.StrField(m3, "key"))
}

func TestInt64Field_EdgeCases(t *testing.T) {
	// Nil map
	assert.Equal(t, int64(0), crd.Int64Field(nil, "key"))

	// Missing key
	m := map[string]any{"other": int64(10)}
	assert.Equal(t, int64(0), crd.Int64Field(m, "key"))

	// Int64 value
	m2 := map[string]any{"key": int64(42)}
	assert.Equal(t, int64(42), crd.Int64Field(m2, "key"))

	// Float64 value
	m3 := map[string]any{"key": float64(43.5)}
	assert.Equal(t, int64(43), crd.Int64Field(m3, "key"))

	// Int value
	m4 := map[string]any{"key": int(44)}
	assert.Equal(t, int64(44), crd.Int64Field(m4, "key"))

	// Int32 value
	m5 := map[string]any{"key": int32(45)}
	assert.Equal(t, int64(45), crd.Int64Field(m5, "key"))

	// Non-numeric value
	m6 := map[string]any{"key": "string"}
	assert.Equal(t, int64(0), crd.Int64Field(m6, "key"))
}

func TestNestedMap_EdgeCases(t *testing.T) {
	// Missing key
	m := map[string]any{"other": "value"}
	_, ok := crd.NestedMap(m, "key")
	assert.False(t, ok)

	// Non-map value
	m2 := map[string]any{"key": "not-a-map"}
	_, ok = crd.NestedMap(m2, "key")
	assert.False(t, ok)

	// Map value
	inner := map[string]any{"nested": "value"}
	m3 := map[string]any{"key": inner}
	res, ok := crd.NestedMap(m3, "key")
	assert.True(t, ok)
	assert.Equal(t, inner, res)
}

func TestWithKubeBreaker_EdgeCases(t *testing.T) {
	deps := tools.Deps{}
	res, err := crd.WithKubeBreaker(deps, func() (any, error) {
		return "ok", nil
	})
	require.NoError(t, err)
	assert.Equal(t, "ok", res)
}
