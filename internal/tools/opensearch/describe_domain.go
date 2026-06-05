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

package opensearch

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	ostypes "github.com/aws/aws-sdk-go-v2/service/opensearch/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// DescribeDomainArgs holds the arguments for opensearch_describe_domain.
type DescribeDomainArgs struct {
	DomainName string `json:"domain_name"`
}

// DescribeDomainTool implements opensearch_describe_domain.
type DescribeDomainTool struct{}

// Name returns the tool identifier.
func (DescribeDomainTool) Name() string { return "opensearch_describe_domain" }

// Description returns a short summary for the model.
func (DescribeDomainTool) Description() string {
	return "Describe an Amazon OpenSearch Service domain: processing/upgrade state, engine version, instance count/type, dedicated master and zone-awareness config, and EBS storage settings. Read-only. Requires --enable-opensearch."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeDomainTool) Schema() json.RawMessage { return domainOnlySchema() }

// Validate parses and validates raw JSON arguments.
func (DescribeDomainTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeDomainArgs
	if env := parseDomainArgs(raw, &a, &a.DomainName); env != nil {
		return nil, env
	}
	return a, nil
}

type clusterConfigInfo struct {
	InstanceType           string `json:"instance_type,omitempty"`
	InstanceCount          int32  `json:"instance_count,omitempty"`
	DedicatedMasterEnabled bool   `json:"dedicated_master_enabled"`
	DedicatedMasterType    string `json:"dedicated_master_type,omitempty"`
	DedicatedMasterCount   int32  `json:"dedicated_master_count,omitempty"`
	ZoneAwarenessEnabled   bool   `json:"zone_awareness_enabled"`
	WarmEnabled            bool   `json:"warm_enabled"`
	WarmType               string `json:"warm_type,omitempty"`
	WarmCount              int32  `json:"warm_count,omitempty"`
}

type ebsInfo struct {
	Enabled    bool   `json:"enabled"`
	VolumeType string `json:"volume_type,omitempty"`
	VolumeSize int32  `json:"volume_size_gb,omitempty"`
	Iops       int32  `json:"iops,omitempty"`
	Throughput int32  `json:"throughput,omitempty"`
}

type domainInfo struct {
	Name              string             `json:"name"`
	ID                string             `json:"id,omitempty"`
	ARN               string             `json:"arn,omitempty"`
	EngineVersion     string             `json:"engine_version,omitempty"`
	Endpoint          string             `json:"endpoint,omitempty"`
	Created           bool               `json:"created"`
	Deleted           bool               `json:"deleted"`
	Processing        bool               `json:"processing"`
	UpgradeProcessing bool               `json:"upgrade_processing"`
	ProcessingStatus  string             `json:"processing_status,omitempty"`
	Cluster           *clusterConfigInfo `json:"cluster,omitempty"`
	EBS               *ebsInfo           `json:"ebs,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (DescribeDomainTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	client, env := requireOpenSearch(deps, "opensearch_describe_domain")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeDomainArgs)

	status, env, err := describeDomainStatus(ctx, deps, client, a.DomainName)
	if err != nil {
		return tools.Envelope{}, err
	}
	if env != nil {
		return *env, nil
	}

	info := buildDomainInfo(status)
	data, truncated := tools.TruncateForModel(info, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Domain %q: engine=%s processing=%t nodes=%d type=%s",
		info.Name, info.EngineVersion, info.Processing, info.instanceCount(), info.instanceType())
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"opensearch_get_cluster_health", "opensearch_get_capacity_metrics"},
	}, nil
}

func (d domainInfo) instanceCount() int32 {
	if d.Cluster == nil {
		return 0
	}
	return d.Cluster.InstanceCount
}

func (d domainInfo) instanceType() string {
	if d.Cluster == nil {
		return ""
	}
	return d.Cluster.InstanceType
}

// buildDomainInfo flattens an opensearch DomainStatus into the closed shape
// returned to the model. The ARN and domain id are passed through ScrubRedact
// for consistency with the other AWS tools, which defensively scrub identifiers
// before returning them to the model.
func buildDomainInfo(s *ostypes.DomainStatus) domainInfo {
	info := domainInfo{
		Name:              aws.ToString(s.DomainName),
		ID:                tools.ScrubRedact(aws.ToString(s.DomainId)),
		ARN:               tools.ScrubRedact(aws.ToString(s.ARN)),
		EngineVersion:     aws.ToString(s.EngineVersion),
		Endpoint:          aws.ToString(s.Endpoint),
		Created:           aws.ToBool(s.Created),
		Deleted:           aws.ToBool(s.Deleted),
		Processing:        aws.ToBool(s.Processing),
		UpgradeProcessing: aws.ToBool(s.UpgradeProcessing),
		ProcessingStatus:  string(s.DomainProcessingStatus),
	}
	if c := s.ClusterConfig; c != nil {
		info.Cluster = &clusterConfigInfo{
			InstanceType:           string(c.InstanceType),
			InstanceCount:          aws.ToInt32(c.InstanceCount),
			DedicatedMasterEnabled: aws.ToBool(c.DedicatedMasterEnabled),
			DedicatedMasterType:    string(c.DedicatedMasterType),
			DedicatedMasterCount:   aws.ToInt32(c.DedicatedMasterCount),
			ZoneAwarenessEnabled:   aws.ToBool(c.ZoneAwarenessEnabled),
			WarmEnabled:            aws.ToBool(c.WarmEnabled),
			WarmType:               string(c.WarmType),
			WarmCount:              aws.ToInt32(c.WarmCount),
		}
	}
	if e := s.EBSOptions; e != nil {
		info.EBS = &ebsInfo{
			Enabled:    aws.ToBool(e.EBSEnabled),
			VolumeType: string(e.VolumeType),
			VolumeSize: aws.ToInt32(e.VolumeSize),
			Iops:       aws.ToInt32(e.Iops),
			Throughput: aws.ToInt32(e.Throughput),
		}
	}
	return info
}
