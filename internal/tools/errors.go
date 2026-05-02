package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
)

// invalidArgs returns a validation-failure Envelope.
func invalidArgs(msg string, err error) *Envelope {
	full := msg
	if err != nil {
		full = fmt.Sprintf("%s: %v", msg, err)
	}
	return &Envelope{Outcome: OutcomeInvalidArgs, Summary: full, Error: full, Retryable: false}
}

// internalErr returns an internal-error Envelope (programming error path).
func internalErr(msg string) Envelope {
	return Envelope{Outcome: OutcomeError, Summary: msg, Error: msg, Retryable: false}
}

// MapKubeError converts a Kubernetes API error to an Envelope.
// Callers should return (env, nil) — not (env, err) — so the agent
// can feed the result back to the model.
func MapKubeError(err error) Envelope {
	if err == nil {
		return internalErr("MapKubeError called with nil error")
	}
	// context errors are NOT tool envelopes — surface at loop level
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		panic(fmt.Sprintf("tools: context error must not be wrapped as tool envelope: %v", err))
	}
	if k8serrors.IsForbidden(err) || k8serrors.IsUnauthorized(err) {
		return Envelope{Outcome: OutcomeBlocked, Summary: "access denied", Error: err.Error(), Retryable: false}
	}
	if k8serrors.IsNotFound(err) {
		return Envelope{Outcome: OutcomeNotFound, Summary: "resource not found", Error: err.Error(), Retryable: false}
	}
	if isTransient(err) {
		return Envelope{Outcome: OutcomeError, Summary: "transient error", Error: err.Error(), Retryable: true}
	}
	return Envelope{Outcome: OutcomeError, Summary: "kubernetes error", Error: err.Error(), Retryable: false}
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
