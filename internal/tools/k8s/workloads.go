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
	Cluster   string `json:"cluster,omitempty"`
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
	return json.RawMessage(schemaWorkloadRefRequired)
}

// Validate parses and validates raw JSON arguments.
func (GetWorkloadStatusTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[GetWorkloadStatusArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateWorkloadRef(a.Namespace, a.Kind, a.Name); env != nil {
		return nil, env
	}
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetWorkloadStatusTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetWorkloadStatusArgs)
	deps, env := deps.ForCluster(a.Cluster)
	if env != nil {
		return *env, nil
	}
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
	rep, err := getWorkloadReplicas(ctx, deps, a.Kind, a.Namespace, a.Name)
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	var s status
	s.Kind, s.Namespace, s.Name = a.Kind, a.Namespace, a.Name
	s.DesiredReplicas = rep.Desired
	s.ReadyReplicas = rep.Ready
	s.UpdatedReplicas = rep.Updated
	s.AvailableReplicas = rep.Available
	s.Conditions, err = getWorkloadConditions(ctx, deps, a.Kind, a.Namespace, a.Name)
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	data, _ := json.Marshal(s)
	unhealthy := countUnhealthyConditions(s.Conditions)
	sum := fmt.Sprintf("%s %s/%s: desired=%d ready=%d conditions=%d unhealthy=%d",
		a.Kind, a.Namespace, a.Name, s.DesiredReplicas, s.ReadyReplicas, len(s.Conditions), unhealthy)
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: json.RawMessage(data)}, nil
}

// getWorkloadConditions fetches only the conditions slice for a workload.
func getWorkloadConditions(ctx context.Context, deps tools.Deps, kind, ns, name string) ([]workloadCondition, error) {
	switch kind {
	case "Deployment":
		d, err := deps.Kube.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		return collectConditions(d.Status.Conditions, func(c appsv1.DeploymentCondition) workloadCondition {
			return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
		}), nil
	case "DaemonSet":
		d, err := deps.Kube.AppsV1().DaemonSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		return collectConditions(d.Status.Conditions, func(c appsv1.DaemonSetCondition) workloadCondition {
			return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
		}), nil
	case "StatefulSet":
		d, err := deps.Kube.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		return collectConditions(d.Status.Conditions, func(c appsv1.StatefulSetCondition) workloadCondition {
			return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
		}), nil
	default:
		return nil, nil
	}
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

// ListFailingWorkloadsArgs holds the arguments for the k8s_list_failing_workloads tool.
type ListFailingWorkloadsArgs struct {
	Namespace string `json:"namespace"`
	Limit     int    `json:"limit,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
}

type failingWorkload struct {
	Kind                string              `json:"kind"`
	Namespace           string              `json:"namespace"`
	Name                string              `json:"name"`
	DesiredReplicas     int32               `json:"desired_replicas"`
	ReadyReplicas       int32               `json:"ready_replicas"`
	UpdatedReplicas     int32               `json:"updated_replicas,omitempty"`
	UnhealthyConditions int                 `json:"unhealthy_conditions"`
	Conditions          []workloadCondition `json:"conditions,omitempty"`
}

// ListFailingWorkloadsTool implements tools.Tool for k8s_list_failing_workloads.
type ListFailingWorkloadsTool struct{}

// Name returns the tool identifier.
func (ListFailingWorkloadsTool) Name() string { return "k8s_list_failing_workloads" }

// Description returns a short summary for the model.
func (ListFailingWorkloadsTool) Description() string {
	return "List Deployments, StatefulSets, and DaemonSets that are not at desired replica count or carry a failed condition."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListFailingWorkloadsTool) Schema() json.RawMessage {
	return json.RawMessage(schemaListFailingWorkloads)
}

// Validate parses and validates raw JSON arguments.
func (ListFailingWorkloadsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[ListFailingWorkloadsArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateOptionalNamespaceAndLimit(a.Namespace, &a.Limit, 50, 500); env != nil {
		return nil, env
	}
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ListFailingWorkloadsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ListFailingWorkloadsArgs)
	deps, env := deps.ForCluster(a.Cluster)
	if env != nil {
		return *env, nil
	}
	failing, err := collectFailingWorkloads(ctx, deps, a.Namespace, a.Limit)
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	data, truncated := tools.TruncateForModel(failing, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("%d failing workload(s) in namespace %q", len(failing), coalesceNS(a.Namespace))
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

const workloadPageSize = 500

// paginateAndCollect pages through workload items using server-side pagination,
// applies extract to each item, and appends truthy results to result until limit is reached.
// list returns the raw items slice and the continue token for the next page.
func paginateAndCollect[T any](
	ctx context.Context,
	result *[]failingWorkload,
	limit int,
	list func(context.Context, metav1.ListOptions) ([]T, string, error),
	extract func(*T) (failingWorkload, bool),
) error {
	if len(*result) >= limit {
		return nil
	}
	opts := metav1.ListOptions{Limit: workloadPageSize}
	for {
		items, cont, err := list(ctx, opts)
		if err != nil {
			return err
		}
		for i := range items {
			fw, ok := extract(&items[i])
			if !ok {
				continue
			}
			*result = append(*result, fw)
			if len(*result) >= limit {
				return nil
			}
		}
		if cont == "" {
			break
		}
		opts.Continue = cont
	}
	return nil
}

// toFailingWorkload builds a failingWorkload from common fields and returns false
// (healthy) when ready >= desired and no conditions are unhealthy.
func toFailingWorkload(kind, ns, name string, desired, ready, updated int32, conds []workloadCondition) (failingWorkload, bool) {
	unhealthy := countUnhealthyConditions(conds)
	if ready >= desired && unhealthy == 0 {
		return failingWorkload{}, false
	}
	return failingWorkload{
		Kind:                kind,
		Namespace:           ns,
		Name:                name,
		DesiredReplicas:     desired,
		ReadyReplicas:       ready,
		UpdatedReplicas:     updated,
		UnhealthyConditions: unhealthy,
		Conditions:          conds,
	}, true
}

// collectFailingWorkloads lists Deployments, StatefulSets, and DaemonSets that are
// not at desired replica count or carry an unhealthy condition.
func collectFailingWorkloads(ctx context.Context, deps tools.Deps, ns string, limit int) ([]failingWorkload, error) {
	var result []failingWorkload

	if err := paginateAndCollect(
		ctx, &result, limit,
		func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.Deployment, string, error) {
			page, err := deps.Kube.AppsV1().Deployments(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return page.Items, page.Continue, nil
		},
		func(d *appsv1.Deployment) (failingWorkload, bool) {
			conds := collectConditions(d.Status.Conditions, func(c appsv1.DeploymentCondition) workloadCondition {
				return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
			})
			return toFailingWorkload("Deployment", d.Namespace, d.Name, derefInt32(d.Spec.Replicas), d.Status.ReadyReplicas, d.Status.UpdatedReplicas, conds)
		},
	); err != nil {
		return nil, err
	}

	if err := paginateAndCollect(
		ctx, &result, limit,
		func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.StatefulSet, string, error) {
			page, err := deps.Kube.AppsV1().StatefulSets(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return page.Items, page.Continue, nil
		},
		func(s *appsv1.StatefulSet) (failingWorkload, bool) {
			conds := collectConditions(s.Status.Conditions, func(c appsv1.StatefulSetCondition) workloadCondition {
				return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
			})
			return toFailingWorkload("StatefulSet", s.Namespace, s.Name, derefInt32(s.Spec.Replicas), s.Status.ReadyReplicas, s.Status.UpdatedReplicas, conds)
		},
	); err != nil {
		return nil, err
	}

	if err := paginateAndCollect(
		ctx, &result, limit,
		func(ctx context.Context, opts metav1.ListOptions) ([]appsv1.DaemonSet, string, error) {
			page, err := deps.Kube.AppsV1().DaemonSets(ns).List(ctx, opts)
			if err != nil {
				return nil, "", err
			}
			return page.Items, page.Continue, nil
		},
		func(d *appsv1.DaemonSet) (failingWorkload, bool) {
			conds := collectConditions(d.Status.Conditions, func(c appsv1.DaemonSetCondition) workloadCondition {
				return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
			})
			return toFailingWorkload("DaemonSet", d.Namespace, d.Name, d.Status.DesiredNumberScheduled, d.Status.NumberReady, d.Status.UpdatedNumberScheduled, conds)
		},
	); err != nil {
		return nil, err
	}

	return result, nil
}
