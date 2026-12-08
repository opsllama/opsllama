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

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/tools"
)

var gr = schema.GroupResource{Group: "", Resource: "pods"}

// ─── TryMapKubeError ─────────────────────────────────────────────────────────

func TestTryMapKubeError(t *testing.T) {
	statusErr := &k8serrors.StatusError{}
	statusErr.ErrStatus.Code = int32(http.StatusInternalServerError)

	tests := []struct {
		name             string
		err              error
		wantOutcome      tools.Outcome
		wantEmptyOutcome bool
		wantErr          error
		wantRetryable    *bool
		wantSummary      string
	}{
		{
			name:        "nil",
			err:         nil,
			wantOutcome: tools.OutcomeError,
			wantSummary: "TryMapKubeError",
		},
		{
			name:             "context_canceled",
			err:              context.Canceled,
			wantEmptyOutcome: true,
			wantErr:          context.Canceled,
		},
		{
			name:             "context_deadline_exceeded",
			err:              context.DeadlineExceeded,
			wantEmptyOutcome: true,
			wantErr:          context.DeadlineExceeded,
		},
		{
			name:          "not_found",
			err:           k8serrors.NewNotFound(gr, "my-pod"),
			wantOutcome:   tools.OutcomeNotFound,
			wantRetryable: boolPtr(false),
		},
		{
			name:          "forbidden",
			err:           k8serrors.NewForbidden(gr, "my-pod", errors.New("access denied")),
			wantOutcome:   tools.OutcomeBlocked,
			wantSummary:   tools.SummaryKubeForbidden,
			wantRetryable: boolPtr(false),
		},
		{
			name:        "unauthorized",
			err:         k8serrors.NewUnauthorized("not authenticated"),
			wantOutcome: tools.OutcomeBlocked,
			wantSummary: tools.SummaryKubeUnauthorized,
		},
		{
			name:          "server_timeout",
			err:           k8serrors.NewServerTimeout(gr, "list", 5),
			wantOutcome:   tools.OutcomeError,
			wantRetryable: boolPtr(true),
		},
		{
			name:          "too_many_requests",
			err:           k8serrors.NewTooManyRequests("rate limited", 30),
			wantOutcome:   tools.OutcomeError,
			wantRetryable: boolPtr(true),
		},
		{
			name:          "internal_server_error",
			err:           statusErr,
			wantOutcome:   tools.OutcomeError,
			wantRetryable: boolPtr(true),
		},
		{
			name:          "unknown_error",
			err:           errors.New("some unknown k8s error"),
			wantOutcome:   tools.OutcomeError,
			wantRetryable: boolPtr(false),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := tools.TryMapKubeError(tt.err)
			if tt.wantErr != nil {
				require.Empty(t, env.Outcome)
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			if tt.wantEmptyOutcome {
				require.Empty(t, env.Outcome)
				return
			}
			require.Equal(t, tt.wantOutcome, env.Outcome)
			if tt.wantRetryable != nil {
				require.Equal(t, *tt.wantRetryable, env.Retryable)
			}
			if tt.wantSummary != "" {
				require.Contains(t, env.Summary, tt.wantSummary)
			}
		})
	}
}

// ─── MapKubeError ────────────────────────────────────────────────────────────

func TestMapKubeError(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		wantOutcome tools.Outcome
	}{
		{
			name:        "nil",
			err:         nil,
			wantOutcome: tools.OutcomeError,
		},
		{
			name:        "not_found",
			err:         k8serrors.NewNotFound(gr, "thing"),
			wantOutcome: tools.OutcomeNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := tools.MapKubeError(tt.err)
			require.Equal(t, tt.wantOutcome, env.Outcome)
		})
	}
}

func TestMapKubeError_ContextCanceled_Panics(t *testing.T) {
	require.Panics(t, func() {
		tools.MapKubeError(context.Canceled)
	})
}

func TestMapKubeError_ContextDeadlineExceeded_Panics(t *testing.T) {
	require.Panics(t, func() {
		tools.MapKubeError(context.DeadlineExceeded)
	})
}

func TestTryMapKubeError_RedactsSensitiveData(t *testing.T) {
	t.Run("forbidden", func(t *testing.T) {
		rawErr := k8serrors.NewForbidden(gr, "my-pod", errors.New("cannot authenticate: password=s3cr3tP@ss"))
		env, err := tools.TryMapKubeError(rawErr)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeBlocked, env.Outcome)
		require.NotContains(t, env.Error, "s3cr3tP@ss")
		require.Contains(t, env.Error, "password=[REDACTED]")
	})

	t.Run("unknown_error", func(t *testing.T) {
		rawErr := errors.New("kubernetes connection failed: password=secret123 and token=abcde")
		env, err := tools.TryMapKubeError(rawErr)
		require.NoError(t, err)
		require.Equal(t, tools.OutcomeError, env.Outcome)
		require.NotContains(t, env.Error, "secret123")
		require.NotContains(t, env.Error, "abcde")
		require.Contains(t, env.Error, "[REDACTED]")
	})
}

func boolPtr(b bool) *bool { return &b }
