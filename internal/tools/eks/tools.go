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

package eks

import (
	"context"
	"encoding/json"
	"fmt"

	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// ListClustersTool implements tools.Tool for eks_list_clusters.
type ListClustersTool struct{}

// Name returns the tool identifier.
func (ListClustersTool) Name() string { return "eks_list_clusters" }

// Description returns a short summary for the model.
func (ListClustersTool) Description() string {
	return "List all EKS cluster names visible in the resolved AWS account and region."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListClustersTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{},"required":[]}`)
}

// Validate parses and validates raw JSON arguments.
func (ListClustersTool) Validate(_ json.RawMessage) (any, *tools.Envelope) { return struct{}{}, nil }

// Execute runs the tool and returns an envelope.
func (ListClustersTool) Execute(ctx context.Context, _ any, deps tools.Deps) (tools.Envelope, error) {
	if deps.AWS == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "eks_list_clusters requires --region; no AWS client is configured",
			Retryable: false,
		}, nil
	}

	names, err := withEKSBreaker(deps, func() (any, error) {
		return deps.AWS.ListClusters(ctx)
	})
	if err != nil {
		if guard.IsOpenCircuit(err) {
			return tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}, nil
		}
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error(), Retryable: true}, nil
	}

	list := names.([]string)
	data, truncated := tools.TruncateForModel(list, deps.Limits.MaxToolBytes)
	sumText := fmt.Sprintf("Found %d cluster(s) in region %s", len(list), deps.Target.Region)
	if truncated {
		sumText += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sumText,
		Data:      data,
		Truncated: truncated,
	}, nil
}

// DescribeClusterArgs holds the arguments for the eks_describe_cluster tool.
type DescribeClusterArgs struct {
	Name string `json:"name"`
}

// DescribeClusterTool implements tools.Tool for eks_describe_cluster.
type DescribeClusterTool struct{}

// Name returns the tool identifier.
func (DescribeClusterTool) Name() string { return "eks_describe_cluster" }

// Description returns a short summary for the model.
func (DescribeClusterTool) Description() string {
	return "Describe an EKS cluster: endpoint, version, status, and platform version."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeClusterTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{"name":{"type":"string","description":"EKS cluster name","minLength":1,"maxLength":100}},
		"required":["name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeClusterTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeClusterArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "name is required"}
	}
	if len(a.Name) > 100 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "name must be ≤100 characters"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (DescribeClusterTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if deps.AWS == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "eks_describe_cluster requires --cluster/--region flags; no AWS client is configured",
			Retryable: false,
		}, nil
	}
	a := args.(DescribeClusterArgs)

	result, err := withEKSBreaker(deps, func() (any, error) {
		return deps.AWS.DescribeCluster(ctx, a.Name)
	})
	if err != nil {
		if guard.IsOpenCircuit(err) {
			return tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}, nil
		}
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error(), Retryable: true}, nil
	}

	cluster := result.(*eksTypes.Cluster)
	type clusterSummary struct {
		Name            *string `json:"name"`
		Status          string  `json:"status"`
		Version         *string `json:"version"`
		PlatformVersion *string `json:"platform_version"`
		Endpoint        *string `json:"endpoint"`
	}
	s := clusterSummary{
		Name:            cluster.Name,
		Status:          string(cluster.Status),
		Version:         cluster.Version,
		PlatformVersion: cluster.PlatformVersion,
		Endpoint:        cluster.Endpoint,
	}
	data, _ := json.Marshal(s)
	return tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: fmt.Sprintf("Cluster %q: status=%s version=%s", safeStr(cluster.Name), cluster.Status, safeStr(cluster.Version)),
		Data:    json.RawMessage(data),
	}, nil
}

// withEKSBreaker calls fn through deps.Breakers.EKS when available.
func withEKSBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil {
		return guard.Execute(deps.Breakers.EKS, fn)
	}
	return fn()
}

func safeStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
