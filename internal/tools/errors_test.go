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

package tools_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

var gr = schema.GroupResource{Group: "", Resource: "pods"}

// ─── TryMapKubeError ─────────────────────────────────────────────────────────

func TestTryMapKubeError_Nil(t *testing.T) {
	env, err := tools.TryMapKubeError(nil)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "TryMapKubeError")
}

func TestTryMapKubeError_ContextCanceled(t *testing.T) {
	env, err := tools.TryMapKubeError(context.Canceled)
	assert.Empty(t, env.Outcome)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestTryMapKubeError_ContextDeadlineExceeded(t *testing.T) {
	env, err := tools.TryMapKubeError(context.DeadlineExceeded)
	assert.Empty(t, env.Outcome)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestTryMapKubeError_NotFound(t *testing.T) {
	env, err := tools.TryMapKubeError(k8serrors.NewNotFound(gr, "my-pod"))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
	assert.False(t, env.Retryable)
}

func TestTryMapKubeError_Forbidden(t *testing.T) {
	env, err := tools.TryMapKubeError(k8serrors.NewForbidden(gr, "my-pod", errors.New("access denied")))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
	assert.False(t, env.Retryable)
}

func TestTryMapKubeError_Unauthorized(t *testing.T) {
	env, err := tools.TryMapKubeError(k8serrors.NewUnauthorized("not authenticated"))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
}

func TestTryMapKubeError_ServerTimeout(t *testing.T) {
	env, err := tools.TryMapKubeError(k8serrors.NewServerTimeout(gr, "list", 5))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.True(t, env.Retryable)
}

func TestTryMapKubeError_TooManyRequests(t *testing.T) {
	env, err := tools.TryMapKubeError(k8serrors.NewTooManyRequests("rate limited", 30))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.True(t, env.Retryable)
}

func TestTryMapKubeError_InternalServerError(t *testing.T) {
	statusErr := &k8serrors.StatusError{}
	statusErr.ErrStatus.Code = int32(http.StatusInternalServerError)
	env, err := tools.TryMapKubeError(statusErr)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.True(t, env.Retryable)
}

func TestTryMapKubeError_UnknownError(t *testing.T) {
	env, err := tools.TryMapKubeError(errors.New("some unknown k8s error"))
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.False(t, env.Retryable)
}

// ─── MapKubeError ────────────────────────────────────────────────────────────

func TestMapKubeError_Nil(t *testing.T) {
	env := tools.MapKubeError(nil)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
}

func TestMapKubeError_NotFound(t *testing.T) {
	env := tools.MapKubeError(k8serrors.NewNotFound(gr, "thing"))
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestMapKubeError_ContextCanceled_Panics(t *testing.T) {
	assert.Panics(t, func() {
		tools.MapKubeError(context.Canceled)
	})
}

func TestMapKubeError_ContextDeadlineExceeded_Panics(t *testing.T) {
	assert.Panics(t, func() {
		tools.MapKubeError(context.DeadlineExceeded)
	})
}
