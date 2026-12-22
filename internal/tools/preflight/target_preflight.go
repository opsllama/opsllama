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
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/version"

	"github.com/opsllama/opsllama/internal/tools"
)

// ClusterInfo holds API server version info for a single cluster in a multi-cluster run.
type ClusterInfo struct {
	Name             string `json:"name"`
	APIServerVersion string `json:"api_server_version,omitempty"`
	Error            string `json:"error,omitempty"`
}

const (
	// AWSStatusConfigured indicates an AWS client is initialized for this run.
	AWSStatusConfigured = "configured"
	// AWSStatusNotConfigured indicates no AWS client was created for this run.
	AWSStatusNotConfigured = "not_configured"

	// AWSNoRegionHint explains how to enable AWS tools when no AWS region is configured.
	AWSNoRegionHint = "no AWS region set; pass --region (and --profile or AWS environment credentials) to enable AWS tools"
	// AWSNoClientHint explains how to enable AWS tools when a region is set but no AWS client was created.
	AWSNoClientHint = "no AWS client created; pass --cluster or an AWS provider flag (e.g. --enable-cloudwatch) with --region to enable AWS tools"
)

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

	// PrometheusAvailable is true when Prometheus diagnostics (--enable-prometheus) are configured.
	PrometheusAvailable bool `json:"prometheus_available,omitempty"`

	// APIServerVersion is the Kubernetes server version string for the primary cluster.
	APIServerVersion string `json:"api_server_version,omitempty"`

	// AWSOk is true when an AWS client is configured.
	AWSOk bool `json:"aws_ok"`

	// AWSStatus classifies AWS client availability ("configured" or
	// "not_configured") so callers distinguish an unconfigured run from a
	// credential or API failure.
	AWSStatus string `json:"aws_status"`

	// AWSReason explains why AWS tools are not configured and how to enable
	// them. Omitted when AWSStatus is "configured".
	AWSReason string `json:"aws_reason,omitempty"`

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
	return "Report the resolved run context: cluster, region, namespace, Kubernetes API server version, metrics availability, and AWS client status (aws_status/aws_reason explain whether AWS tools are configured and how to enable them). Call this first to confirm the target before any diagnostic tool call."
}

// Schema returns the JSON Schema for the tool's arguments.
func (Tool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{},"required":[]}`)
}

// Validate parses and validates raw JSON arguments.
func (Tool) Validate(_ json.RawMessage) (any, *tools.Envelope) { return struct{}{}, nil }

// Execute runs the tool and returns an envelope.
func (Tool) Execute(ctx context.Context, _ any, deps tools.Deps) (tools.Envelope, error) {
	awsOK, awsStatus, awsReason := resolveAWSStatus(deps)
	result := Result{
		Cluster:             deps.Target.Cluster,
		Region:              deps.Target.Region,
		Profile:             deps.Target.Profile,
		Namespace:           coalesceNS(deps.Target.Namespace),
		AWSOk:               awsOK,
		AWSStatus:           awsStatus,
		AWSReason:           awsReason,
		PrometheusAvailable: deps.Prometheus != nil,
		Source:              resolveSource(deps),
		APIServerVersion:    discoverAPIServerVersion(ctx, deps),
	}

	available, err := probeMetricsAvailability(ctx, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	result.MetricsAvailable = available

	result.Clusters = probeMultiClusters(ctx, deps)

	data, _ := json.Marshal(result)

	return tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: buildSummary(result),
		Data:    json.RawMessage(data),
	}, nil
}

// resolveAWSStatus reports whether an AWS client is configured and, if not,
// returns a clear status and remediation hint instead of a bare false flag.
func resolveAWSStatus(deps tools.Deps) (ok bool, status, reason string) {
	if deps.AWS != nil {
		return true, AWSStatusConfigured, ""
	}
	if strings.TrimSpace(deps.Target.Region) == "" {
		return false, AWSStatusNotConfigured, AWSNoRegionHint
	}
	return false, AWSStatusNotConfigured, AWSNoClientHint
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
func discoverAPIServerVersion(ctx context.Context, deps tools.Deps) string {
	ver, err := fetchServerVersion(ctx, deps)
	if err != nil || ver == nil {
		return ""
	}
	return ver.GitVersion
}

// fetchServerVersion queries /version using the Discovery RESTClient with ctx
// when available so HTTP spans stay parented under the caller's trace context,
// falling back to ServerVersion() for fake discovery clients.
func fetchServerVersion(ctx context.Context, deps tools.Deps) (*version.Info, error) {
	if deps.Kube == nil {
		return nil, nil
	}
	disc := deps.Kube.Discovery()
	if rc := disc.RESTClient(); rc != nil {
		body, err := rc.Get().AbsPath("/version").Do(ctx).Raw()
		if err != nil {
			return nil, err
		}
		var info version.Info
		if err := json.Unmarshal(body, &info); err != nil {
			return nil, err
		}
		return &info, nil
	}
	return disc.ServerVersion()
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
	deps.State.SetMetricsAvailable(available)
	return available, nil
}

// probeMultiClusters returns API-server version info for every cluster when
// more than one cluster is registered; otherwise it returns nil.
func probeMultiClusters(ctx context.Context, deps tools.Deps) []ClusterInfo {
	if len(deps.Target.Clusters) <= 1 {
		return nil
	}
	infos := make([]ClusterInfo, 0, len(deps.Target.Clusters))
	for _, name := range deps.Target.Clusters {
		infos = append(infos, probeClusterInfo(ctx, name, deps))
	}
	return infos
}

// buildSummary formats a human-readable one-line summary of the preflight result.
func buildSummary(r Result) string {
	ns := r.Namespace
	if ns == "(all)" {
		ns = "all namespaces"
	}
	promSuffix := ""
	if r.PrometheusAvailable {
		promSuffix = " prometheus=true"
	}
	awsSuffix := " aws=" + r.AWSStatus
	if r.AWSReason != "" {
		awsSuffix = " aws=" + r.AWSStatus + " (" + r.AWSReason + ")"
	}
	if len(r.Clusters) > 1 {
		return fmt.Sprintf("Target: source=%s clusters=%d region=%q namespace=%s metrics=%v%s primary-api=%s%s",
			r.Source, len(r.Clusters), r.Region, ns, r.MetricsAvailable, promSuffix, r.APIServerVersion, awsSuffix)
	}
	return fmt.Sprintf("Target: source=%s cluster=%q region=%q namespace=%s metrics=%v%s api=%s%s",
		r.Source, r.Cluster, r.Region, ns, r.MetricsAvailable, promSuffix, r.APIServerVersion, awsSuffix)
}

func coalesceNS(ns string) string {
	if ns == "" {
		return "(all)"
	}
	return ns
}

// probeClusterInfo fetches the API-server version for a single named cluster.
func probeClusterInfo(ctx context.Context, name string, deps tools.Deps) ClusterInfo {
	info := ClusterInfo{Name: name}
	clusterDeps, clusterEnv := deps.ForCluster(name)
	if clusterEnv != nil {
		info.Error = clusterEnv.Summary
		return info
	}
	if clusterDeps.Kube == nil {
		return info
	}
	ver, err := fetchServerVersion(ctx, clusterDeps)
	if err != nil {
		info.Error = err.Error()
	} else if ver != nil {
		info.APIServerVersion = ver.GitVersion
	}
	return info
}
