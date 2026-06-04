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

package msk

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kafka"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// DescribeClusterArgs holds the arguments for the msk_describe_cluster tool.
type DescribeClusterArgs struct {
	ClusterArn string `json:"cluster_arn"`
}

// DescribeClusterTool implements tools.Tool for msk_describe_cluster.
type DescribeClusterTool struct{}

// Name returns the tool identifier.
func (DescribeClusterTool) Name() string { return "msk_describe_cluster" }

// Description returns a short summary for the model.
func (DescribeClusterTool) Description() string {
	return "Describe an Amazon MSK cluster: retrieves broker count, instance type, state, version, and bootstrap brokers. Read-only. Requires --enable-msk."
}

// Schema returns the JSON Schema for the tool's arguments.
func (DescribeClusterTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"cluster_arn":{"type":"string","description":"ARN of the MSK cluster to describe"}
		},
		"required":["cluster_arn"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (DescribeClusterTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a DescribeClusterArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.ClusterArn == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "cluster_arn is required"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (DescribeClusterTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	k, env := requireKafka(deps, "msk_describe_cluster")
	if env != nil {
		return *env, nil
	}
	a := args.(DescribeClusterArgs)

	// Fetch cluster details
	res, err := withMSKBreaker(deps, func() (any, error) {
		return k.DescribeCluster(ctx, &kafka.DescribeClusterInput{ClusterArn: aws.String(a.ClusterArn)})
	})
	if err != nil {
		if guard.IsOpenCircuit(err) {
			return tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}, nil
		}
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error(), Retryable: true}, nil
	}
	out := res.(*kafka.DescribeClusterOutput)
	info := out.ClusterInfo

	// Fetch bootstrap brokers
	bootRes, err := withMSKBreaker(deps, func() (any, error) {
		return k.GetBootstrapBrokers(ctx, &kafka.GetBootstrapBrokersInput{ClusterArn: aws.String(a.ClusterArn)})
	})
	var bootPlain, bootTLS, bootSASL string
	if err == nil {
		bootOut := bootRes.(*kafka.GetBootstrapBrokersOutput)
		bootPlain = safeStr(bootOut.BootstrapBrokerString)
		bootTLS = safeStr(bootOut.BootstrapBrokerStringTls)
		bootSASL = safeStr(bootOut.BootstrapBrokerStringSaslIam)
	}

	var instanceType string
	var subnets []string
	var storageGB int32
	if info.BrokerNodeGroupInfo != nil {
		instanceType = safeStr(info.BrokerNodeGroupInfo.InstanceType)
		subnets = info.BrokerNodeGroupInfo.ClientSubnets
		if info.BrokerNodeGroupInfo.StorageInfo != nil && info.BrokerNodeGroupInfo.StorageInfo.EbsStorageInfo != nil {
			storageGB = aws.ToInt32(info.BrokerNodeGroupInfo.StorageInfo.EbsStorageInfo.VolumeSize)
		}
	}

	type bootstrapSummary struct {
		Plaintext string `json:"plaintext,omitempty"`
		TLS       string `json:"tls,omitempty"`
		SASLIAM   string `json:"sasl_iam,omitempty"`
	}

	type clusterSummary struct {
		ClusterName        string           `json:"cluster_name"`
		ClusterArn         string           `json:"cluster_arn"`
		State              string           `json:"state"`
		KafkaVersion       string           `json:"kafka_version"`
		EnhancedMonitoring string           `json:"enhanced_monitoring"`
		BrokerNodes        int32            `json:"broker_nodes"`
		InstanceType       string           `json:"instance_type,omitempty"`
		ClientSubnets      []string         `json:"client_subnets,omitempty"`
		StorageGB          int32            `json:"storage_gb,omitempty"`
		BootstrapBrokers   bootstrapSummary `json:"bootstrap_brokers"`
	}

	s := clusterSummary{
		ClusterName:        safeStr(info.ClusterName),
		ClusterArn:         safeStr(info.ClusterArn),
		State:              string(info.State),
		KafkaVersion:       safeStr(info.CurrentVersion),
		EnhancedMonitoring: string(info.EnhancedMonitoring),
		BrokerNodes:        aws.ToInt32(info.NumberOfBrokerNodes),
		InstanceType:       instanceType,
		ClientSubnets:      subnets,
		StorageGB:          storageGB,
		BootstrapBrokers: bootstrapSummary{
			Plaintext: bootPlain,
			TLS:       bootTLS,
			SASLIAM:   bootSASL,
		},
	}

	data, _ := json.Marshal(s)
	sumText := fmt.Sprintf("Cluster %s: state=%s version=%s brokers=%d", s.ClusterName, s.State, s.KafkaVersion, s.BrokerNodes)

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sumText,
		Data:      json.RawMessage(data),
		NextTools: []string{"msk_get_partition_lag_metric", "msk_get_broker_metrics"},
	}, nil
}
