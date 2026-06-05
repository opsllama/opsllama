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
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kafka"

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
			"cluster_arn":{"type":"string","description":"ARN of the MSK cluster to describe","minLength":1,"maxLength":2048}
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
	a.ClusterArn = strings.TrimSpace(a.ClusterArn)
	if a.ClusterArn == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "cluster_arn is required"}
	}
	if len(a.ClusterArn) > 2048 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "cluster_arn exceeds 2048 characters"}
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

	// Fetch cluster details.
	res, err := withMSKBreaker(deps, func() (any, error) {
		return k.DescribeCluster(ctx, &kafka.DescribeClusterInput{ClusterArn: aws.String(a.ClusterArn)})
	})
	if err != nil {
		// MapExecutionError returns a non-nil error for context
		// cancellation/deadline, maps breaker-open consistently, and scrubs
		// general error messages.
		return tools.MapExecutionError(err, "msk_describe_cluster failed")
	}
	out, ok := res.(*kafka.DescribeClusterOutput)
	if !ok || out == nil || out.ClusterInfo == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "msk_describe_cluster: AWS returned no cluster information",
			Retryable: true,
		}, nil
	}
	info := out.ClusterInfo

	// Fetch bootstrap brokers (best-effort): a missing IAM permission or a
	// transient cluster state should not fail the whole describe, but the
	// incompleteness is reported in the output and summary. Context
	// cancellation/deadline still propagates so the agent loop stops promptly.
	bootRes, bootErr := withMSKBreaker(deps, func() (any, error) {
		return k.GetBootstrapBrokers(ctx, &kafka.GetBootstrapBrokersInput{ClusterArn: aws.String(a.ClusterArn)})
	})
	boot, bootErrMsg, err := parseBootstrapBrokers(bootRes, bootErr)
	if err != nil {
		return tools.Envelope{}, err
	}

	instanceType, subnets, storageGB := parseBrokerNodeGroup(out)

	// KafkaVersion is the broker software version (CurrentBrokerSoftwareInfo),
	// not ClusterInfo.CurrentVersion — the latter is an opaque configuration
	// concurrency token used by update operations, not the Kafka version.
	var kafkaVersion string
	if info.CurrentBrokerSoftwareInfo != nil {
		kafkaVersion = safeStr(info.CurrentBrokerSoftwareInfo.KafkaVersion)
	}

	s := clusterSummary{
		ClusterName:           tools.ScrubRedact(safeStr(info.ClusterName)),
		ClusterArn:            tools.ScrubRedact(safeStr(info.ClusterArn)),
		State:                 string(info.State),
		KafkaVersion:          tools.ScrubRedact(kafkaVersion),
		EnhancedMonitoring:    string(info.EnhancedMonitoring),
		BrokerNodes:           aws.ToInt32(info.NumberOfBrokerNodes),
		InstanceType:          tools.ScrubRedact(instanceType),
		ClientSubnets:         subnets,
		StorageGB:             storageGB,
		BootstrapBrokers:      boot,
		BootstrapBrokersError: bootErrMsg,
	}

	data, truncated := tools.TruncateForModel(s, deps.Limits.MaxToolBytes)
	sumText := fmt.Sprintf("Cluster %s: state=%s version=%s brokers=%d",
		tools.ScrubRedact(s.ClusterName), s.State, s.KafkaVersion, s.BrokerNodes)
	if bootErrMsg != "" {
		sumText += " (bootstrap brokers unavailable)"
	}
	if truncated {
		sumText += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   sumText,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"msk_get_partition_lag_metric", "msk_get_broker_metrics"},
	}, nil
}

// bootstrapSummary holds the cluster's bootstrap broker connection strings by
// security protocol. Fields are omitted when empty.
type bootstrapSummary struct {
	Plaintext string `json:"plaintext,omitempty"`
	TLS       string `json:"tls,omitempty"`
	SASLIAM   string `json:"sasl_iam,omitempty"`
}

// clusterSummary is the model-facing JSON shape for msk_describe_cluster.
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
	// BootstrapBrokersError is set when GetBootstrapBrokers failed (e.g. missing
	// IAM permission); the rest of the cluster data is still returned. Omitted on
	// success.
	BootstrapBrokersError string `json:"bootstrap_brokers_error,omitempty"`
}

func parseBrokerNodeGroup(out *kafka.DescribeClusterOutput) (instanceType string, subnets []string, storageGB int32) {
	if out == nil || out.ClusterInfo == nil || out.ClusterInfo.BrokerNodeGroupInfo == nil {
		return "", nil, 0
	}
	nodeGroup := out.ClusterInfo.BrokerNodeGroupInfo
	instanceType = safeStr(nodeGroup.InstanceType)
	for _, sn := range nodeGroup.ClientSubnets {
		subnets = append(subnets, tools.ScrubRedact(sn))
	}
	if nodeGroup.StorageInfo != nil && nodeGroup.StorageInfo.EbsStorageInfo != nil {
		storageGB = aws.ToInt32(nodeGroup.StorageInfo.EbsStorageInfo.VolumeSize)
	}
	return instanceType, subnets, storageGB
}

func parseBootstrapBrokers(bootRes any, bootErr error) (bootstrapSummary, string, error) {
	var boot bootstrapSummary
	var bootErrMsg string
	switch {
	case bootErr == nil:
		bootOut, _ := bootRes.(*kafka.GetBootstrapBrokersOutput)
		if bootOut != nil {
			boot = bootstrapSummary{
				Plaintext: tools.ScrubRedact(safeStr(bootOut.BootstrapBrokerString)),
				TLS:       tools.ScrubRedact(safeStr(bootOut.BootstrapBrokerStringTls)),
				SASLIAM:   tools.ScrubRedact(safeStr(bootOut.BootstrapBrokerStringSaslIam)),
			}
		}
	case errors.Is(bootErr, context.Canceled) || errors.Is(bootErr, context.DeadlineExceeded):
		return bootstrapSummary{}, "", bootErr
	default:
		bootErrMsg = tools.ScrubRedact(bootErr.Error())
	}
	return boot, bootErrMsg, nil
}
