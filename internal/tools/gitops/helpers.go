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

package gitops

import (
	"context"
	"errors"
	"fmt"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// listDynamic pages one batch of CRD resources using the dynamic client,
// routing through the Kubernetes circuit breaker. crdAbsentMsg is used as the
// summary when the API server reports that the resource type does not exist
// (CRD not installed); pass an empty string to keep the default summary.
// Returns (list, nil, nil) on success, (nil, &env, nil) for expected API errors,
// and (nil, nil, err) only for context cancellation so the agent loop can propagate it.
func listDynamic(
	ctx context.Context,
	deps tools.Deps,
	gvr schema.GroupVersionResource,
	ns string,
	opts metav1.ListOptions,
	crdAbsentMsg string,
) (*unstructured.UnstructuredList, *tools.Envelope, error) {
	result, err := withKubeBreaker(deps, func() (any, error) {
		var ri dynamic.ResourceInterface
		if ns == "" {
			ri = deps.Dynamic.Resource(gvr)
		} else {
			ri = deps.Dynamic.Resource(gvr).Namespace(ns)
		}
		return ri.List(ctx, opts)
	})
	if err != nil {
		if guard.IsOpenCircuit(err) {
			env := tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}
			return nil, &env, nil
		}
		if crdAbsentMsg != "" && isCRDAbsent(err) {
			env := tools.Envelope{Outcome: tools.OutcomeNotFound, Summary: crdAbsentMsg}
			return nil, &env, nil
		}
		env, ctxErr := tools.TryMapKubeError(err)
		if ctxErr != nil {
			return nil, nil, ctxErr
		}
		return nil, &env, nil
	}

	return result.(*unstructured.UnstructuredList), nil, nil
}

// isCRDAbsent returns true when err is a Kubernetes 404 whose Details carry no
// Name or Kind — the signature the API server uses when the requested resource
// type is not registered (CRD not installed), as opposed to a named object
// simply being absent (which populates Details.Name and Details.Kind).
func isCRDAbsent(err error) bool {
	if !k8serrors.IsNotFound(err) {
		return false
	}
	var se *k8serrors.StatusError
	if !errors.As(err, &se) {
		return false
	}
	d := se.ErrStatus.Details
	return d == nil || (d.Name == "" && d.Kind == "")
}

// withKubeBreaker calls fn through deps.Breakers.Kubernetes when available.
func withKubeBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil {
		return guard.Execute(deps.Breakers.Kubernetes, fn)
	}
	return fn()
}

// nestedMap extracts a nested map[string]any from an object field.
func nestedMap(obj map[string]any, key string) (map[string]any, bool) {
	v, ok := obj[key]
	if !ok {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// strField extracts a string field from a map, returning "" if absent.
func strField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

// readyFields scans the status conditions block for a "Ready" entry and returns its
// status and message strings. Both are empty when the condition is absent.
func readyFields(status map[string]any) (ready, message string) {
	if status == nil {
		return
	}
	conditions, ok := status["conditions"].([]any)
	if !ok {
		return
	}
	for _, c := range conditions {
		cond, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if strField(cond, "type") == "Ready" {
			return strField(cond, "status"), strField(cond, "message")
		}
	}
	return
}

// effectiveLimit returns the page limit from deps, defaulting to 100.
func effectiveLimit(deps tools.Deps) (int, int64) {
	n := deps.Limits.MaxItems
	if n <= 0 {
		n = 100
	}
	return n, int64(n)
}

// wrapListResult marshals results to JSON, applies byte-level truncation, and builds
// an OutcomeOK envelope. noun is the human-readable resource name used in Summary.
func wrapListResult(results any, count int, noun string, maxBytes int, itemTruncated bool) (tools.Envelope, error) {
	data, byteTruncated := tools.TruncateForModel(results, maxBytes)
	truncated := itemTruncated || byteTruncated
	sum := fmt.Sprintf("%d %s", count, noun)
	if truncated {
		sum += " (output truncated)"
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}
