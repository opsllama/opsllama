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

package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// GetWorkloadStatusArgs holds the arguments for the k8s_get_workload_status tool.
type GetWorkloadStatusArgs struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
}

type workloadCondition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason,omitempty"`
	Message            string `json:"message,omitempty"`
	LastTransitionTime string `json:"last_transition_time,omitempty"`
}

// GetWorkloadStatusTool implements tools.Tool for k8s_get_workload_status.
type GetWorkloadStatusTool struct{}

// Name returns the tool identifier.
func (GetWorkloadStatusTool) Name() string { return "k8s_get_workload_status" }

// Description returns a short summary for the model.
func (GetWorkloadStatusTool) Description() string {
	return "Get replica/rollout status and conditions for a Deployment, DaemonSet, or StatefulSet."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetWorkloadStatusTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","minLength":1,"maxLength":63,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"},
			"kind":{"type":"string","enum":["Deployment","DaemonSet","StatefulSet"]},
			"name":{"type":"string","minLength":1,"maxLength":253}
		},
		"required":["namespace","kind","name"],
		"description":"Returns replica counts and a conditions array. Each condition has type, status (True/False/Unknown), reason, message, and last_transition_time. Key Deployment conditions: Available, Progressing (Progressing=False indicates a stuck rollout). Key DaemonSet condition: ReplicaFailure."
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetWorkloadStatusTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetWorkloadStatusArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONSummary, Error: err.Error()}
	}
	if a.Namespace == "" || a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and name are required"}
	}
	if env := validateNamespaceLabel(a.Namespace); env != nil {
		return nil, env
	}
	if env := validateDNS1123Subdomain("name", a.Name); env != nil {
		return nil, env
	}
	switch a.Kind {
	case "Deployment", "DaemonSet", "StatefulSet":
	default:
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "kind must be Deployment, DaemonSet, or StatefulSet"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetWorkloadStatusTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetWorkloadStatusArgs)
	type status struct {
		Kind              string              `json:"kind"`
		Namespace         string              `json:"namespace"`
		Name              string              `json:"name"`
		DesiredReplicas   int32               `json:"desired_replicas"`
		ReadyReplicas     int32               `json:"ready_replicas"`
		UpdatedReplicas   int32               `json:"updated_replicas"`
		AvailableReplicas int32               `json:"available_replicas"`
		Conditions        []workloadCondition `json:"conditions,omitempty"`
	}
	var s status
	s.Kind, s.Namespace, s.Name = a.Kind, a.Namespace, a.Name
	switch a.Kind {
	case "Deployment":
		d, err := deps.Kube.AppsV1().Deployments(a.Namespace).Get(ctx, a.Name, metav1.GetOptions{})
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		s.DesiredReplicas = derefInt32(d.Spec.Replicas)
		s.ReadyReplicas, s.UpdatedReplicas, s.AvailableReplicas = d.Status.ReadyReplicas, d.Status.UpdatedReplicas, d.Status.AvailableReplicas
		s.Conditions = collectConditions(d.Status.Conditions, func(c appsv1.DeploymentCondition) workloadCondition {
			return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
		})
	case "DaemonSet":
		d, err := deps.Kube.AppsV1().DaemonSets(a.Namespace).Get(ctx, a.Name, metav1.GetOptions{})
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		s.DesiredReplicas = d.Status.DesiredNumberScheduled
		s.ReadyReplicas = d.Status.NumberReady
		s.AvailableReplicas = d.Status.NumberAvailable
		s.UpdatedReplicas = d.Status.UpdatedNumberScheduled
		s.Conditions = collectConditions(d.Status.Conditions, func(c appsv1.DaemonSetCondition) workloadCondition {
			return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
		})
	case "StatefulSet":
		d, err := deps.Kube.AppsV1().StatefulSets(a.Namespace).Get(ctx, a.Name, metav1.GetOptions{})
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		s.DesiredReplicas = derefInt32(d.Spec.Replicas)
		s.ReadyReplicas = d.Status.ReadyReplicas
		s.UpdatedReplicas = d.Status.UpdatedReplicas
		s.AvailableReplicas = d.Status.AvailableReplicas
		s.Conditions = collectConditions(d.Status.Conditions, func(c appsv1.StatefulSetCondition) workloadCondition {
			return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
		})
	}
	data, _ := json.Marshal(s)
	unhealthy := countUnhealthyConditions(s.Conditions)
	sum := fmt.Sprintf("%s %s/%s: desired=%d ready=%d conditions=%d unhealthy=%d",
		a.Kind, a.Namespace, a.Name, s.DesiredReplicas, s.ReadyReplicas, len(s.Conditions), unhealthy)
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: json.RawMessage(data)}, nil
}

// negativePolarity holds condition types where Status=True indicates a problem.
var negativePolarity = map[string]bool{
	"ReplicaFailure": true,
}

func collectConditions[T any](in []T, extract func(T) workloadCondition) []workloadCondition {
	out := make([]workloadCondition, len(in))
	for i, c := range in {
		out[i] = extract(c)
	}
	return out
}

func mapCondition(typ, status, reason, message string, t time.Time) workloadCondition {
	return workloadCondition{
		Type:               typ,
		Status:             status,
		Reason:             reason,
		Message:            message,
		LastTransitionTime: formatOptionalTime(t),
	}
}

func countUnhealthyConditions(conds []workloadCondition) int {
	n := 0
	for _, c := range conds {
		if negativePolarity[c.Type] {
			if c.Status == "True" {
				n++
			}
		} else if c.Status == "False" || c.Status == "Unknown" {
			n++
		}
	}
	return n
}

func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func derefInt32(p *int32) int32 {
	if p == nil {
		return 0
	}
	return *p
}
