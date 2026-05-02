package eks

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/thiago-gonzaga/sre-agent/internal/clients"
	"github.com/thiago-gonzaga/sre-agent/internal/tools"
)

// EKSDeps extends tools.Deps with the AWS client needed by EKS tools.
type EKSDeps struct {
	tools.Deps
	AWS *clients.AWSClients
}

// ─── eks_list_clusters ────────────────────────────────────────────────────────

// ListClustersTool lists EKS clusters in the target region/profile.
type ListClustersTool struct{}

func (ListClustersTool) Name() string { return "eks_list_clusters" }
func (ListClustersTool) Description() string {
	return "List all EKS cluster names visible in the resolved AWS account and region."
}
func (ListClustersTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{},"required":[]}`)
}
func (ListClustersTool) Validate(raw json.RawMessage) (any, *tools.Envelope) { return struct{}{}, nil }
func (ListClustersTool) Execute(ctx context.Context, _ any, deps tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{
		Outcome:   tools.OutcomeError,
		Summary:   "eks_list_clusters requires EKSDeps; call via EKS tool executor",
		Retryable: false,
	}, nil
}

// ExecListClusters is the actual EKS implementation called with EKSDeps.
func ExecListClusters(ctx context.Context, aws *clients.AWSClients, dep tools.Deps) tools.Envelope {
	names, err := aws.ListClusters(ctx)
	if err != nil {
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error(), Retryable: true}
	}
	data, _ := json.Marshal(names)
	return tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: fmt.Sprintf("Found %d cluster(s) in region %s", len(names), dep.Target.Region),
		Data:    json.RawMessage(data),
	}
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
		"properties":{"name":{"type":"string","description":"EKS cluster name"}},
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
func (DescribeClusterTool) Execute(ctx context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{Outcome: tools.OutcomeError, Summary: "requires EKSDeps"}, nil
}

func ExecDescribeCluster(ctx context.Context, aws *clients.AWSClients, name string, dep tools.Deps) tools.Envelope {
	cluster, err := aws.DescribeCluster(ctx, name)
	if err != nil {
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error(), Retryable: true}
	}
	type summary struct {
		Name            *string `json:"name"`
		Status          string  `json:"status"`
		Version         *string `json:"version"`
		PlatformVersion *string `json:"platform_version"`
		Endpoint        *string `json:"endpoint"`
	}
	s := summary{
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
	}
}

func safeStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
