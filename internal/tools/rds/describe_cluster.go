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

package rds

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// DescribeClusterArgs holds the arguments for rds_describe_cluster.
type DescribeClusterArgs struct {
	DBClusterIdentifier string `json:"db_cluster_identifier"`
}

// DescribeClusterTool implements rds_describe_cluster.
type DescribeClusterTool struct{}

// Name returns the tool identifier.
func (DescribeClusterTool) Name() string { return "rds_describe_cluster" }

// Description returns a short summary for the model.
func (DescribeClusterTool) Description() string {
	return "Describe an Aurora / RDS DB cluster topology: status, engine, engine mode and version, writer and reader members with promotion tiers, and the cluster and reader endpoints. Read-only. Requires --enable-rds."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeClusterTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"db_cluster_identifier":{"type":"string","description":"DB cluster identifier or ARN, e.g. 'prod-aurora'","minLength":1,"maxLength":255}
		},
		"required":["db_cluster_identifier"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeClusterTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeClusterArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.DBClusterIdentifier = strings.TrimSpace(a.DBClusterIdentifier)
	if a.DBClusterIdentifier == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "db_cluster_identifier is required"}
	}
	if len(a.DBClusterIdentifier) > maxIdentifierLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("db_cluster_identifier must be ≤%d characters", maxIdentifierLen)}
	}
	return a, nil
}

type clusterMember struct {
	Identifier string `json:"identifier"`
	Role       string `json:"role"`
	// PromotionTier is a pointer so a tier of 0 (the highest-priority Aurora
	// failover tier) is emitted rather than dropped by omitempty; it is omitted
	// only when AWS did not report a tier.
	PromotionTier *int32 `json:"promotion_tier,omitempty"`
}

type clusterInfo struct {
	Identifier       string          `json:"identifier"`
	Status           string          `json:"status,omitempty"`
	Engine           string          `json:"engine,omitempty"`
	EngineMode       string          `json:"engine_mode,omitempty"`
	EngineVersion    string          `json:"engine_version,omitempty"`
	Endpoint         string          `json:"endpoint,omitempty"`
	ReaderEndpoint   string          `json:"reader_endpoint,omitempty"`
	Port             int32           `json:"port,omitempty"`
	MultiAZ          bool            `json:"multi_az"`
	StorageEncrypted bool            `json:"storage_encrypted"`
	Members          []clusterMember `json:"members,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeClusterTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cl, env := requireRDS(deps, "rds_describe_cluster")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeClusterArgs)

	res, err := withRDSBreaker(deps, func() (any, error) {
		return cl.DescribeDBClusters(ctx, &awsrds.DescribeDBClustersInput{
			DBClusterIdentifier: aws.String(a.DBClusterIdentifier),
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "RDS DescribeDBClusters failed")
	}
	out := res.(*awsrds.DescribeDBClustersOutput)

	if len(out.DBClusters) == 0 {
		return tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: fmt.Sprintf("no RDS DB cluster found with identifier %q", tools.ScrubRedact(a.DBClusterIdentifier)),
		}, nil
	}

	info := toClusterInfo(out.DBClusters[0])
	data, truncated := tools.TruncateForModel(info, deps.Limits.MaxToolBytes)

	writers := 0
	for _, m := range info.Members {
		if m.Role == "writer" {
			writers++
		}
	}
	summary := fmt.Sprintf("RDS cluster %q: %s, %s %s, %d member(s) (%d writer)",
		info.Identifier, info.Status, info.Engine, info.EngineVersion, len(info.Members), writers)
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"rds_describe_instance", "rds_get_capacity_metrics", "rds_describe_events"},
	}, nil
}

func toClusterInfo(in rdstypes.DBCluster) clusterInfo {
	info := clusterInfo{
		Identifier:       tools.ScrubRedact(aws.ToString(in.DBClusterIdentifier)),
		Status:           aws.ToString(in.Status),
		Engine:           aws.ToString(in.Engine),
		EngineMode:       aws.ToString(in.EngineMode),
		EngineVersion:    aws.ToString(in.EngineVersion),
		Endpoint:         tools.ScrubRedact(aws.ToString(in.Endpoint)),
		ReaderEndpoint:   tools.ScrubRedact(aws.ToString(in.ReaderEndpoint)),
		Port:             aws.ToInt32(in.Port),
		MultiAZ:          aws.ToBool(in.MultiAZ),
		StorageEncrypted: aws.ToBool(in.StorageEncrypted),
	}
	for _, m := range in.DBClusterMembers {
		role := "reader"
		if aws.ToBool(m.IsClusterWriter) {
			role = "writer"
		}
		info.Members = append(info.Members, clusterMember{
			Identifier:    tools.ScrubRedact(aws.ToString(m.DBInstanceIdentifier)),
			Role:          role,
			PromotionTier: m.PromotionTier,
		})
	}
	return info
}
