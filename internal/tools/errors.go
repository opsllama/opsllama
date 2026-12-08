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

package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
)

// internalErr returns an internal-error Envelope (programming error path).
func internalErr(msg string) Envelope {
	return Envelope{Outcome: OutcomeError, Summary: msg, Error: msg, Retryable: false}
}

// MapKubeError converts a Kubernetes API error to an Envelope.
// Callers should return (env, nil) — not (env, err) — so the agent
// can feed the result back to the model.
//
// Panics if called with a context error; use TryMapKubeError from tool
// Execute methods where context cancellation is possible.
func MapKubeError(err error) Envelope {
	if err == nil {
		return internalErr("MapKubeError called with nil error")
	}
	// context errors are NOT tool envelopes — surface at loop level
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		panic(fmt.Sprintf("tools: context error must not be wrapped as tool envelope: %v", err))
	}
	return mapKubeErrorInner(err)
}

// TryMapKubeError is the safe variant for use inside tool Execute methods.
// If err is a context error it is returned as-is so the agent loop can
// propagate cancellation; all other Kubernetes errors are mapped to an Envelope.
func TryMapKubeError(err error) (Envelope, error) {
	if err == nil {
		return internalErr("TryMapKubeError called with nil error"), nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return Envelope{}, err
	}
	return mapKubeErrorInner(err), nil
}

// Summaries for Kubernetes authentication and authorization failures. A 401
// means the API server did not accept the identity at all, so RBAC changes
// cannot fix it; a 403 means the identity is known but not allowed.
const (
	SummaryKubeUnauthorized = "authentication failed (HTTP 401): the Kubernetes API server did not accept the credentials. " +
		"Check the token or kubeconfig credentials and that this identity is mapped to the cluster (EKS access entry or aws-auth); RBAC is not the cause"
	SummaryKubeForbidden = "permission denied (HTTP 403): the identity is authenticated but RBAC (or the EKS access policy) does not allow this request"
)

func mapKubeErrorInner(err error) Envelope {
	if k8serrors.IsUnauthorized(err) {
		return Envelope{Outcome: OutcomeBlocked, Summary: SummaryKubeUnauthorized, Error: ScrubRedact(err.Error()), Retryable: false}
	}
	if k8serrors.IsForbidden(err) {
		return Envelope{Outcome: OutcomeBlocked, Summary: SummaryKubeForbidden, Error: ScrubRedact(err.Error()), Retryable: false}
	}
	if k8serrors.IsNotFound(err) {
		return Envelope{Outcome: OutcomeNotFound, Summary: "resource not found", Error: ScrubRedact(err.Error()), Retryable: false}
	}
	if isTransient(err) {
		return Envelope{Outcome: OutcomeError, Summary: "transient error", Error: ScrubRedact(err.Error()), Retryable: true}
	}
	return Envelope{Outcome: OutcomeError, Summary: "kubernetes error", Error: ScrubRedact(err.Error()), Retryable: false}
}

// isTransient returns true for network, throttling, or 5xx errors.
func isTransient(err error) bool {
	if k8serrors.IsServerTimeout(err) || k8serrors.IsTooManyRequests(err) {
		return true
	}
	var statusErr *k8serrors.StatusError
	if errors.As(err, &statusErr) {
		code := int(statusErr.ErrStatus.Code)
		return code >= http.StatusInternalServerError
	}
	return false
}
