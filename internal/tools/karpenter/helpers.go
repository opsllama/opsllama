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

package karpenter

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
// routing through the Kubernetes circuit breaker. ns="" lists across all
// namespaces (or for cluster-scoped resources). crdAbsentMsg is surfaced as
// the summary when the API server reports the resource type does not exist.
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
			return nil, &tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}, nil
		}
		if crdAbsentMsg != "" && isCRDAbsent(err) {
			return nil, &tools.Envelope{Outcome: tools.OutcomeNotFound, Summary: crdAbsentMsg}, nil
		}
		env, ctxErr := tools.TryMapKubeError(err)
		if ctxErr != nil {
			return nil, nil, ctxErr
		}
		return nil, &env, nil
	}
	return result.(*unstructured.UnstructuredList), nil, nil
}

// isCRDAbsent returns true when err is a Kubernetes 404 with no Name/Kind in
// Details — the signature for "resource type not registered" (CRD not installed).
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

// withKubeBreaker routes fn through the Kubernetes circuit breaker when available.
func withKubeBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil {
		return guard.Execute(deps.Breakers.Kubernetes, fn)
	}
	return fn()
}

// nestedMap extracts a nested map[string]any from obj[key].
func nestedMap(obj map[string]any, key string) (map[string]any, bool) {
	v, ok := obj[key]
	if !ok {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// strField extracts a string field from m, returning "" if absent or non-string.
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

// int64Field extracts an int64-compatible field from m.
func int64Field(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	v, ok := m[key]
	if !ok {
		return 0
	}
	switch n := v.(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	case int:
		return int64(n)
	}
	return 0
}

// conditionFields scans status.conditions for the entry matching condType and
// returns its status and message strings (both "" when absent).
func conditionFields(status map[string]any, condType string) (condStatus, message string) {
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
		if strField(cond, "type") == condType {
			return strField(cond, "status"), strField(cond, "message")
		}
	}
	return
}

// effectiveLimit returns the item page limit from deps, defaulting to 100.
func effectiveLimit(deps tools.Deps) (int, int64) {
	n := deps.Limits.MaxItems
	if n <= 0 {
		n = 100
	}
	return n, int64(n)
}

// paginateList iterates through all pages of a CRD resource, calling processPage
// for each page's items until the list is exhausted or the accumulated item count
// reaches limit. It returns the first error envelope, whether results were
// item-truncated, and any context error.
func paginateList(
	ctx context.Context,
	deps tools.Deps,
	gvr schema.GroupVersionResource,
	opts metav1.ListOptions,
	crdAbsentMsg string,
	limit int,
	processPage func([]unstructured.Unstructured),
) (*tools.Envelope, bool, error) {
	var total int
	for {
		list, env, ctxErr := listDynamic(ctx, deps, gvr, "", opts, crdAbsentMsg)
		if ctxErr != nil {
			return nil, false, ctxErr
		}
		if env != nil {
			return env, false, nil
		}
		items := list.Items
		remaining := limit - total
		if len(items) > remaining {
			processPage(items[:remaining])
			return nil, true, nil
		}
		processPage(items)
		total += len(items)
		if list.GetContinue() == "" {
			break
		}
		if total >= limit {
			return nil, true, nil
		}
		opts.Continue = list.GetContinue()
	}
	return nil, false, nil
}

// wrapListResult marshals results to JSON with byte-level truncation and builds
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
