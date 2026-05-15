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
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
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
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Argo CD namespace (empty = all namespaces)"}
		},
		"required":[]
	}`)
}

// ArgoListAppsArgs holds the arguments for argo_list_apps.
type ArgoListAppsArgs struct {
	Namespace string `json:"namespace"`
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

	type appSummary struct {
		Name          string `json:"name"`
		Namespace     string `json:"namespace"`
		Project       string `json:"project"`
		SyncStatus    string `json:"sync_status"`
		HealthStatus  string `json:"health_status"`
		DestServer    string `json:"dest_server"`
		DestNamespace string `json:"dest_namespace"`
	}

	limit, pageSize := effectiveLimit(deps)

	var results []appSummary
	var itemTruncated bool
	opts := metav1.ListOptions{Limit: pageSize}

	for {
		list, env, ctxErr := listDynamic(ctx, deps, argoAppGVR, a.Namespace, opts)
		if ctxErr != nil {
			return tools.Envelope{}, ctxErr
		}
		if env != nil {
			if env.Outcome == tools.OutcomeNotFound {
				env.Summary = "Argo CD Application CRD not installed"
			}
			return *env, nil
		}

		for _, item := range list.Items {
			spec, _ := nestedMap(item.Object, "spec")
			status, _ := nestedMap(item.Object, "status")
			sync, _ := nestedMap(status, "sync")
			health, _ := nestedMap(status, "health")
			dest, _ := nestedMap(spec, "destination")

			results = append(results, appSummary{
				Name:          item.GetName(),
				Namespace:     item.GetNamespace(),
				Project:       strField(spec, "project"),
				SyncStatus:    strField(sync, "status"),
				HealthStatus:  strField(health, "status"),
				DestServer:    strField(dest, "server"),
				DestNamespace: strField(dest, "namespace"),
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

	return wrapListResult(results, len(results), "Argo CD application(s)", deps.Limits.MaxToolBytes, itemTruncated)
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
			"name":{"type":"string","minLength":1,"maxLength":253}
		},
		"required":["namespace","name"]
	}`)
}

// ArgoGetAppArgs holds the arguments for argo_get_app.
type ArgoGetAppArgs struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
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

	result, err := withKubeBreaker(deps, func() (any, error) {
		return deps.Dynamic.Resource(argoAppGVR).Namespace(a.Namespace).Get(ctx, a.Name, metav1.GetOptions{})
	})
	if err != nil {
		if guard.IsOpenCircuit(err) {
			return tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}, nil
		}
		env, ctxErr := tools.TryMapKubeError(err)
		if ctxErr != nil {
			return tools.Envelope{}, ctxErr
		}
		if env.Outcome == tools.OutcomeNotFound && strings.Contains(err.Error(), "could not find the requested resource") {
			env.Summary = "Argo CD Application CRD not installed"
		}
		return env, nil
	}

	obj := result.(*unstructured.Unstructured)
	raw, marshalErr := json.Marshal(obj.Object)
	if marshalErr != nil {
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: "failed to marshal app", Error: marshalErr.Error()}, nil
	}

	data, truncated := tools.TruncateForModel(json.RawMessage(raw), deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("Argo CD app %s/%s", a.Namespace, a.Name)
	if truncated {
		sum += " (output truncated)"
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}
