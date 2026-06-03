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

// DescribeInstanceArgs holds the arguments for rds_describe_instance.
type DescribeInstanceArgs struct {
	DBInstanceIdentifier string `json:"db_instance_identifier"`
}

// DescribeInstanceTool implements rds_describe_instance.
type DescribeInstanceTool struct{}

// Name returns the tool identifier.
func (DescribeInstanceTool) Name() string { return "rds_describe_instance" }

// Description returns a short summary for the model.
func (DescribeInstanceTool) Description() string {
	return "Describe a single RDS DB instance: status, engine and version, instance class, storage (size/type/IOPS), Multi-AZ, parameter groups, and endpoint. Read-only. Requires --enable-rds."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeInstanceTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"db_instance_identifier":{"type":"string","description":"DB instance identifier or ARN, e.g. 'prod-db'","minLength":1,"maxLength":255}
		},
		"required":["db_instance_identifier"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeInstanceTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeInstanceArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.DBInstanceIdentifier = strings.TrimSpace(a.DBInstanceIdentifier)
	if a.DBInstanceIdentifier == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "db_instance_identifier is required"}
	}
	if len(a.DBInstanceIdentifier) > maxIdentifierLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("db_instance_identifier must be ≤%d characters", maxIdentifierLen)}
	}
	return a, nil
}

type instanceInfo struct {
	Identifier          string   `json:"identifier"`
	Status              string   `json:"status,omitempty"`
	Engine              string   `json:"engine,omitempty"`
	EngineVersion       string   `json:"engine_version,omitempty"`
	InstanceClass       string   `json:"instance_class,omitempty"`
	AllocatedStorageGB  int32    `json:"allocated_storage_gb,omitempty"`
	StorageType         string   `json:"storage_type,omitempty"`
	IOPS                int32    `json:"iops,omitempty"`
	MultiAZ             bool     `json:"multi_az"`
	AvailabilityZone    string   `json:"availability_zone,omitempty"`
	Endpoint            string   `json:"endpoint,omitempty"`
	ParameterGroups     []string `json:"parameter_groups,omitempty"`
	StorageEncrypted    bool     `json:"storage_encrypted"`
	PubliclyAccessible  bool     `json:"publicly_accessible"`
	DBClusterIdentifier string   `json:"db_cluster_identifier,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeInstanceTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cl, env := requireRDS(deps, "rds_describe_instance")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeInstanceArgs)

	res, err := withRDSBreaker(deps, func() (any, error) {
		return cl.DescribeDBInstances(ctx, &awsrds.DescribeDBInstancesInput{
			DBInstanceIdentifier: aws.String(a.DBInstanceIdentifier),
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "RDS DescribeDBInstances failed")
	}
	out := res.(*awsrds.DescribeDBInstancesOutput)

	if len(out.DBInstances) == 0 {
		return tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: fmt.Sprintf("no RDS DB instance found with identifier %q", tools.ScrubRedact(a.DBInstanceIdentifier)),
		}, nil
	}

	info := toInstanceInfo(out.DBInstances[0])
	data, truncated := tools.TruncateForModel(info, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("RDS instance %q: %s, %s %s, class %s",
		info.Identifier, info.Status, info.Engine, info.EngineVersion, info.InstanceClass)
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"rds_get_capacity_metrics", "rds_get_io_metrics", "rds_describe_events"},
	}, nil
}

func toInstanceInfo(in rdstypes.DBInstance) instanceInfo {
	info := instanceInfo{
		Identifier:          tools.ScrubRedact(aws.ToString(in.DBInstanceIdentifier)),
		Status:              aws.ToString(in.DBInstanceStatus),
		Engine:              aws.ToString(in.Engine),
		EngineVersion:       aws.ToString(in.EngineVersion),
		InstanceClass:       aws.ToString(in.DBInstanceClass),
		AllocatedStorageGB:  aws.ToInt32(in.AllocatedStorage),
		StorageType:         aws.ToString(in.StorageType),
		IOPS:                aws.ToInt32(in.Iops),
		MultiAZ:             aws.ToBool(in.MultiAZ),
		AvailabilityZone:    aws.ToString(in.AvailabilityZone),
		StorageEncrypted:    aws.ToBool(in.StorageEncrypted),
		PubliclyAccessible:  aws.ToBool(in.PubliclyAccessible),
		DBClusterIdentifier: tools.ScrubRedact(aws.ToString(in.DBClusterIdentifier)),
	}
	if in.Endpoint != nil {
		info.Endpoint = tools.ScrubRedact(fmt.Sprintf("%s:%d", aws.ToString(in.Endpoint.Address), aws.ToInt32(in.Endpoint.Port)))
	}
	for _, pg := range in.DBParameterGroups {
		info.ParameterGroups = append(info.ParameterGroups, tools.ScrubRedact(aws.ToString(pg.DBParameterGroupName)))
	}
	return info
}
