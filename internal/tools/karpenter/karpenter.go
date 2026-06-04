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

package karpenter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/k8s/crd"
)

const errInvalidJSON = "invalid JSON"

var (
	nodePoolGVR = schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodepools",
	}
	nodeClaimGVR = schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodeclaims",
	}
)

type nodePoolSummary struct {
	Name         string           `json:"name"`
	ReadyStatus  string           `json:"ready_status"`
	ReadyMessage string           `json:"ready_message,omitempty"`
	Requirements []map[string]any `json:"requirements,omitempty"`
	Limits       map[string]any   `json:"limits,omitempty"`
	Weight       int64            `json:"weight,omitempty"`
	Resources    map[string]any   `json:"resources,omitempty"`
}

type nodeClaimSummary struct {
	Name          string `json:"name"`
	NodePool      string `json:"node_pool,omitempty"`
	Phase         string `json:"phase"`
	NodeName      string `json:"node_name,omitempty"`
	LaunchStatus  string `json:"launch_status,omitempty"`
	LaunchMessage string `json:"launch_message,omitempty"`
	ReadyStatus   string `json:"ready_status,omitempty"`
	ReadyMessage  string `json:"ready_message,omitempty"`
}

// nodePoolRequirements extracts the requirements slice from a NodePool spec.
func nodePoolRequirements(spec map[string]any) []map[string]any {
	tmpl, ok := crd.NestedMap(spec, "template")
	if !ok {
		return nil
	}
	tmplSpec, ok := crd.NestedMap(tmpl, "spec")
	if !ok {
		return nil
	}
	rawReqs, ok := tmplSpec["requirements"].([]any)
	if !ok {
		return nil
	}
	var reqs []map[string]any
	for _, r := range rawReqs {
		if m, ok := r.(map[string]any); ok {
			reqs = append(reqs, m)
		}
	}
	return reqs
}

// buildNodePoolSummary converts an unstructured NodePool item to a summary.
func buildNodePoolSummary(item unstructured.Unstructured) nodePoolSummary {
	spec, _ := crd.NestedMap(item.Object, "spec")
	status, _ := crd.NestedMap(item.Object, "status")

	var lims map[string]any
	if l, ok := spec["limits"].(map[string]any); ok {
		lims = l
	}
	var resources map[string]any
	if r, ok := status["resources"].(map[string]any); ok {
		resources = r
	}

	readyStatus, readyMsg := conditionFields(status, "Ready")
	return nodePoolSummary{
		Name:         item.GetName(),
		ReadyStatus:  readyStatus,
		ReadyMessage: tools.ScrubRedact(readyMsg),
		Requirements: nodePoolRequirements(spec),
		Limits:       lims,
		Weight:       crd.Int64Field(spec, "weight"),
		Resources:    resources,
	}
}

// buildNodeClaimSummary converts an unstructured NodeClaim item to a summary.
func buildNodeClaimSummary(item unstructured.Unstructured) nodeClaimSummary {
	status, _ := crd.NestedMap(item.Object, "status")
	launchStatus, launchMsg := conditionFields(status, "Launched")
	readyStatus, readyMsg := conditionFields(status, "Ready")
	return nodeClaimSummary{
		Name:          item.GetName(),
		NodePool:      item.GetLabels()["karpenter.sh/nodepool"],
		Phase:         crd.StrField(status, "phase"),
		NodeName:      crd.StrField(status, "nodeName"),
		LaunchStatus:  launchStatus,
		LaunchMessage: tools.ScrubRedact(launchMsg),
		ReadyStatus:   readyStatus,
		ReadyMessage:  tools.ScrubRedact(readyMsg),
	}
}

// ── karpenter_list_nodepools ──────────────────────────────────────────────────

// ListNodePoolsTool implements tools.Tool for karpenter_list_nodepools.
type ListNodePoolsTool struct{}

// Name returns the tool identifier.
func (ListNodePoolsTool) Name() string { return "karpenter_list_nodepools" }

// Description returns a short summary for the model.
func (ListNodePoolsTool) Description() string {
	return "List Karpenter NodePools with their scheduling constraints, resource limits, and ready status. Requires --enable-karpenter."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListNodePoolsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"cluster":{"type":"string","description":"Cluster name to target; omit for primary cluster","maxLength":253}
		},
		"required":[]
	}`)
}

// ListNodePoolsArgs holds the arguments for karpenter_list_nodepools.
type ListNodePoolsArgs struct {
	Cluster string `json:"cluster,omitempty"`
}

// Validate parses and validates raw JSON arguments.
func (ListNodePoolsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ListNodePoolsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	return a, nil
}

// Execute lists all Karpenter NodePools with a concise summary of each.
func (ListNodePoolsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ListNodePoolsArgs)
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}
	return crd.ListAndSummarize(ctx, deps, nodePoolGVR, "", "Karpenter NodePool CRD not installed", "Karpenter NodePool(s)", buildNodePoolSummary)
}

// ── karpenter_list_nodeclaims ─────────────────────────────────────────────────

// ListNodeClaimsTool implements tools.Tool for karpenter_list_nodeclaims.
type ListNodeClaimsTool struct{}

// Name returns the tool identifier.
func (ListNodeClaimsTool) Name() string { return "karpenter_list_nodeclaims" }

// Description returns a short summary for the model.
func (ListNodeClaimsTool) Description() string {
	return "List Karpenter NodeClaims with their phase, bound node name, and failure conditions. Use node_pool to filter by owning NodePool. Requires --enable-karpenter."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListNodeClaimsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"node_pool":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*)?$","description":"Filter by NodePool name (empty = all NodeClaims)"},
			"cluster":{"type":"string","description":"Cluster name to target; omit for primary cluster","maxLength":253}
		},
		"required":[]
	}`)
}

// ListNodeClaimsArgs holds the arguments for karpenter_list_nodeclaims.
type ListNodeClaimsArgs struct {
	NodePool string `json:"node_pool"`
	Cluster  string `json:"cluster,omitempty"`
}

// Validate parses and validates raw JSON arguments.
func (ListNodeClaimsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ListNodeClaimsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	if a.NodePool != "" {
		if len(a.NodePool) > 63 {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "node_pool: must be 63 characters or fewer"}
		}
		if errs := validation.IsDNS1123Subdomain(a.NodePool); len(errs) > 0 {
			return nil, &tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: "node_pool: " + strings.Join(errs, "; "),
			}
		}
	}
	return a, nil
}

// Execute lists Karpenter NodeClaims, optionally filtered by NodePool.
func (ListNodeClaimsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ListNodeClaimsArgs)
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}
	limit, pageSize := crd.EffectiveLimit(deps)

	opts := metav1.ListOptions{Limit: pageSize}
	if a.NodePool != "" {
		opts.LabelSelector = labels.Set{"karpenter.sh/nodepool": a.NodePool}.String()
	}

	errEnv, results, itemTruncated, err := paginateNodeClaims(ctx, deps, opts, limit)
	if err != nil {
		return tools.Envelope{}, err
	}
	if errEnv != nil {
		return *errEnv, nil
	}
	return crd.WrapListResult(results, len(results), "Karpenter NodeClaim(s)", deps.Limits.MaxToolBytes, itemTruncated)
}

// paginateNodeClaims fetches all NodeClaim pages up to limit items.
// errEnv is non-nil when the CRD is not installed or another non-context list error occurs.
func paginateNodeClaims(ctx context.Context, deps tools.Deps, opts metav1.ListOptions, limit int) (errEnv *tools.Envelope, results []nodeClaimSummary, itemTruncated bool, err error) {
	for {
		list, env, ctxErr := crd.ListDynamic(ctx, deps, nodeClaimGVR, "", opts, "Karpenter NodeClaim CRD not installed")
		if ctxErr != nil {
			return nil, nil, false, ctxErr
		}
		if env != nil {
			return env, nil, false, nil
		}
		for _, item := range list.Items {
			if len(results) >= limit {
				itemTruncated = true
				break
			}
			results = append(results, buildNodeClaimSummary(item))
		}
		if itemTruncated || list.GetContinue() == "" {
			break
		}
		opts.Continue = list.GetContinue()
	}
	return nil, results, itemTruncated, nil
}

// ── karpenter_get_nodepool ────────────────────────────────────────────────────

// GetNodePoolTool implements tools.Tool for karpenter_get_nodepool.
type GetNodePoolTool struct{}

// Name returns the tool identifier.
func (GetNodePoolTool) Name() string { return "karpenter_get_nodepool" }

// Description returns a short summary for the model.
func (GetNodePoolTool) Description() string {
	return "Get full detail for a single Karpenter NodePool: disruption budgets, expiry TTL, weight, limits, and conditions. Requires --enable-karpenter."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetNodePoolTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"name":{"type":"string","minLength":1,"maxLength":253},
			"cluster":{"type":"string","description":"Cluster name to target; omit for primary cluster","maxLength":253}
		},
		"required":["name"]
	}`)
}

// GetNodePoolArgs holds the arguments for karpenter_get_nodepool.
type GetNodePoolArgs struct {
	Name    string `json:"name"`
	Cluster string `json:"cluster,omitempty"`
}

// Validate parses and validates raw JSON arguments.
func (GetNodePoolTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetNodePoolArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	if a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "name is required"}
	}
	if errs := validation.IsDNS1123Subdomain(a.Name); len(errs) > 0 {
		return nil, &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "name is not a valid RFC 1123 DNS subdomain: " + strings.Join(errs, "; "),
		}
	}
	return a, nil
}

// Execute fetches the full NodePool object and returns it as JSON.
func (GetNodePoolTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetNodePoolArgs)
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

	result, err := crd.WithKubeBreaker(deps, func() (any, error) {
		return deps.Dynamic.Resource(nodePoolGVR).Get(ctx, a.Name, metav1.GetOptions{})
	})
	if err != nil {
		env, ctxErr := crd.MapDynamicError(err, "Karpenter NodePool CRD not installed")
		if ctxErr != nil {
			return tools.Envelope{}, ctxErr
		}
		return *env, nil
	}

	obj := result.(*unstructured.Unstructured)
	raw, marshalErr := json.Marshal(obj.Object)
	if marshalErr != nil {
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: "failed to marshal NodePool", Error: marshalErr.Error()}, nil
	}

	data, truncated := tools.TruncateForModel(json.RawMessage(raw), deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("Karpenter NodePool %s", a.Name)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}
