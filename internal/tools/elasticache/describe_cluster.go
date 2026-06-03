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

package elasticache

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/elasticache"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// DescribeClusterArgs holds the arguments for elasticache_describe_cluster.
type DescribeClusterArgs struct {
	CacheClusterID string `json:"cache_cluster_id"`
}

// DescribeClusterTool implements elasticache_describe_cluster.
type DescribeClusterTool struct{}

// Name returns the tool identifier.
func (DescribeClusterTool) Name() string { return "elasticache_describe_cluster" }

// Description returns a short summary for the model.
func (DescribeClusterTool) Description() string {
	return "Describe an ElastiCache cluster: node status, engine and version, node type, number of nodes, and replication group membership. Read-only. Requires --enable-elasticache."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeClusterTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"cache_cluster_id":{"type":"string","description":"ElastiCache cache cluster ID (a single node group / node, e.g. 'prod-redis-001')","minLength":1,"maxLength":256}
		},
		"required":["cache_cluster_id"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeClusterTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeClusterArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.CacheClusterID = strings.TrimSpace(a.CacheClusterID)
	if a.CacheClusterID == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "cache_cluster_id is required"}
	}
	if len(a.CacheClusterID) > maxClusterIDLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("cache_cluster_id must be ≤%d characters", maxClusterIDLen)}
	}
	return a, nil
}

type cacheNodeInfo struct {
	ID               string `json:"id"`
	Status           string `json:"status,omitempty"`
	AvailabilityZone string `json:"availability_zone,omitempty"`
	CreateTime       string `json:"create_time,omitempty"`
}

type clusterInfo struct {
	ID                 string          `json:"id"`
	Status             string          `json:"status,omitempty"`
	Engine             string          `json:"engine,omitempty"`
	EngineVersion      string          `json:"engine_version,omitempty"`
	NodeType           string          `json:"node_type,omitempty"`
	NumNodes           int32           `json:"num_nodes,omitempty"`
	ReplicationGroupID string          `json:"replication_group_id,omitempty"`
	AvailabilityZone   string          `json:"availability_zone,omitempty"`
	CreateTime         string          `json:"create_time,omitempty"`
	Nodes              []cacheNodeInfo `json:"nodes,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeClusterTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	ec, env := requireElastiCache(deps, "elasticache_describe_cluster")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeClusterArgs)

	res, err := withElastiCacheBreaker(deps, func() (any, error) {
		return ec.DescribeCacheClusters(ctx, &elasticache.DescribeCacheClustersInput{
			CacheClusterId:    aws.String(a.CacheClusterID),
			ShowCacheNodeInfo: aws.Bool(true),
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "ElastiCache DescribeCacheClusters failed")
	}
	out := res.(*elasticache.DescribeCacheClustersOutput)

	if len(out.CacheClusters) == 0 {
		return tools.Envelope{
			Outcome: tools.OutcomeOK,
			Summary: fmt.Sprintf("No ElastiCache cluster found with id %q", tools.ScrubRedact(a.CacheClusterID)),
		}, nil
	}

	c := out.CacheClusters[0]
	info := clusterInfo{
		ID:                 tools.ScrubRedact(aws.ToString(c.CacheClusterId)),
		Status:             aws.ToString(c.CacheClusterStatus),
		Engine:             aws.ToString(c.Engine),
		EngineVersion:      aws.ToString(c.EngineVersion),
		NodeType:           aws.ToString(c.CacheNodeType),
		NumNodes:           aws.ToInt32(c.NumCacheNodes),
		ReplicationGroupID: tools.ScrubRedact(aws.ToString(c.ReplicationGroupId)),
		AvailabilityZone:   aws.ToString(c.PreferredAvailabilityZone),
	}
	if c.CacheClusterCreateTime != nil {
		info.CreateTime = c.CacheClusterCreateTime.UTC().Format("2006-01-02T15:04:05Z07:00")
	}
	for _, n := range c.CacheNodes {
		ni := cacheNodeInfo{
			ID:               aws.ToString(n.CacheNodeId),
			Status:           aws.ToString(n.CacheNodeStatus),
			AvailabilityZone: aws.ToString(n.CustomerAvailabilityZone),
		}
		if n.CacheNodeCreateTime != nil {
			ni.CreateTime = n.CacheNodeCreateTime.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		info.Nodes = append(info.Nodes, ni)
	}

	data, truncated := tools.TruncateForModel(info, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Cluster %q: status=%s engine=%s %s node_type=%s nodes=%d",
		info.ID, info.Status, info.Engine, info.EngineVersion, info.NodeType, info.NumNodes)
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"elasticache_get_capacity_metrics", "elasticache_get_evictions_metric", "elasticache_describe_events"},
	}, nil
}
