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
	"errors"
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devops-thiago/opsllama/internal/tools"
)

const maxSampleNames = 10

// ClusterOverviewArgs holds the arguments for the k8s_cluster_overview tool.
type ClusterOverviewArgs struct {
	Namespace string `json:"namespace"`
}

// ClusterOverviewTool implements tools.Tool for k8s_cluster_overview.
type ClusterOverviewTool struct{}

// Name returns the tool identifier.
func (ClusterOverviewTool) Name() string { return "k8s_cluster_overview" }

// Description returns a short summary for the model.
func (ClusterOverviewTool) Description() string {
	return "Get a high-level summary of the cluster health (or specific namespace): aggregate status counts and names of degraded nodes, workloads, and pods, plus warning event counts."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ClusterOverviewTool) Schema() json.RawMessage {
	return json.RawMessage(schemaOptionalNamespaceOnly)
}

// Validate parses and validates raw JSON arguments.
func (ClusterOverviewTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[ClusterOverviewArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateOptionalNamespaceLabel(a.Namespace); env != nil {
		return nil, env
	}
	return a, nil
}

var errLimitReached = fmt.Errorf("limit reached")

// ClusterOverview holds high-level aggregated health data for the cluster or namespace.
type ClusterOverview struct {
	Namespace string            `json:"namespace,omitempty"`
	Nodes     NodesOverview     `json:"nodes"`
	Workloads WorkloadsOverview `json:"workloads"`
	Pods      PodsOverview      `json:"pods"`
	Events    EventsOverview    `json:"events"`
}

// NodesOverview holds summary information about Kubernetes node counts and health.
type NodesOverview struct {
	TotalCount     int      `json:"total_count"`
	HealthyCount   int      `json:"healthy_count"`
	UnhealthyCount int      `json:"unhealthy_count"`
	UnhealthyNodes []string `json:"unhealthy_nodes,omitempty"`
	Truncated      bool     `json:"truncated,omitempty"`
}

// WorkloadsOverview holds health aggregates for Deployments, StatefulSets, and DaemonSets.
type WorkloadsOverview struct {
	Deployments  WorkloadHealth `json:"deployments"`
	StatefulSets WorkloadHealth `json:"stateful_sets"`
	DaemonSets   WorkloadHealth `json:"daemon_sets"`
}

// WorkloadHealth represents aggregate counts of healthy and degraded workloads of a specific workload kind.
type WorkloadHealth struct {
	TotalCount    int      `json:"total_count"`
	HealthyCount  int      `json:"healthy_count"`
	DegradedCount int      `json:"degraded_count"`
	DegradedList  []string `json:"degraded_list,omitempty"`
	Truncated     bool     `json:"truncated,omitempty"`
}

// PodsOverview holds aggregates of pod status counts and lists of unhealthy pods.
type PodsOverview struct {
	TotalCount     int      `json:"total_count"`
	RunningCount   int      `json:"running_count"`
	PendingCount   int      `json:"pending_count"`
	FailedCount    int      `json:"failed_count"`
	SucceededCount int      `json:"succeeded_count"`
	UnknownCount   int      `json:"unknown_count"`
	UnhealthyCount int      `json:"unhealthy_count"`
	UnhealthyList  []string `json:"unhealthy_list,omitempty"`
	Truncated      bool     `json:"truncated,omitempty"`
}

// EventsOverview holds warning event aggregates.
type EventsOverview struct {
	WarningCount int  `json:"warning_count"`
	Truncated    bool `json:"truncated,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (t ClusterOverviewTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ClusterOverviewArgs)
	var overview ClusterOverview
	overview.Namespace = a.Namespace

	limit := effectiveLimit(deps)
	pageSize := int64(limit)
	if pageSize > resourcePageSize {
		pageSize = resourcePageSize
	}

	// 1. Gather Nodes health
	var nodesLimitReached bool
	err := paginateListWithPageSize(
		pageSize,
		func(opts metav1.ListOptions) (*corev1.NodeList, error) {
			if nodesLimitReached {
				return nil, errLimitReached
			}
			return deps.Kube.CoreV1().Nodes().List(ctx, opts)
		},
		func(l *corev1.NodeList) string { return l.Continue },
		func(l *corev1.NodeList) {
			for i := range l.Items {
				if overview.Nodes.TotalCount >= limit {
					nodesLimitReached = true
					overview.Nodes.Truncated = true
					break
				}
				n := &l.Items[i]
				overview.Nodes.TotalCount++

				isHealthy := true
				for _, c := range n.Status.Conditions {
					if c.Type == corev1.NodeReady {
						if c.Status != corev1.ConditionTrue {
							isHealthy = false
						}
					} else {
						// Pressure/failure conditions (OutOfDisk, MemoryPressure, DiskPressure, PIDPressure, NetworkUnavailable)
						if c.Status == corev1.ConditionTrue {
							isHealthy = false
						}
					}
				}

				if isHealthy {
					overview.Nodes.HealthyCount++
				} else {
					overview.Nodes.UnhealthyCount++
					if len(overview.Nodes.UnhealthyNodes) < maxSampleNames {
						overview.Nodes.UnhealthyNodes = append(overview.Nodes.UnhealthyNodes, n.Name)
					}
				}
			}
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return tools.TryMapKubeError(err)
	}

	// 2. Gather Workloads health
	// 2.1 Deployments
	var deplLimitReached bool
	err = paginateListWithPageSize(
		pageSize,
		func(opts metav1.ListOptions) (*appsv1.DeploymentList, error) {
			if deplLimitReached {
				return nil, errLimitReached
			}
			return deps.Kube.AppsV1().Deployments(a.Namespace).List(ctx, opts)
		},
		func(l *appsv1.DeploymentList) string { return l.Continue },
		func(l *appsv1.DeploymentList) {
			for i := range l.Items {
				if overview.Workloads.Deployments.TotalCount >= limit {
					deplLimitReached = true
					overview.Workloads.Deployments.Truncated = true
					break
				}
				d := &l.Items[i]
				overview.Workloads.Deployments.TotalCount++

				conds := collectConditions(d.Status.Conditions, func(c appsv1.DeploymentCondition) workloadCondition {
					return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
				})
				_, isFailing := toFailingWorkload("Deployment", d.Namespace, d.Name, derefInt32(d.Spec.Replicas), d.Status.ReadyReplicas, d.Status.UpdatedReplicas, conds)
				if !isFailing {
					overview.Workloads.Deployments.HealthyCount++
				} else {
					overview.Workloads.Deployments.DegradedCount++
					if len(overview.Workloads.Deployments.DegradedList) < maxSampleNames {
						overview.Workloads.Deployments.DegradedList = append(overview.Workloads.Deployments.DegradedList, fmt.Sprintf("%s/%s", d.Namespace, d.Name))
					}
				}
			}
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return tools.TryMapKubeError(err)
	}

	// 2.2 StatefulSets
	var stsLimitReached bool
	err = paginateListWithPageSize(
		pageSize,
		func(opts metav1.ListOptions) (*appsv1.StatefulSetList, error) {
			if stsLimitReached {
				return nil, errLimitReached
			}
			return deps.Kube.AppsV1().StatefulSets(a.Namespace).List(ctx, opts)
		},
		func(l *appsv1.StatefulSetList) string { return l.Continue },
		func(l *appsv1.StatefulSetList) {
			for i := range l.Items {
				if overview.Workloads.StatefulSets.TotalCount >= limit {
					stsLimitReached = true
					overview.Workloads.StatefulSets.Truncated = true
					break
				}
				s := &l.Items[i]
				overview.Workloads.StatefulSets.TotalCount++

				conds := collectConditions(s.Status.Conditions, func(c appsv1.StatefulSetCondition) workloadCondition {
					return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
				})
				_, isFailing := toFailingWorkload("StatefulSet", s.Namespace, s.Name, derefInt32(s.Spec.Replicas), s.Status.ReadyReplicas, s.Status.UpdatedReplicas, conds)
				if !isFailing {
					overview.Workloads.StatefulSets.HealthyCount++
				} else {
					overview.Workloads.StatefulSets.DegradedCount++
					if len(overview.Workloads.StatefulSets.DegradedList) < maxSampleNames {
						overview.Workloads.StatefulSets.DegradedList = append(overview.Workloads.StatefulSets.DegradedList, fmt.Sprintf("%s/%s", s.Namespace, s.Name))
					}
				}
			}
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return tools.TryMapKubeError(err)
	}

	// 2.3 DaemonSets
	var dsLimitReached bool
	err = paginateListWithPageSize(
		pageSize,
		func(opts metav1.ListOptions) (*appsv1.DaemonSetList, error) {
			if dsLimitReached {
				return nil, errLimitReached
			}
			return deps.Kube.AppsV1().DaemonSets(a.Namespace).List(ctx, opts)
		},
		func(l *appsv1.DaemonSetList) string { return l.Continue },
		func(l *appsv1.DaemonSetList) {
			for i := range l.Items {
				if overview.Workloads.DaemonSets.TotalCount >= limit {
					dsLimitReached = true
					overview.Workloads.DaemonSets.Truncated = true
					break
				}
				d := &l.Items[i]
				overview.Workloads.DaemonSets.TotalCount++

				conds := collectConditions(d.Status.Conditions, func(c appsv1.DaemonSetCondition) workloadCondition {
					return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
				})
				_, isFailing := toFailingWorkload("DaemonSet", d.Namespace, d.Name, d.Status.DesiredNumberScheduled, d.Status.NumberReady, d.Status.UpdatedNumberScheduled, conds)
				if !isFailing {
					overview.Workloads.DaemonSets.HealthyCount++
				} else {
					overview.Workloads.DaemonSets.DegradedCount++
					if len(overview.Workloads.DaemonSets.DegradedList) < maxSampleNames {
						overview.Workloads.DaemonSets.DegradedList = append(overview.Workloads.DaemonSets.DegradedList, fmt.Sprintf("%s/%s", d.Namespace, d.Name))
					}
				}
			}
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return tools.TryMapKubeError(err)
	}

	// 3. Gather Pods health
	var podsLimitReached bool
	err = paginateListWithPageSize(
		pageSize,
		func(opts metav1.ListOptions) (*corev1.PodList, error) {
			if podsLimitReached {
				return nil, errLimitReached
			}
			return deps.Kube.CoreV1().Pods(a.Namespace).List(ctx, opts)
		},
		func(l *corev1.PodList) string { return l.Continue },
		func(l *corev1.PodList) {
			for i := range l.Items {
				if overview.Pods.TotalCount >= limit {
					podsLimitReached = true
					overview.Pods.Truncated = true
					break
				}
				p := &l.Items[i]
				overview.Pods.TotalCount++
				switch p.Status.Phase {
				case corev1.PodRunning:
					overview.Pods.RunningCount++
				case corev1.PodPending:
					overview.Pods.PendingCount++
				case corev1.PodFailed:
					overview.Pods.FailedCount++
				case corev1.PodSucceeded:
					overview.Pods.SucceededCount++
				case corev1.PodUnknown:
					overview.Pods.UnknownCount++
				}

				if podHealthSummary(p) != nil {
					overview.Pods.UnhealthyCount++
					if len(overview.Pods.UnhealthyList) < maxSampleNames {
						overview.Pods.UnhealthyList = append(overview.Pods.UnhealthyList, fmt.Sprintf("%s/%s", p.Namespace, p.Name))
					}
				}
			}
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return tools.TryMapKubeError(err)
	}

	// 4. Gather Events count
	var eventsLimitReached bool
	err = paginateListWithPageSize(
		pageSize,
		func(opts metav1.ListOptions) (*corev1.EventList, error) {
			if eventsLimitReached {
				return nil, errLimitReached
			}
			opts.FieldSelector = "type=Warning"
			return deps.Kube.CoreV1().Events(a.Namespace).List(ctx, opts)
		},
		func(l *corev1.EventList) string { return l.Continue },
		func(l *corev1.EventList) {
			for range l.Items {
				if overview.Events.WarningCount >= limit {
					eventsLimitReached = true
					overview.Events.Truncated = true
					break
				}
				overview.Events.WarningCount++
			}
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return tools.TryMapKubeError(err)
	}

	isTruncated := overview.Nodes.Truncated ||
		overview.Workloads.Deployments.Truncated ||
		overview.Workloads.StatefulSets.Truncated ||
		overview.Workloads.DaemonSets.Truncated ||
		overview.Pods.Truncated ||
		overview.Events.Truncated

	sum := fmt.Sprintf("Cluster overview for namespace %q: %d node(s), %d workload(s), %d pod(s), %d warning event(s)",
		coalesceNS(a.Namespace),
		overview.Nodes.TotalCount,
		overview.Workloads.Deployments.TotalCount+overview.Workloads.StatefulSets.TotalCount+overview.Workloads.DaemonSets.TotalCount,
		overview.Pods.TotalCount,
		overview.Events.WarningCount)

	env := okEnvelope(overview, sum, deps.Limits.MaxToolBytes)
	if isTruncated {
		env.Truncated = true
		if !strings.HasSuffix(env.Summary, truncatedSuffix) {
			env.Summary += truncatedSuffix
		}
	}
	return env, nil
}
