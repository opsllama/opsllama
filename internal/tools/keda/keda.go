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

package keda

import (
	"context"
	"encoding/json"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/devops-thiago/opsllama/internal/tools"
)

var (
	scaledObjectGVR = schema.GroupVersionResource{
		Group:    "keda.sh",
		Version:  "v1alpha1",
		Resource: "scaledobjects",
	}
	scaledJobGVR = schema.GroupVersionResource{
		Group:    "keda.sh",
		Version:  "v1alpha1",
		Resource: "scaledjobs",
	}
)

const errInvalidJSON = "invalid JSON"

// ListScaledObjectsTool implements tools.Tool for keda_list_scaledobjects.
type ListScaledObjectsTool struct{}

// Name returns the tool identifier.
func (ListScaledObjectsTool) Name() string { return "keda_list_scaledobjects" }

// Description returns a short summary for the model.
func (ListScaledObjectsTool) Description() string {
	return "List KEDA ScaledObjects and their conditions, replica counts, and scaling status. Requires --enable-keda."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListScaledObjectsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Kubernetes namespace (empty = all namespaces)"}
		},
		"required":[]
	}`)
}

// ListScaledObjectsArgs holds the arguments for keda_list_scaledobjects.
type ListScaledObjectsArgs struct {
	Namespace string `json:"namespace"`
}

// Validate parses and validates raw JSON arguments.
func (ListScaledObjectsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ListScaledObjectsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ListScaledObjectsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ListScaledObjectsArgs)

	type scaledObjectSummary struct {
		Name            string      `json:"name"`
		Namespace       string      `json:"namespace"`
		MinReplicas     int64       `json:"min_replicas"`
		MaxReplicas     int64       `json:"max_replicas"`
		CurrentReplicas int64       `json:"current_replicas"`
		DesiredReplicas int64       `json:"desired_replicas"`
		Conditions      []condition `json:"conditions,omitempty"`
	}

	return listAndSummarize(
		ctx, deps, scaledObjectGVR, a.Namespace,
		"KEDA ScaledObject CRD not installed", "KEDA ScaledObject(s)",
		func(item unstructured.Unstructured) scaledObjectSummary {
			spec, _ := nestedMap(item.Object, "spec")
			status, _ := nestedMap(item.Object, "status")
			return scaledObjectSummary{
				Name:            item.GetName(),
				Namespace:       item.GetNamespace(),
				MinReplicas:     int64Field(spec, "minReplicaCount"),
				MaxReplicas:     int64Field(spec, "maxReplicaCount"),
				CurrentReplicas: int64Field(status, "currentReplicas"),
				DesiredReplicas: int64Field(status, "desiredReplicas"),
				Conditions:      allConditions(status),
			}
		},
	)
}

// ListScaledJobsTool implements tools.Tool for keda_list_scaledjobs.
type ListScaledJobsTool struct{}

// Name returns the tool identifier.
func (ListScaledJobsTool) Name() string { return "keda_list_scaledjobs" }

// Description returns a short summary for the model.
func (ListScaledJobsTool) Description() string {
	return "List KEDA ScaledJobs and their conditions and last active time. Requires --enable-keda."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListScaledJobsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Kubernetes namespace (empty = all namespaces)"}
		},
		"required":[]
	}`)
}

// ListScaledJobsArgs holds the arguments for keda_list_scaledjobs.
type ListScaledJobsArgs struct {
	Namespace string `json:"namespace"`
}

// Validate parses and validates raw JSON arguments.
func (ListScaledJobsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ListScaledJobsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ListScaledJobsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ListScaledJobsArgs)

	type scaledJobSummary struct {
		Name           string      `json:"name"`
		Namespace      string      `json:"namespace"`
		LastActiveTime string      `json:"last_active_time,omitempty"`
		Conditions     []condition `json:"conditions,omitempty"`
	}

	return listAndSummarize(
		ctx, deps, scaledJobGVR, a.Namespace,
		"KEDA ScaledJob CRD not installed", "KEDA ScaledJob(s)",
		func(item unstructured.Unstructured) scaledJobSummary {
			status, _ := nestedMap(item.Object, "status")
			return scaledJobSummary{
				Name:           item.GetName(),
				Namespace:      item.GetNamespace(),
				LastActiveTime: strField(status, "lastActiveTime"),
				Conditions:     allConditions(status),
			}
		},
	)
}

// listAndSummarize is a generic helper to page, fetch, and map dynamic Kubernetes resources.
func listAndSummarize[T any](
	ctx context.Context,
	deps tools.Deps,
	gvr schema.GroupVersionResource,
	namespace string,
	crdAbsentMsg string,
	noun string,
	mapItem func(unstructured.Unstructured) T,
) (tools.Envelope, error) {
	limit, pageSize := effectiveLimit(deps)
	var results []T
	var itemTruncated bool
	opts := metav1.ListOptions{Limit: pageSize}

	for {
		list, env, ctxErr := listDynamic(ctx, deps, gvr, namespace, opts, crdAbsentMsg)
		if ctxErr != nil {
			return tools.Envelope{}, ctxErr
		}
		if env != nil {
			return *env, nil
		}

		for _, item := range list.Items {
			results = append(results, mapItem(item))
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

	return wrapListResult(results, len(results), noun, deps.Limits.MaxToolBytes, itemTruncated)
}

// GetScaledObjectTool implements tools.Tool for keda_get_scaledobject.
type GetScaledObjectTool struct{}

// Name returns the tool identifier.
func (GetScaledObjectTool) Name() string { return "keda_get_scaledobject" }

// Description returns a short summary for the model.
func (GetScaledObjectTool) Description() string {
	return "Get full detail for a KEDA ScaledObject: triggers, replica bounds, conditions, and fallback config. Requires --enable-keda."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetScaledObjectTool) Schema() json.RawMessage {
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

// GetScaledObjectArgs holds the arguments for keda_get_scaledobject.
type GetScaledObjectArgs struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// Validate parses and validates raw JSON arguments.
func (GetScaledObjectTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetScaledObjectArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	if a.Namespace == "" || a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and name are required"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetScaledObjectTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetScaledObjectArgs)

	obj, env, ctxErr := getDynamic(ctx, deps, scaledObjectGVR, a.Namespace, a.Name, "KEDA ScaledObject CRD not installed")
	if ctxErr != nil {
		return tools.Envelope{}, ctxErr
	}
	if env != nil {
		return *env, nil
	}

	spec, _ := nestedMap(obj.Object, "spec")
	status, _ := nestedMap(obj.Object, "status")
	fallbackSpec, _ := nestedMap(spec, "fallback")

	type triggerSummary struct {
		Type     string `json:"type"`
		Name     string `json:"name,omitempty"`
		Metadata string `json:"metadata,omitempty"`
	}

	var triggers []triggerSummary
	if raw, ok := spec["triggers"].([]any); ok {
		for _, t := range raw {
			tm, ok := t.(map[string]any)
			if !ok {
				continue
			}
			tr := triggerSummary{
				Type: strField(tm, "type"),
				Name: strField(tm, "name"),
			}
			if meta, ok := tm["metadata"].(map[string]any); ok {
				b, _ := json.Marshal(meta)
				tr.Metadata = tools.ScrubRedact(string(b))
			}
			triggers = append(triggers, tr)
		}
	}

	type detail struct {
		Name             string           `json:"name"`
		Namespace        string           `json:"namespace"`
		MinReplicas      int64            `json:"min_replicas"`
		MaxReplicas      int64            `json:"max_replicas"`
		FallbackReplicas int64            `json:"fallback_replicas,omitempty"`
		PollingInterval  int64            `json:"polling_interval_seconds,omitempty"`
		CooldownPeriod   int64            `json:"cooldown_period_seconds,omitempty"`
		CurrentReplicas  int64            `json:"current_replicas"`
		DesiredReplicas  int64            `json:"desired_replicas"`
		Triggers         []triggerSummary `json:"triggers,omitempty"`
		Conditions       []condition      `json:"conditions,omitempty"`
	}

	d := detail{
		Name:             obj.GetName(),
		Namespace:        obj.GetNamespace(),
		MinReplicas:      int64Field(spec, "minReplicaCount"),
		MaxReplicas:      int64Field(spec, "maxReplicaCount"),
		FallbackReplicas: int64Field(fallbackSpec, "replicas"),
		PollingInterval:  int64Field(spec, "pollingInterval"),
		CooldownPeriod:   int64Field(spec, "cooldownPeriod"),
		CurrentReplicas:  int64Field(status, "currentReplicas"),
		DesiredReplicas:  int64Field(status, "desiredReplicas"),
		Triggers:         triggers,
		Conditions:       allConditions(status),
	}

	data, truncated := tools.TruncateForModel(d, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("KEDA ScaledObject %s/%s", a.Namespace, a.Name)
	if truncated {
		sum += " (output truncated)"
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}
