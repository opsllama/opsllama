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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/k8s/crd"
)

var argoAppGVR = schema.GroupVersionResource{
	Group:    "argoproj.io",
	Version:  "v1alpha1",
	Resource: "applications",
}

// ArgoListAppsTool implements tools.Tool for argo_list_apps.
type ArgoListAppsTool struct{}

// Name returns the tool identifier.
func (ArgoListAppsTool) Name() string { return "argo_list_apps" }

// Description returns a short summary for the model.
func (ArgoListAppsTool) Description() string {
	return "List Argo CD applications and their sync/health status. Requires --enable-argocd."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ArgoListAppsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Argo CD namespace (empty = all namespaces)"},
			"cluster":{"type":"string","description":"Cluster name to target; omit for primary cluster","maxLength":253}
		},
		"required":[]
	}`)
}

// ArgoListAppsArgs holds the arguments for argo_list_apps.
type ArgoListAppsArgs struct {
	Namespace string `json:"namespace"`
	Cluster   string `json:"cluster,omitempty"`
}

// Validate parses and validates raw JSON arguments.
func (ArgoListAppsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ArgoListAppsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ArgoListAppsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ArgoListAppsArgs)
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

	type appSummary struct {
		Name          string `json:"name"`
		Namespace     string `json:"namespace"`
		Project       string `json:"project"`
		SyncStatus    string `json:"sync_status"`
		HealthStatus  string `json:"health_status"`
		DestServer    string `json:"dest_server"`
		DestNamespace string `json:"dest_namespace"`
	}

	return crd.ListAndSummarize(
		ctx, deps, argoAppGVR, a.Namespace,
		"Argo CD Application CRD not installed", "Argo CD application(s)",
		func(item unstructured.Unstructured) appSummary {
			spec, _ := crd.NestedMap(item.Object, "spec")
			status, _ := crd.NestedMap(item.Object, "status")
			sync, _ := crd.NestedMap(status, "sync")
			health, _ := crd.NestedMap(status, "health")
			dest, _ := crd.NestedMap(spec, "destination")

			return appSummary{
				Name:          item.GetName(),
				Namespace:     item.GetNamespace(),
				Project:       crd.StrField(spec, "project"),
				SyncStatus:    crd.StrField(sync, "status"),
				HealthStatus:  crd.StrField(health, "status"),
				DestServer:    crd.StrField(dest, "server"),
				DestNamespace: crd.StrField(dest, "namespace"),
			}
		},
	)
}

// ArgoGetAppTool implements tools.Tool for argo_get_app.
type ArgoGetAppTool struct{}

// Name returns the tool identifier.
func (ArgoGetAppTool) Name() string { return "argo_get_app" }

// Description returns a short summary for the model.
func (ArgoGetAppTool) Description() string {
	return "Get detailed sync status, resource health, and recent sync history for an Argo CD application. Requires --enable-argocd."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ArgoGetAppTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","minLength":1,"maxLength":63,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"},
			"name":{"type":"string","minLength":1,"maxLength":253},
			"cluster":{"type":"string","description":"Cluster name to target; omit for primary cluster","maxLength":253}
		},
		"required":["namespace","name"]
	}`)
}

// ArgoGetAppArgs holds the arguments for argo_get_app.
type ArgoGetAppArgs struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Cluster   string `json:"cluster,omitempty"`
}

// Validate parses and validates raw JSON arguments.
func (ArgoGetAppTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ArgoGetAppArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.Namespace == "" || a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and name are required"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ArgoGetAppTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ArgoGetAppArgs)
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

	obj, env, ctxErr := crd.GetDynamic(ctx, deps, argoAppGVR, a.Namespace, a.Name, "Argo CD Application CRD not installed")
	if ctxErr != nil {
		return tools.Envelope{}, ctxErr
	}
	if env != nil {
		return *env, nil
	}

	raw, marshalErr := json.Marshal(obj.Object)
	if marshalErr != nil {
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: "failed to marshal app", Error: marshalErr.Error()}, nil
	}

	data, truncated := tools.TruncateForModel(json.RawMessage(raw), deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("Argo CD app %s/%s", a.Namespace, a.Name)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}
