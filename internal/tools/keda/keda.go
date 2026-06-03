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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/k8s/crd"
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
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Kubernetes namespace (empty = all namespaces)"},
			"cluster":{"type":"string","description":"Cluster name to target; omit for primary cluster","maxLength":253}
		},
		"required":[]
	}`)
}

// ListScaledObjectsArgs holds the arguments for keda_list_scaledobjects.
type ListScaledObjectsArgs struct {
	Namespace string `json:"namespace"`
	Cluster   string `json:"cluster,omitempty"`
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
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

	type scaledObjectSummary struct {
		Name            string      `json:"name"`
		Namespace       string      `json:"namespace"`
		MinReplicas     int64       `json:"min_replicas"`
		MaxReplicas     int64       `json:"max_replicas"`
		CurrentReplicas int64       `json:"current_replicas"`
		DesiredReplicas int64       `json:"desired_replicas"`
		Conditions      []condition `json:"conditions,omitempty"`
	}

	return crd.ListAndSummarize(
		ctx, deps, scaledObjectGVR, a.Namespace,
		"KEDA ScaledObject CRD not installed", "KEDA ScaledObject(s)",
		func(item unstructured.Unstructured) scaledObjectSummary {
			spec, _ := crd.NestedMap(item.Object, "spec")
			status, _ := crd.NestedMap(item.Object, "status")
			return scaledObjectSummary{
				Name:            item.GetName(),
				Namespace:       item.GetNamespace(),
				MinReplicas:     crd.Int64Field(spec, "minReplicaCount"),
				MaxReplicas:     crd.Int64Field(spec, "maxReplicaCount"),
				CurrentReplicas: crd.Int64Field(status, "currentReplicas"),
				DesiredReplicas: crd.Int64Field(status, "desiredReplicas"),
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
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Kubernetes namespace (empty = all namespaces)"},
			"cluster":{"type":"string","description":"Cluster name to target; omit for primary cluster","maxLength":253}
		},
		"required":[]
	}`)
}

// ListScaledJobsArgs holds the arguments for keda_list_scaledjobs.
type ListScaledJobsArgs struct {
	Namespace string `json:"namespace"`
	Cluster   string `json:"cluster,omitempty"`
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
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

	type scaledJobSummary struct {
		Name           string      `json:"name"`
		Namespace      string      `json:"namespace"`
		LastActiveTime string      `json:"last_active_time,omitempty"`
		Conditions     []condition `json:"conditions,omitempty"`
	}

	return crd.ListAndSummarize(
		ctx, deps, scaledJobGVR, a.Namespace,
		"KEDA ScaledJob CRD not installed", "KEDA ScaledJob(s)",
		func(item unstructured.Unstructured) scaledJobSummary {
			status, _ := crd.NestedMap(item.Object, "status")
			return scaledJobSummary{
				Name:           item.GetName(),
				Namespace:      item.GetNamespace(),
				LastActiveTime: crd.StrField(status, "lastActiveTime"),
				Conditions:     allConditions(status),
			}
		},
	)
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
			"name":{"type":"string","minLength":1,"maxLength":253},
			"cluster":{"type":"string","description":"Cluster name to target; omit for primary cluster","maxLength":253}
		},
		"required":["namespace","name"]
	}`)
}

// GetScaledObjectArgs holds the arguments for keda_get_scaledobject.
type GetScaledObjectArgs struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Cluster   string `json:"cluster,omitempty"`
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
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

	obj, env, ctxErr := crd.GetDynamic(ctx, deps, scaledObjectGVR, a.Namespace, a.Name, "KEDA ScaledObject CRD not installed")
	if ctxErr != nil {
		return tools.Envelope{}, ctxErr
	}
	if env != nil {
		return *env, nil
	}

	spec, _ := crd.NestedMap(obj.Object, "spec")
	status, _ := crd.NestedMap(obj.Object, "status")
	fallbackSpec, _ := crd.NestedMap(spec, "fallback")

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
				Type: crd.StrField(tm, "type"),
				Name: crd.StrField(tm, "name"),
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
		MinReplicas:      crd.Int64Field(spec, "minReplicaCount"),
		MaxReplicas:      crd.Int64Field(spec, "maxReplicaCount"),
		FallbackReplicas: crd.Int64Field(fallbackSpec, "replicas"),
		PollingInterval:  crd.Int64Field(spec, "pollingInterval"),
		CooldownPeriod:   crd.Int64Field(spec, "cooldownPeriod"),
		CurrentReplicas:  crd.Int64Field(status, "currentReplicas"),
		DesiredReplicas:  crd.Int64Field(status, "desiredReplicas"),
		Triggers:         triggers,
		Conditions:       allConditions(status),
	}

	data, truncated := tools.TruncateForModel(d, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("KEDA ScaledObject %s/%s", a.Namespace, a.Name)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}
