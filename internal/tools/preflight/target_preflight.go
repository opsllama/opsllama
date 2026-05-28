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
		Cluster:   deps.Target.Cluster,
		Region:    deps.Target.Region,
		Profile:   deps.Target.Profile,
		Namespace: coalesceNS(deps.Target.Namespace),
		AWSOk:     deps.AWS != nil,
	}

	if deps.AWS != nil {
		result.Source = "eks"
	} else {
		result.Source = "kubeconfig"
	}

	if deps.Kube != nil {
		ver, err := deps.Kube.Discovery().ServerVersion()
		if err == nil && ver != nil {
			result.APIServerVersion = ver.GitVersion
		}
	}

	if deps.Metrics != nil {
		_, err := deps.Metrics.MetricsV1beta1().NodeMetricses().List(ctx, metav1.ListOptions{Limit: 1})
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return tools.Envelope{}, err
		}
		result.MetricsAvailable = err == nil
		if deps.State != nil {
			v := result.MetricsAvailable
			deps.State.MetricsAvailable = &v
		}
	}

	// Probe API server versions for all clusters in a multi-cluster run.
	if len(deps.Target.Clusters) > 1 {
		result.Clusters = make([]ClusterInfo, 0, len(deps.Target.Clusters))
		for _, name := range deps.Target.Clusters {
			result.Clusters = append(result.Clusters, probeClusterInfo(name, deps))
		}
	}

	data, _ := json.Marshal(result)
	ns := result.Namespace
	if ns == "(all)" {
		ns = "all namespaces"
	}

	var summary string
	if len(result.Clusters) > 1 {
		summary = fmt.Sprintf("Target: source=%s clusters=%d region=%q namespace=%s metrics=%v primary-api=%s",
			result.Source, len(result.Clusters), result.Region, ns, result.MetricsAvailable, result.APIServerVersion)
	} else {
		summary = fmt.Sprintf("Target: source=%s cluster=%q region=%q namespace=%s metrics=%v api=%s",
			result.Source, result.Cluster, result.Region, ns, result.MetricsAvailable, result.APIServerVersion)
	}

	return tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: summary,
		Data:    json.RawMessage(data),
	}, nil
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
