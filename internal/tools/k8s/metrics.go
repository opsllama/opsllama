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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devops-thiago/opsllama/internal/tools"
)

type nodeMetric struct {
	Node      string `json:"node"`
	CPUCores  string `json:"cpu_cores"`
	MemoryMiB int64  `json:"memory_mib"`
}

type podMetric struct {
	Namespace  string            `json:"namespace"`
	Pod        string            `json:"pod"`
	Containers []containerMetric `json:"containers"`
}

type containerMetric struct {
	Name      string `json:"name"`
	CPUCores  string `json:"cpu_cores"`
	MemoryMiB int64  `json:"memory_mib"`
}

// metricsAvailable returns (true, nil) if metrics-server is reachable, caching
// the result in deps.State. Returns (false, err) if the context is cancelled or
// deadline exceeded so callers can propagate cancellation up to the agent loop.
func metricsAvailable(ctx context.Context, deps tools.Deps) (bool, error) {
	if deps.Metrics == nil {
		return false, nil
	}
	if deps.State != nil {
		if avail, ok := deps.State.CachedMetricsAvailable(); ok {
			return avail, nil
		}
	}
	_, err := deps.Metrics.MetricsV1beta1().NodeMetricses().List(ctx, metav1.ListOptions{Limit: 1})
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false, err
	}
	v := err == nil
	deps.State.SetMetricsAvailable(v)
	return v, nil
}

// TopNodesArgs holds the arguments for the k8s_top_nodes tool.
type TopNodesArgs struct {
	Cluster string `json:"cluster,omitempty"`
}

// TopNodesTool implements tools.Tool for k8s_top_nodes.
type TopNodesTool struct{}

// Name returns the tool identifier.
func (TopNodesTool) Name() string { return "k8s_top_nodes" }

// Description returns a short summary for the model.
func (TopNodesTool) Description() string {
	return "Get CPU and memory usage for all nodes (requires metrics-server)."
}

// Schema returns the JSON Schema for the tool's arguments.
func (TopNodesTool) Schema() json.RawMessage {
	return json.RawMessage(schemaTopNodes)
}

// Validate parses and validates raw JSON arguments.
func (TopNodesTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	a, env := unmarshalArgs[TopNodesArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (TopNodesTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(TopNodesArgs)
	deps, env := deps.ForCluster(a.Cluster)
	if env != nil {
		return *env, nil
	}
	avail, err := metricsAvailable(ctx, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	if !avail {
		return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "metrics-server is not available; node metrics cannot be retrieved."}, nil
	}
	limit := effectiveLimit(deps)
	list, err := deps.Metrics.MetricsV1beta1().NodeMetricses().List(ctx, metav1.ListOptions{
		Limit: int64(limit),
	})
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	var out []nodeMetric
	for i, nm := range list.Items {
		if i >= limit {
			break
		}
		cpu := nm.Usage.Cpu()
		mem := nm.Usage.Memory()
		out = append(out, nodeMetric{
			Node:      nm.Name,
			CPUCores:  fmt.Sprintf("%.3f", float64(cpu.MilliValue())/1000.0),
			MemoryMiB: mem.Value() / (1024 * 1024),
		})
	}
	data, truncated := tools.TruncateForModel(out, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("%d node metric(s)", len(out))
	if truncated {
		sum += truncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// TopPodsArgs holds the arguments for the k8s_top_pods tool.
type TopPodsArgs struct {
	Namespace string `json:"namespace"`
	Limit     int    `json:"limit,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
}

// TopPodsTool implements tools.Tool for k8s_top_pods.
type TopPodsTool struct{}

// Name returns the tool identifier.
func (TopPodsTool) Name() string { return "k8s_top_pods" }

// Description returns a short summary for the model.
func (TopPodsTool) Description() string {
	return "Get CPU and memory usage for pods in a namespace (requires metrics-server)."
}

// Schema returns the JSON Schema for the tool's arguments.
func (TopPodsTool) Schema() json.RawMessage {
	return json.RawMessage(schemaTopPods)
}

// Validate parses and validates raw JSON arguments.
func (TopPodsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[TopPodsArgs](raw)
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
func (TopPodsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(TopPodsArgs)
	deps, env := deps.ForCluster(a.Cluster)
	if env != nil {
		return *env, nil
	}

	// The pod metrics API is namespaced; an empty namespace produces an
	// invalid request path. Default to the run-level namespace if set.
	if a.Namespace == "" {
		a.Namespace = deps.Target.Namespace
	}
	if a.Namespace == "" {
		return tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "namespace is required for pod metrics; pass namespace or set --namespace",
			Error:   "namespace must not be empty",
		}, nil
	}
	if env := validateNamespaceLabel(a.Namespace); env != nil {
		return *env, nil
	}

	avail, err := metricsAvailable(ctx, deps)
	if err != nil {
		return tools.Envelope{}, err
	}
	if !avail {
		return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "metrics-server is not available; pod metrics cannot be retrieved."}, nil
	}
	list, err := deps.Metrics.MetricsV1beta1().PodMetricses(a.Namespace).List(ctx, metav1.ListOptions{
		Limit: int64(a.Limit),
	})
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	var out []podMetric
	for i, pm := range list.Items {
		if i >= a.Limit {
			break
		}
		p := podMetric{Namespace: pm.Namespace, Pod: pm.Name}
		for _, c := range pm.Containers {
			cpu := c.Usage.Cpu()
			mem := c.Usage.Memory()
			p.Containers = append(p.Containers, containerMetric{
				Name:      c.Name,
				CPUCores:  fmt.Sprintf("%.3f", float64(cpu.MilliValue())/1000.0),
				MemoryMiB: mem.Value() / (1024 * 1024),
			})
		}
		out = append(out, p)
	}
	data, truncated := tools.TruncateForModel(out, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("%d pod metric(s) in namespace %q", len(out), coalesceNS(a.Namespace))
	if truncated {
		sum += truncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}
