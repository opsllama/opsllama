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

// Package preflight provides the target_preflight tool, which reports
// the resolved run context (cluster, region, namespace, metrics availability,
// Kubernetes API server version) and populates the agent loop's scope.
package preflight

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// ClusterInfo holds API server version info for a single cluster in a multi-cluster run.
type ClusterInfo struct {
	Name             string `json:"name"`
	APIServerVersion string `json:"api_server_version,omitempty"`
	Error            string `json:"error,omitempty"`
}

// Result is the structured data returned by the target_preflight tool.
// The agent loop reads this to populate the run's Scope.
type Result struct {
	// Source is "eks" when the Kubernetes client was built from EKS cluster
	// credentials, or "kubeconfig" when built from a local kubeconfig file.
	Source    string `json:"source"`
	Cluster   string `json:"cluster"`
	Region    string `json:"region,omitempty"`
	Profile   string `json:"profile,omitempty"`
	Namespace string `json:"namespace"`

	// MetricsAvailable is true if the metrics.k8s.io API group is reachable.
	MetricsAvailable bool `json:"metrics_available"`

	// APIServerVersion is the Kubernetes server version string for the primary cluster.
	APIServerVersion string `json:"api_server_version,omitempty"`

	// AWSOk is true when an AWS client is configured (EKS run).
	AWSOk bool `json:"aws_ok"`

	// Clusters reports API server versions for all registered clusters.
	// Populated only on multi-cluster runs (len > 1).
	Clusters []ClusterInfo `json:"clusters,omitempty"`
}

// Tool is the target_preflight tool.
type Tool struct{}

// Name returns the tool identifier.
func (Tool) Name() string { return "target_preflight" }

// Description returns a short summary for the model.
func (Tool) Description() string {
	return "Report the resolved run context: cluster, region, namespace, Kubernetes API server version, metrics availability, and AWS access. Call this first to confirm the target before any diagnostic tool call."
}

// Schema returns the JSON Schema for the tool's arguments.
func (Tool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{},"required":[]}`)
}

// Validate parses and validates raw JSON arguments.
func (Tool) Validate(_ json.RawMessage) (any, *tools.Envelope) { return struct{}{}, nil }

// Execute runs the tool and returns an envelope.
func (Tool) Execute(ctx context.Context, _ any, deps tools.Deps) (tools.Envelope, error) {
	result := Result{
		Cluster:          deps.Target.Cluster,
		Region:           deps.Target.Region,
		Profile:          deps.Target.Profile,
		Namespace:        coalesceNS(deps.Target.Namespace),
		AWSOk:            deps.AWS != nil,
		Source:           resolveSource(deps),
		APIServerVersion: discoverAPIServerVersion(deps),
	}

	available, err := probeMetricsAvailability(ctx, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	result.MetricsAvailable = available

	result.Clusters = probeMultiClusters(deps)

	data, _ := json.Marshal(result)

	return tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: buildSummary(result),
		Data:    json.RawMessage(data),
	}, nil
}

// resolveSource returns "eks" when an AWS client is configured, "kubeconfig" otherwise.
func resolveSource(deps tools.Deps) string {
	if deps.AWS != nil {
		return "eks"
	}
	return "kubeconfig"
}

// discoverAPIServerVersion returns the Kubernetes server version string,
// or an empty string if the discovery client is unavailable or the call fails.
func discoverAPIServerVersion(deps tools.Deps) string {
	if deps.Kube == nil {
		return ""
	}
	ver, err := deps.Kube.Discovery().ServerVersion()
	if err != nil || ver == nil {
		return ""
	}
	return ver.GitVersion
}

// probeMetricsAvailability checks whether the metrics.k8s.io API group is
// reachable and updates deps.State accordingly. It returns (false, nil) when
// no metrics client is configured.
func probeMetricsAvailability(ctx context.Context, deps tools.Deps) (bool, error) {
	if deps.Metrics == nil {
		return false, nil
	}
	_, err := deps.Metrics.MetricsV1beta1().NodeMetricses().List(ctx, metav1.ListOptions{Limit: 1})
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false, err
	}
	available := err == nil
	if deps.State != nil {
		deps.State.MetricsAvailable = &available
	}
	return available, nil
}

// probeMultiClusters returns API-server version info for every cluster when
// more than one cluster is registered; otherwise it returns nil.
func probeMultiClusters(deps tools.Deps) []ClusterInfo {
	if len(deps.Target.Clusters) <= 1 {
		return nil
	}
	infos := make([]ClusterInfo, 0, len(deps.Target.Clusters))
	for _, name := range deps.Target.Clusters {
		infos = append(infos, probeClusterInfo(name, deps))
	}
	return infos
}

// buildSummary formats a human-readable one-line summary of the preflight result.
func buildSummary(r Result) string {
	ns := r.Namespace
	if ns == "(all)" {
		ns = "all namespaces"
	}
	if len(r.Clusters) > 1 {
		return fmt.Sprintf("Target: source=%s clusters=%d region=%q namespace=%s metrics=%v primary-api=%s",
			r.Source, len(r.Clusters), r.Region, ns, r.MetricsAvailable, r.APIServerVersion)
	}
	return fmt.Sprintf("Target: source=%s cluster=%q region=%q namespace=%s metrics=%v api=%s",
		r.Source, r.Cluster, r.Region, ns, r.MetricsAvailable, r.APIServerVersion)
}

func coalesceNS(ns string) string {
	if ns == "" {
		return "(all)"
	}
	return ns
}

// probeClusterInfo fetches the API-server version for a single named cluster.
func probeClusterInfo(name string, deps tools.Deps) ClusterInfo {
	info := ClusterInfo{Name: name}
	clusterDeps, clusterEnv := deps.ForCluster(name)
	if clusterEnv != nil {
		info.Error = clusterEnv.Summary
		return info
	}
	if clusterDeps.Kube == nil {
		return info
	}
	ver, err := clusterDeps.Kube.Discovery().ServerVersion()
	if err != nil {
		info.Error = err.Error()
	} else if ver != nil {
		info.APIServerVersion = ver.GitVersion
	}
	return info
}
