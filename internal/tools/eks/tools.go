package eks

import (
	"context"
	"encoding/json"
	"fmt"

	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"

	"github.com/thiago-gonzaga/sre-agent/internal/guard"
	"github.com/thiago-gonzaga/sre-agent/internal/tools"
)

// ─── eks_list_clusters ────────────────────────────────────────────────────────

// ListClustersTool lists EKS clusters in the target region/profile.
type ListClustersTool struct{}

func (ListClustersTool) Name() string { return "eks_list_clusters" }
func (ListClustersTool) Description() string {
	return "List all EKS cluster names visible in the resolved AWS account and region."
}
func (ListClustersTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{},"required":[]}`)
}
func (ListClustersTool) Validate(_ json.RawMessage) (any, *tools.Envelope) { return struct{}{}, nil }
func (ListClustersTool) Execute(ctx context.Context, _ any, deps tools.Deps) (tools.Envelope, error) {
	if deps.AWS == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "eks_list_clusters requires --cluster/--region flags; no AWS client is configured",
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
	data, _ := json.Marshal(list)
	return tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: fmt.Sprintf("Found %d cluster(s) in region %s", len(list), deps.Target.Region),
		Data:    json.RawMessage(data),
	}, nil
}

// ─── eks_describe_cluster ─────────────────────────────────────────────────────

type DescribeClusterArgs struct {
	Name string `json:"name"`
}

type DescribeClusterTool struct{}

func (DescribeClusterTool) Name() string { return "eks_describe_cluster" }
func (DescribeClusterTool) Description() string {
	return "Describe an EKS cluster: endpoint, version, status, and platform version."
}
func (DescribeClusterTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{"name":{"type":"string","description":"EKS cluster name","minLength":1,"maxLength":100}},
		"required":["name"]
	}`)
}
func (DescribeClusterTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeClusterArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "name is required"}
	}
	return a, nil
}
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
