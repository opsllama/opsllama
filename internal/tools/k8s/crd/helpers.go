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

// Package crd provides shared helpers for managing Custom Resource Definitions (CRDs) in Kubernetes.
package crd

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

// ListDynamic pages one batch of CRD resources using the dynamic client,
// routing through the Kubernetes circuit breaker.
func ListDynamic(
	ctx context.Context,
	deps tools.Deps,
	gvr schema.GroupVersionResource,
	ns string,
	opts metav1.ListOptions,
	crdAbsentMsg string,
) (*unstructured.UnstructuredList, *tools.Envelope, error) {
	result, err := WithKubeBreaker(deps, func() (any, error) {
		var ri dynamic.ResourceInterface
		if ns == "" {
			ri = deps.Dynamic.Resource(gvr)
		} else {
			ri = deps.Dynamic.Resource(gvr).Namespace(ns)
		}
		return ri.List(ctx, opts)
	})
	if err != nil {
		env, ctxErr := MapDynamicError(err, crdAbsentMsg)
		return nil, env, ctxErr
	}
	return result.(*unstructured.UnstructuredList), nil, nil
}

// GetDynamic fetches a single CRD object by namespace and name.
func GetDynamic(
	ctx context.Context,
	deps tools.Deps,
	gvr schema.GroupVersionResource,
	ns, name string,
	crdAbsentMsg string,
) (*unstructured.Unstructured, *tools.Envelope, error) {
	result, err := WithKubeBreaker(deps, func() (any, error) {
		return deps.Dynamic.Resource(gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	})
	if err != nil {
		env, ctxErr := MapDynamicError(err, crdAbsentMsg)
		return nil, env, ctxErr
	}
	return result.(*unstructured.Unstructured), nil, nil
}

// MapDynamicError processes Kubernetes dynamic client errors, wrapping them in an envelope
// or propagating context errors as necessary.
func MapDynamicError(err error, crdAbsentMsg string) (*tools.Envelope, error) {
	if err == nil {
		return nil, nil
	}
	if guard.IsOpenCircuit(err) {
		env := tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}
		return &env, nil
	}
	if crdAbsentMsg != "" && IsCRDAbsent(err) {
		env := tools.Envelope{Outcome: tools.OutcomeNotFound, Summary: crdAbsentMsg}
		return &env, nil
	}
	env, ctxErr := tools.TryMapKubeError(err)
	if ctxErr != nil {
		return nil, ctxErr
	}
	return &env, nil
}

// WithKubeBreaker calls fn through deps.Breakers.Kubernetes when available.
func WithKubeBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil {
		return guard.Execute(deps.Breakers.Kubernetes, fn)
	}
	return fn()
}

// IsCRDAbsent returns true when err is a Kubernetes 404 whose Details carry no
// Name or Kind — the signature the API server uses when the requested resource
// type is not registered (CRD not installed).
func IsCRDAbsent(err error) bool {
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

// NestedMap extracts a nested map[string]any from an object field.
func NestedMap(obj map[string]any, key string) (map[string]any, bool) {
	v, ok := obj[key]
	if !ok {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// StrField extracts a string field from a map, returning "" if absent.
func StrField(m map[string]any, key string) string {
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

// Int64Field extracts a numeric field from a map as int64, returning 0 if absent.
// Handles both float64 (JSON-decoded) and native integer types (in-memory fake).
func Int64Field(m map[string]any, key string) int64 {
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
	case int32:
		return int64(n)
	}
	return 0
}

// EffectiveLimit returns the page limit from deps, defaulting to 100.
func EffectiveLimit(deps tools.Deps) (int, int64) {
	n := deps.Limits.MaxItems
	if n <= 0 {
		n = 100
	}
	return n, int64(n)
}

// WrapListResult marshals results to JSON, applies byte-level truncation, and builds
// an OutcomeOK envelope. noun is the human-readable resource name used in Summary.
func WrapListResult(results any, count int, noun string, maxBytes int, itemTruncated bool) (tools.Envelope, error) {
	data, byteTruncated := tools.TruncateForModel(results, maxBytes)
	truncated := itemTruncated || byteTruncated
	sum := fmt.Sprintf("%d %s", count, noun)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// ListAndSummarize is a generic helper to page, fetch, and map dynamic Kubernetes resources.
func ListAndSummarize[T any](
	ctx context.Context,
	deps tools.Deps,
	gvr schema.GroupVersionResource,
	namespace string,
	crdAbsentMsg string,
	noun string,
	mapItem func(unstructured.Unstructured) T,
) (tools.Envelope, error) {
	limit, pageSize := EffectiveLimit(deps)
	var results []T
	var itemTruncated bool
	opts := metav1.ListOptions{Limit: pageSize}

	for {
		list, env, ctxErr := ListDynamic(ctx, deps, gvr, namespace, opts, crdAbsentMsg)
		if ctxErr != nil {
			return tools.Envelope{}, ctxErr
		}
		if env != nil {
			return *env, nil
		}

		for _, item := range list.Items {
			if len(results) >= limit {
				itemTruncated = true
				break
			}
			results = append(results, mapItem(item))
		}
		if itemTruncated {
			break
		}

		if list.GetContinue() == "" {
			break
		}
		opts.Continue = list.GetContinue()
	}

	return WrapListResult(results, len(results), noun, deps.Limits.MaxToolBytes, itemTruncated)
}
