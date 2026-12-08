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
	"sort"
	"strings"
	"sync"

	"golang.org/x/sync/errgroup"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/opsllama/opsllama/internal/tools"
)

const maxSampleNames = 10

// ClusterOverviewArgs holds the arguments for the k8s_cluster_overview tool.
type ClusterOverviewArgs struct {
	Namespace string `json:"namespace"`
	Cluster   string `json:"cluster,omitempty"`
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
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	return a, nil
}

var errLimitReached = errors.New("limit reached")

// ClusterOverview holds high-level aggregated health data for the cluster or namespace.
type ClusterOverview struct {
	Namespace string            `json:"namespace,omitempty"`
	Nodes     NodesOverview     `json:"nodes"`
	Workloads WorkloadsOverview `json:"workloads"`
	Pods      PodsOverview      `json:"pods"`
	Events    EventsOverview    `json:"events"`
	// Unavailable lists sections the identity may not read (HTTP 403), keyed
	// by section name. Their counts are zero because they were not read, not
	// because the cluster has none.
	Unavailable map[string]string `json:"unavailable,omitempty"`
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

type clusterOverviewGatherer struct {
	deps     tools.Deps
	limit    int
	pageSize int64
	ns       string
	overview *ClusterOverview
}

func isPositiveNodeCondition(t corev1.NodeConditionType) bool {
	if t == corev1.NodeReady || t == "KubeletReady" {
		return true
	}
	return strings.HasSuffix(string(t), "/Ready")
}

func isNodeHealthy(n *corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		switch {
		case c.Type == corev1.NodeReady:
			if c.Status != corev1.ConditionTrue {
				return false
			}
		case isPositiveNodeCondition(c.Type):
			// Positive CSI/addon readiness conditions (e.g. pd.csi.storage.gke.io/Ready=True)
			// indicate driver readiness rather than node pressure or failure.
		case c.Status == corev1.ConditionTrue:
			// Pressure/failure conditions (OutOfDisk, MemoryPressure, DiskPressure, PIDPressure, NetworkUnavailable)
			return false
		}
	}
	return true
}

func (g *clusterOverviewGatherer) handleNode(n *corev1.Node) {
	g.overview.Nodes.TotalCount++
	if isNodeHealthy(n) {
		g.overview.Nodes.HealthyCount++
	} else {
		g.overview.Nodes.UnhealthyCount++
		if len(g.overview.Nodes.UnhealthyNodes) < maxSampleNames {
			g.overview.Nodes.UnhealthyNodes = append(g.overview.Nodes.UnhealthyNodes, n.Name)
		}
	}
}

func (g *clusterOverviewGatherer) gatherNodes(ctx context.Context) error {
	var nodesLimitReached bool
	err := paginateListWithPageSize(
		g.pageSize,
		func(opts metav1.ListOptions) (*corev1.NodeList, error) {
			if nodesLimitReached {
				return nil, errLimitReached
			}
			return g.deps.Kube.CoreV1().Nodes().List(ctx, opts)
		},
		func(l *corev1.NodeList) string { return l.Continue },
		func(l *corev1.NodeList) bool {
			for i := range l.Items {
				if g.overview.Nodes.TotalCount >= g.limit {
					nodesLimitReached = true
					g.overview.Nodes.Truncated = true
					break
				}
				g.handleNode(&l.Items[i])
			}
			return !nodesLimitReached
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return err
	}
	return nil
}

func (g *clusterOverviewGatherer) handleDeployment(d *appsv1.Deployment) {
	g.overview.Workloads.Deployments.TotalCount++
	conds := collectConditions(d.Status.Conditions, func(c appsv1.DeploymentCondition) workloadCondition {
		return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
	})
	_, isFailing := toFailingWorkload("Deployment", d.Namespace, d.Name, derefInt32(d.Spec.Replicas), d.Status.ReadyReplicas, d.Status.UpdatedReplicas, conds)
	if !isFailing {
		g.overview.Workloads.Deployments.HealthyCount++
	} else {
		g.overview.Workloads.Deployments.DegradedCount++
		if len(g.overview.Workloads.Deployments.DegradedList) < maxSampleNames {
			g.overview.Workloads.Deployments.DegradedList = append(g.overview.Workloads.Deployments.DegradedList, fmt.Sprintf("%s/%s", d.Namespace, d.Name))
		}
	}
}

func (g *clusterOverviewGatherer) gatherDeployments(ctx context.Context) error {
	var deplLimitReached bool
	err := paginateListWithPageSize(
		g.pageSize,
		func(opts metav1.ListOptions) (*appsv1.DeploymentList, error) {
			if deplLimitReached {
				return nil, errLimitReached
			}
			return g.deps.Kube.AppsV1().Deployments(g.ns).List(ctx, opts)
		},
		func(l *appsv1.DeploymentList) string { return l.Continue },
		func(l *appsv1.DeploymentList) bool {
			for i := range l.Items {
				if g.overview.Workloads.Deployments.TotalCount >= g.limit {
					deplLimitReached = true
					g.overview.Workloads.Deployments.Truncated = true
					break
				}
				g.handleDeployment(&l.Items[i])
			}
			return !deplLimitReached
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return err
	}
	return nil
}

func (g *clusterOverviewGatherer) handleStatefulSet(s *appsv1.StatefulSet) {
	g.overview.Workloads.StatefulSets.TotalCount++
	conds := collectConditions(s.Status.Conditions, func(c appsv1.StatefulSetCondition) workloadCondition {
		return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
	})
	_, isFailing := toFailingWorkload("StatefulSet", s.Namespace, s.Name, derefInt32(s.Spec.Replicas), s.Status.ReadyReplicas, s.Status.UpdatedReplicas, conds)
	if !isFailing {
		g.overview.Workloads.StatefulSets.HealthyCount++
	} else {
		g.overview.Workloads.StatefulSets.DegradedCount++
		if len(g.overview.Workloads.StatefulSets.DegradedList) < maxSampleNames {
			g.overview.Workloads.StatefulSets.DegradedList = append(g.overview.Workloads.StatefulSets.DegradedList, fmt.Sprintf("%s/%s", s.Namespace, s.Name))
		}
	}
}

func (g *clusterOverviewGatherer) gatherStatefulSets(ctx context.Context) error {
	var stsLimitReached bool
	err := paginateListWithPageSize(
		g.pageSize,
		func(opts metav1.ListOptions) (*appsv1.StatefulSetList, error) {
			if stsLimitReached {
				return nil, errLimitReached
			}
			return g.deps.Kube.AppsV1().StatefulSets(g.ns).List(ctx, opts)
		},
		func(l *appsv1.StatefulSetList) string { return l.Continue },
		func(l *appsv1.StatefulSetList) bool {
			for i := range l.Items {
				if g.overview.Workloads.StatefulSets.TotalCount >= g.limit {
					stsLimitReached = true
					g.overview.Workloads.StatefulSets.Truncated = true
					break
				}
				g.handleStatefulSet(&l.Items[i])
			}
			return !stsLimitReached
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return err
	}
	return nil
}

func (g *clusterOverviewGatherer) handleDaemonSet(d *appsv1.DaemonSet) {
	g.overview.Workloads.DaemonSets.TotalCount++
	conds := collectConditions(d.Status.Conditions, func(c appsv1.DaemonSetCondition) workloadCondition {
		return mapCondition(string(c.Type), string(c.Status), c.Reason, c.Message, c.LastTransitionTime.Time)
	})
	_, isFailing := toFailingWorkload("DaemonSet", d.Namespace, d.Name, d.Status.DesiredNumberScheduled, d.Status.NumberReady, d.Status.UpdatedNumberScheduled, conds)
	if !isFailing {
		g.overview.Workloads.DaemonSets.HealthyCount++
	} else {
		g.overview.Workloads.DaemonSets.DegradedCount++
		if len(g.overview.Workloads.DaemonSets.DegradedList) < maxSampleNames {
			g.overview.Workloads.DaemonSets.DegradedList = append(g.overview.Workloads.DaemonSets.DegradedList, fmt.Sprintf("%s/%s", d.Namespace, d.Name))
		}
	}
}

func (g *clusterOverviewGatherer) gatherDaemonSets(ctx context.Context) error {
	var dsLimitReached bool
	err := paginateListWithPageSize(
		g.pageSize,
		func(opts metav1.ListOptions) (*appsv1.DaemonSetList, error) {
			if dsLimitReached {
				return nil, errLimitReached
			}
			return g.deps.Kube.AppsV1().DaemonSets(g.ns).List(ctx, opts)
		},
		func(l *appsv1.DaemonSetList) string { return l.Continue },
		func(l *appsv1.DaemonSetList) bool {
			for i := range l.Items {
				if g.overview.Workloads.DaemonSets.TotalCount >= g.limit {
					dsLimitReached = true
					g.overview.Workloads.DaemonSets.Truncated = true
					break
				}
				g.handleDaemonSet(&l.Items[i])
			}
			return !dsLimitReached
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return err
	}
	return nil
}

func (g *clusterOverviewGatherer) handlePod(p *corev1.Pod) {
	g.overview.Pods.TotalCount++
	switch p.Status.Phase {
	case corev1.PodRunning:
		g.overview.Pods.RunningCount++
	case corev1.PodPending:
		g.overview.Pods.PendingCount++
	case corev1.PodFailed:
		g.overview.Pods.FailedCount++
	case corev1.PodSucceeded:
		g.overview.Pods.SucceededCount++
	case corev1.PodUnknown:
		g.overview.Pods.UnknownCount++
	}

	if podHealthSummary(p) != nil {
		g.overview.Pods.UnhealthyCount++
		if len(g.overview.Pods.UnhealthyList) < maxSampleNames {
			g.overview.Pods.UnhealthyList = append(g.overview.Pods.UnhealthyList, fmt.Sprintf("%s/%s", p.Namespace, p.Name))
		}
	}
}

func (g *clusterOverviewGatherer) gatherPods(ctx context.Context) error {
	var podsLimitReached bool
	err := paginateListWithPageSize(
		g.pageSize,
		func(opts metav1.ListOptions) (*corev1.PodList, error) {
			if podsLimitReached {
				return nil, errLimitReached
			}
			return g.deps.Kube.CoreV1().Pods(g.ns).List(ctx, opts)
		},
		func(l *corev1.PodList) string { return l.Continue },
		func(l *corev1.PodList) bool {
			for i := range l.Items {
				if g.overview.Pods.TotalCount >= g.limit {
					podsLimitReached = true
					g.overview.Pods.Truncated = true
					break
				}
				g.handlePod(&l.Items[i])
			}
			return !podsLimitReached
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return err
	}
	return nil
}

func (g *clusterOverviewGatherer) gatherEvents(ctx context.Context) error {
	var eventsLimitReached bool
	err := paginateListWithPageSize(
		g.pageSize,
		func(opts metav1.ListOptions) (*corev1.EventList, error) {
			if eventsLimitReached {
				return nil, errLimitReached
			}
			opts.FieldSelector = "type=Warning"
			return g.deps.Kube.CoreV1().Events(g.ns).List(ctx, opts)
		},
		func(l *corev1.EventList) string { return l.Continue },
		func(l *corev1.EventList) bool {
			needed := g.limit - g.overview.Events.WarningCount
			n := len(l.Items)
			if n >= needed {
				g.overview.Events.WarningCount += needed
				eventsLimitReached = true
				g.overview.Events.Truncated = true
			} else {
				g.overview.Events.WarningCount += n
			}
			return !eventsLimitReached
		},
	)
	if err != nil && !errors.Is(err, errLimitReached) {
		return err
	}
	return nil
}

// Execute runs the tool and returns an envelope.
func (t ClusterOverviewTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ClusterOverviewArgs)
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}
	var overview ClusterOverview
	overview.Namespace = a.Namespace

	limit := effectiveLimit(deps)
	pageSize := int64(limit)
	if pageSize > resourcePageSize {
		pageSize = resourcePageSize
	}

	g := &clusterOverviewGatherer{
		deps:     deps,
		limit:    limit,
		pageSize: pageSize,
		ns:       a.Namespace,
		overview: &overview,
	}

	// A section the identity may not read (403) is recorded as unavailable
	// instead of failing the whole overview, so a read-only identity without
	// cluster-scoped node access still gets workloads, pods and events.
	var (
		mu           sync.Mutex
		forbiddenErr error
	)
	sections := []struct {
		name   string
		gather func(context.Context) error
	}{
		{"nodes", g.gatherNodes},
		{"deployments", g.gatherDeployments},
		{"statefulsets", g.gatherStatefulSets},
		{"daemonsets", g.gatherDaemonSets},
		{"pods", g.gatherPods},
		{"events", g.gatherEvents},
	}
	eg, egCtx := errgroup.WithContext(ctx)
	for _, sec := range sections {
		eg.Go(func() error {
			err := sec.gather(egCtx)
			if err == nil || !k8serrors.IsForbidden(err) {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			if overview.Unavailable == nil {
				overview.Unavailable = map[string]string{}
			}
			overview.Unavailable[sec.name] = "forbidden (HTTP 403)"
			forbiddenErr = err
			return nil
		})
	}
	if err := eg.Wait(); err != nil {
		return tools.TryMapKubeError(err)
	}
	if len(overview.Unavailable) == len(sections) {
		return tools.TryMapKubeError(forbiddenErr)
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

	if len(overview.Unavailable) > 0 {
		missing := make([]string, 0, len(overview.Unavailable))
		for name := range overview.Unavailable {
			missing = append(missing, name)
		}
		sort.Strings(missing)
		sum = fmt.Sprintf("PARTIAL: could not read %s (forbidden, HTTP 403), so their counts are unknown, not zero; do not draw conclusions about them. %s",
			strings.Join(missing, ", "), sum)
	}

	env := okEnvelope(overview, sum, deps.Limits.MaxToolBytes)
	if isTruncated {
		env.Truncated = true
		if !strings.HasSuffix(env.Summary, truncatedSuffix) {
			env.Summary += truncatedSuffix
		}
	}
	return env, nil
}
