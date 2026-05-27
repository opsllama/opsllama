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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/k8s/crd"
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
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Namespace to query (empty = all namespaces)"},
			"cluster":{"type":"string","description":"Cluster name to target; omit for primary cluster","maxLength":253}
		},
		"required":[]
	}`)
}

// FluxListKustomizationsArgs holds the arguments for flux_list_kustomizations.
type FluxListKustomizationsArgs struct {
	Namespace string `json:"namespace"`
	Cluster   string `json:"cluster,omitempty"`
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
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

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

	return crd.ListAndSummarize(
		ctx, deps, fluxKustomizationGVR, a.Namespace,
		"Flux Kustomization CRD not installed", "Flux Kustomization(s)",
		func(item unstructured.Unstructured) kustomizationSummary {
			spec, _ := crd.NestedMap(item.Object, "spec")
			status, _ := crd.NestedMap(item.Object, "status")
			sourceRef, _ := crd.NestedMap(spec, "sourceRef")

			suspended := false
			if v, ok := spec["suspend"]; ok {
				suspended, _ = v.(bool)
			}

			ready, msg := readyFields(status)
			return kustomizationSummary{
				Name:                item.GetName(),
				Namespace:           item.GetNamespace(),
				Ready:               ready,
				Suspended:           suspended,
				SourceRefKind:       crd.StrField(sourceRef, "kind"),
				SourceRefName:       crd.StrField(sourceRef, "name"),
				Path:                crd.StrField(spec, "path"),
				LastAppliedRevision: crd.StrField(status, "lastAppliedRevision"),
				Message:             msg,
			}
		},
	)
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
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Namespace to query (empty = all namespaces)"},
			"cluster":{"type":"string","description":"Cluster name to target; omit for primary cluster","maxLength":253}
		},
		"required":[]
	}`)
}

// FluxListHelmReleasesArgs holds the arguments for flux_list_helmreleases.
type FluxListHelmReleasesArgs struct {
	Namespace string `json:"namespace"`
	Cluster   string `json:"cluster,omitempty"`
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
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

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

	return crd.ListAndSummarize(
		ctx, deps, fluxHelmReleaseGVR, a.Namespace,
		"Flux HelmRelease CRD not installed", "Flux HelmRelease(s)",
		func(item unstructured.Unstructured) helmReleaseSummary {
			spec, _ := crd.NestedMap(item.Object, "spec")
			status, _ := crd.NestedMap(item.Object, "status")
			chartSpec, _ := crd.NestedMap(spec, "chart")
			chartSpecInner, _ := crd.NestedMap(chartSpec, "spec")
			sourceRef, _ := crd.NestedMap(chartSpecInner, "sourceRef")

			suspended := false
			if v, ok := spec["suspend"]; ok {
				suspended, _ = v.(bool)
			}

			ready, msg := readyFields(status)
			return helmReleaseSummary{
				Name:                item.GetName(),
				Namespace:           item.GetNamespace(),
				Ready:               ready,
				Suspended:           suspended,
				Chart:               crd.StrField(chartSpecInner, "chart"),
				SourceRefKind:       crd.StrField(sourceRef, "kind"),
				SourceRefName:       crd.StrField(sourceRef, "name"),
				LastAppliedRevision: crd.StrField(status, "lastAppliedRevision"),
				Message:             msg,
			}
		},
	)
}
