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
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	nodePageSize = 500

	// nodeEventFetchCap is the maximum number of Warning events retained in memory
	// across all pages; after each page the list is sorted newest-first and
	// trimmed to this size so only the top-N events are kept.
	nodeEventFetchCap = 500

	// nodeEventMaxPages caps the number of List API calls per invocation so that
	// clusters with very large event histories cannot cause unbounded API load.
	nodeEventMaxPages = 10
)

type nodeCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type nodeTaint struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect"`
}

type nodeListEntry struct {
	Name           string            `json:"name"`
	Ready          bool              `json:"ready"`
	Conditions     []nodeCondition   `json:"conditions"`
	Allocatable    map[string]string `json:"allocatable"`
	Capacity       map[string]string `json:"capacity"`
	Taints         []nodeTaint       `json:"taints,omitempty"`
	KubeletVersion string            `json:"kubelet_version"`
}

type nodeDetail struct {
	Name           string            `json:"name"`
	Ready          bool              `json:"ready"`
	Conditions     []nodeCondition   `json:"conditions"`
	Allocatable    map[string]string `json:"allocatable"`
	Capacity       map[string]string `json:"capacity"`
	Taints         []nodeTaint       `json:"taints,omitempty"`
	KubeletVersion string            `json:"kubelet_version"`
	OSImage        string            `json:"os_image"`
	Architecture   string            `json:"architecture"`
	KernelVersion  string            `json:"kernel_version"`
}

func resourceMap(rl corev1.ResourceList) map[string]string {
	m := make(map[string]string, len(rl))
	for k, v := range rl {
		m[string(k)] = v.String()
	}
	return m
}

func nodeConditions(n *corev1.Node) ([]nodeCondition, bool) {
	var conds []nodeCondition
	ready := false
	for _, c := range n.Status.Conditions {
		conds = append(conds, nodeCondition{
			Type:    string(c.Type),
			Status:  string(c.Status),
			Reason:  c.Reason,
			Message: tools.ScrubRedact(c.Message),
		})
		if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
			ready = true
		}
	}
	return conds, ready
}

func nodeTaints(n *corev1.Node) []nodeTaint {
	if len(n.Spec.Taints) == 0 {
		return nil
	}
	taints := make([]nodeTaint, 0, len(n.Spec.Taints))
	for _, t := range n.Spec.Taints {
		taints = append(taints, nodeTaint{
			Key:    tools.ScrubRedact(t.Key),
			Value:  tools.ScrubRedact(t.Value),
			Effect: string(t.Effect),
		})
	}
	return taints
}

// ─── k8s_list_nodes ──────────────────────────────────────────────────────────

// ListNodesArgs holds the arguments for the k8s_list_nodes tool.
type ListNodesArgs struct {
	Cluster string `json:"cluster,omitempty"`
}

// ListNodesTool implements tools.Tool for k8s_list_nodes.
type ListNodesTool struct{}

// Name returns the tool identifier.
func (ListNodesTool) Name() string { return "k8s_list_nodes" }

// Description returns a short summary for the model.
func (ListNodesTool) Description() string {
	return "List all cluster nodes with conditions (Ready, MemoryPressure, DiskPressure, PIDPressure, NetworkUnavailable), allocatable vs capacity, taints, and kubelet version."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListNodesTool) Schema() json.RawMessage {
	return json.RawMessage(schemaListNodes)
}

// Validate parses and validates raw JSON arguments.
func (ListNodesTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[ListNodesArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ListNodesTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ListNodesArgs)
	deps, env := deps.ForCluster(a.Cluster)
	if env != nil {
		return *env, nil
	}
	limit := effectiveLimit(deps)
	pageSize := int64(limit)
	if pageSize > nodePageSize {
		pageSize = nodePageSize
	}
	opts := metav1.ListOptions{Limit: pageSize}
	var entries []nodeListEntry
	var truncated bool
	for {
		page, err := deps.Kube.CoreV1().Nodes().List(ctx, opts)
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		for i := range page.Items {
			if len(entries) >= limit {
				truncated = true
				break
			}
			n := &page.Items[i]
			conds, ready := nodeConditions(n)
			entries = append(entries, nodeListEntry{
				Name:           n.Name,
				Ready:          ready,
				Conditions:     conds,
				Allocatable:    resourceMap(n.Status.Allocatable),
				Capacity:       resourceMap(n.Status.Capacity),
				Taints:         nodeTaints(n),
				KubeletVersion: n.Status.NodeInfo.KubeletVersion,
			})
			if len(entries) >= limit {
				truncated = true
				break
			}
		}
		if truncated || page.Continue == "" {
			if page.Continue != "" {
				truncated = true
			}
			break
		}
		opts.Continue = page.Continue
	}
	data, modelTruncated := tools.TruncateForModel(entries, deps.Limits.MaxToolBytes)
	truncated = truncated || modelTruncated
	sum := fmt.Sprintf("%d node(s)", len(entries))
	if truncated {
		sum += truncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// ─── k8s_describe_node ───────────────────────────────────────────────────────

// DescribeNodeArgs holds the arguments for the k8s_describe_node tool.
type DescribeNodeArgs struct {
	Name    string `json:"name"`
	Cluster string `json:"cluster,omitempty"`
}

// DescribeNodeTool implements tools.Tool for k8s_describe_node.
type DescribeNodeTool struct{}

// Name returns the tool identifier.
func (DescribeNodeTool) Name() string { return "k8s_describe_node" }

// MaxOutputHint returns the OutputHintCategoryTruncated marker; EffectiveMaxOutputHint
// resolves the runtime-safe byte upper bound on the marshaled Envelope from it.
func (DescribeNodeTool) MaxOutputHint() int { return tools.OutputHintCategoryTruncated }

// Description returns a short summary for the model.
func (DescribeNodeTool) Description() string {
	return "Get full detail for a single node: all conditions, capacity, allocatable resources, taints, OS image, architecture, kernel version, and kubelet version."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeNodeTool) Schema() json.RawMessage {
	return json.RawMessage(schemaDescribeNode)
}

// Validate parses and validates raw JSON arguments.
func (DescribeNodeTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[DescribeNodeArgs](raw)
	if env != nil {
		return nil, env
	}
	if a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "name is required"}
	}
	if env := validateDNS1123Subdomain("name", a.Name); env != nil {
		return nil, env
	}
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (DescribeNodeTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(DescribeNodeArgs)
	deps, env := deps.ForCluster(a.Cluster)
	if env != nil {
		return *env, nil
	}
	n, err := deps.Kube.CoreV1().Nodes().Get(ctx, a.Name, metav1.GetOptions{})
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	conds, ready := nodeConditions(n)
	detail := nodeDetail{
		Name:           n.Name,
		Ready:          ready,
		Conditions:     conds,
		Allocatable:    resourceMap(n.Status.Allocatable),
		Capacity:       resourceMap(n.Status.Capacity),
		Taints:         nodeTaints(n),
		KubeletVersion: n.Status.NodeInfo.KubeletVersion,
		OSImage:        n.Status.NodeInfo.OSImage,
		Architecture:   n.Status.NodeInfo.Architecture,
		KernelVersion:  n.Status.NodeInfo.KernelVersion,
	}
	data, truncated := tools.TruncateForModel(detail, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("node %s: ready=%v", a.Name, ready)
	if truncated {
		sum += truncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// nodeEventEffectiveTime returns the best available timestamp for a core/v1
// Event: LastTimestamp if set, then FirstTimestamp, then CreationTimestamp.
// Some event producers leave LastTimestamp unset, so falling back prevents
// zero-time values from making the sort order effectively arbitrary.
func nodeEventEffectiveTime(e corev1.Event) time.Time {
	if !e.LastTimestamp.IsZero() {
		return e.LastTimestamp.Time
	}
	if !e.FirstTimestamp.IsZero() {
		return e.FirstTimestamp.Time
	}
	return e.CreationTimestamp.Time
}

// ─── k8s_get_node_events ─────────────────────────────────────────────────────

// GetNodeEventsArgs holds the arguments for the k8s_get_node_events tool.
type GetNodeEventsArgs struct {
	Name    string `json:"name"`
	Limit   int    `json:"limit,omitempty"`
	Cluster string `json:"cluster,omitempty"`
}

// GetNodeEventsTool implements tools.Tool for k8s_get_node_events.
type GetNodeEventsTool struct{}

// Name returns the tool identifier.
func (GetNodeEventsTool) Name() string { return "k8s_get_node_events" }

// Description returns a short summary for the model.
func (GetNodeEventsTool) Description() string {
	return "Get Warning-type Kubernetes events for a specific node."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetNodeEventsTool) Schema() json.RawMessage {
	return json.RawMessage(schemaGetNodeEvents)
}

// Validate parses and validates raw JSON arguments.
func (GetNodeEventsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[GetNodeEventsArgs](raw)
	if env != nil {
		return nil, env
	}
	if a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "name is required"}
	}
	if env := validateDNS1123Subdomain("name", a.Name); env != nil {
		return nil, env
	}
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	a.Limit = normalizeLimit(a.Limit, 30, 200)
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetNodeEventsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetNodeEventsArgs)
	deps, env := deps.ForCluster(a.Cluster)
	if env != nil {
		return *env, nil
	}
	fieldSel := "involvedObject.kind=Node,involvedObject.name=" + a.Name + ",type=Warning"
	opts := metav1.ListOptions{FieldSelector: fieldSel, Limit: nodeEventFetchCap}
	var allItems []corev1.Event
	var lastContinue string
	for i := 0; i < nodeEventMaxPages; i++ {
		page, err := deps.Kube.CoreV1().Events("").List(ctx, opts)
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		allItems = append(allItems, page.Items...)
		slices.SortFunc(allItems, func(x, y corev1.Event) int {
			return nodeEventEffectiveTime(y).Compare(nodeEventEffectiveTime(x))
		})
		if len(allItems) > nodeEventFetchCap {
			allItems = allItems[:nodeEventFetchCap]
		}
		lastContinue = page.Continue
		if page.Continue == "" {
			break
		}
		opts.Continue = page.Continue
	}
	pageCapped := lastContinue != ""
	entries := coreEventsToEntries(allItems, a.Limit)
	for i := range entries {
		entries[i].Note = tools.ScrubRedact(entries[i].Note)
	}
	data, byteTruncated := tools.TruncateForModel(entries, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("%d warning event(s) for node %s", len(entries), a.Name)
	if pageCapped {
		sum += " (fetch limit reached)"
	}
	if byteTruncated {
		sum += truncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: byteTruncated || pageCapped}, nil
}
