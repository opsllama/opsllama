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
	"encoding/json"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/devops-thiago/opsllama/internal/tools"
)

var (
	fluxKustomizationGVR = schema.GroupVersionResource{
		Group:    "kustomize.toolkit.fluxcd.io",
		Version:  "v1",
		Resource: "kustomizations",
	}
	fluxHelmReleaseGVR = schema.GroupVersionResource{
		Group:    "helm.toolkit.fluxcd.io",
		Version:  "v2",
		Resource: "helmreleases",
	}
)

// FluxListKustomizationsTool implements tools.Tool for flux_list_kustomizations.
type FluxListKustomizationsTool struct{}

// Name returns the tool identifier.
func (FluxListKustomizationsTool) Name() string { return "flux_list_kustomizations" }

// Description returns a short summary for the model.
func (FluxListKustomizationsTool) Description() string {
	return "List Flux Kustomization resources and their ready/suspended status. Requires --enable-flux."
}

// Schema returns the JSON Schema for the tool's arguments.
func (FluxListKustomizationsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Namespace to query (empty = all namespaces)"}
		},
		"required":[]
	}`)
}

// FluxListKustomizationsArgs holds the arguments for flux_list_kustomizations.
type FluxListKustomizationsArgs struct {
	Namespace string `json:"namespace"`
}

// Validate parses and validates raw JSON arguments.
func (FluxListKustomizationsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a FluxListKustomizationsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (FluxListKustomizationsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(FluxListKustomizationsArgs)

	type kustomizationSummary struct {
		Name                string `json:"name"`
		Namespace           string `json:"namespace"`
		Ready               string `json:"ready"`
		Suspended           bool   `json:"suspended"`
		SourceRefKind       string `json:"source_ref_kind"`
		SourceRefName       string `json:"source_ref_name"`
		Path                string `json:"path"`
		LastAppliedRevision string `json:"last_applied_revision"`
		Message             string `json:"message"`
	}

	limit := deps.Limits.MaxItems
	if limit <= 0 {
		limit = 100
	}
	pageSize := int64(limit)

	var results []kustomizationSummary
	var itemTruncated bool
	opts := metav1.ListOptions{Limit: pageSize}

	for {
		list, env, ctxErr := listDynamic(ctx, deps, fluxKustomizationGVR, a.Namespace, opts)
		if ctxErr != nil {
			return tools.Envelope{}, ctxErr
		}
		if env != nil {
			if env.Outcome == tools.OutcomeNotFound {
				env.Summary = "Flux Kustomization CRD not installed"
			}
			return *env, nil
		}

		for _, item := range list.Items {
			spec, _ := nestedMap(item.Object, "spec")
			status, _ := nestedMap(item.Object, "status")
			sourceRef, _ := nestedMap(spec, "sourceRef")

			suspended := false
			if v, ok := spec["suspend"]; ok {
				suspended, _ = v.(bool)
			}

			results = append(results, kustomizationSummary{
				Name:                item.GetName(),
				Namespace:           item.GetNamespace(),
				Ready:               readyCondition(status),
				Suspended:           suspended,
				SourceRefKind:       strField(sourceRef, "kind"),
				SourceRefName:       strField(sourceRef, "name"),
				Path:                strField(spec, "path"),
				LastAppliedRevision: strField(status, "lastAppliedRevision"),
				Message:             conditionMessage(status),
			})
		}

		if list.GetContinue() == "" {
			break
		}
		if len(results) >= limit {
			itemTruncated = true
			break
		}
		opts.Continue = list.GetContinue()
	}

	data, byteTruncated := tools.TruncateForModel(results, deps.Limits.MaxToolBytes)
	truncated := itemTruncated || byteTruncated
	sum := fmt.Sprintf("%d Flux Kustomization(s)", len(results))
	if truncated {
		sum += " (output truncated)"
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// FluxListHelmReleasesTool implements tools.Tool for flux_list_helmreleases.
type FluxListHelmReleasesTool struct{}

// Name returns the tool identifier.
func (FluxListHelmReleasesTool) Name() string { return "flux_list_helmreleases" }

// Description returns a short summary for the model.
func (FluxListHelmReleasesTool) Description() string {
	return "List Flux HelmRelease resources and their ready/suspended status. Requires --enable-flux."
}

// Schema returns the JSON Schema for the tool's arguments.
func (FluxListHelmReleasesTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Namespace to query (empty = all namespaces)"}
		},
		"required":[]
	}`)
}

// FluxListHelmReleasesArgs holds the arguments for flux_list_helmreleases.
type FluxListHelmReleasesArgs struct {
	Namespace string `json:"namespace"`
}

// Validate parses and validates raw JSON arguments.
func (FluxListHelmReleasesTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a FluxListHelmReleasesArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (FluxListHelmReleasesTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(FluxListHelmReleasesArgs)

	type helmReleaseSummary struct {
		Name                string `json:"name"`
		Namespace           string `json:"namespace"`
		Ready               string `json:"ready"`
		Suspended           bool   `json:"suspended"`
		Chart               string `json:"chart"`
		SourceRefKind       string `json:"source_ref_kind"`
		SourceRefName       string `json:"source_ref_name"`
		LastAppliedRevision string `json:"last_applied_revision"`
		Message             string `json:"message"`
	}

	limit := deps.Limits.MaxItems
	if limit <= 0 {
		limit = 100
	}
	pageSize := int64(limit)

	var results []helmReleaseSummary
	var itemTruncated bool
	opts := metav1.ListOptions{Limit: pageSize}

	for {
		list, env, ctxErr := listDynamic(ctx, deps, fluxHelmReleaseGVR, a.Namespace, opts)
		if ctxErr != nil {
			return tools.Envelope{}, ctxErr
		}
		if env != nil {
			if env.Outcome == tools.OutcomeNotFound {
				env.Summary = "Flux HelmRelease CRD not installed"
			}
			return *env, nil
		}

		for _, item := range list.Items {
			spec, _ := nestedMap(item.Object, "spec")
			status, _ := nestedMap(item.Object, "status")
			chartSpec, _ := nestedMap(spec, "chart")
			chartSpecInner, _ := nestedMap(chartSpec, "spec")
			sourceRef, _ := nestedMap(chartSpecInner, "sourceRef")

			suspended := false
			if v, ok := spec["suspend"]; ok {
				suspended, _ = v.(bool)
			}

			results = append(results, helmReleaseSummary{
				Name:                item.GetName(),
				Namespace:           item.GetNamespace(),
				Ready:               readyCondition(status),
				Suspended:           suspended,
				Chart:               strField(chartSpecInner, "chart"),
				SourceRefKind:       strField(sourceRef, "kind"),
				SourceRefName:       strField(sourceRef, "name"),
				LastAppliedRevision: strField(status, "lastAppliedRevision"),
				Message:             conditionMessage(status),
			})
		}

		if list.GetContinue() == "" {
			break
		}
		if len(results) >= limit {
			itemTruncated = true
			break
		}
		opts.Continue = list.GetContinue()
	}

	data, byteTruncated := tools.TruncateForModel(results, deps.Limits.MaxToolBytes)
	truncated := itemTruncated || byteTruncated
	sum := fmt.Sprintf("%d Flux HelmRelease(s)", len(results))
	if truncated {
		sum += " (output truncated)"
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// readyCondition extracts the "Ready" condition status from a Flux status block.
func readyCondition(status map[string]any) string {
	if status == nil {
		return ""
	}
	conditions, ok := status["conditions"].([]any)
	if !ok {
		return ""
	}
	for _, c := range conditions {
		cond, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if strField(cond, "type") == "Ready" {
			return strField(cond, "status")
		}
	}
	return ""
}

// conditionMessage extracts the message from the Ready condition in a Flux status block.
// Returns an empty string if the Ready condition is absent.
func conditionMessage(status map[string]any) string {
	if status == nil {
		return ""
	}
	conditions, ok := status["conditions"].([]any)
	if !ok {
		return ""
	}
	for _, c := range conditions {
		cond, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if strField(cond, "type") == "Ready" {
			return strField(cond, "message")
		}
	}
	return ""
}
