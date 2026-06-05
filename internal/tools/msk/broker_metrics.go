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
	"strings"

	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

// BrokerMetricsArgs holds the arguments for msk_get_broker_metrics.
type BrokerMetricsArgs struct {
	ClusterName string `json:"cluster_name"`
	BrokerID    string `json:"broker_id,omitempty"`
	StartTime   string `json:"start_time,omitempty"`
	EndTime     string `json:"end_time,omitempty"`
	Period      int32  `json:"period,omitempty"`
}

// GetBrokerMetricsTool implements tools.Tool for msk_get_broker_metrics.
type GetBrokerMetricsTool struct{}

// Name returns the tool identifier.
func (GetBrokerMetricsTool) Name() string { return "msk_get_broker_metrics" }

// Description returns a short summary for the model.
func (GetBrokerMetricsTool) Description() string {
	return "Retrieve MSK broker-level metrics (CpuUser, KafkaDataLogsDiskUsed, UnderReplicatedPartitions) when broker_id is provided, and ActiveControllerCount for the cluster, from CloudWatch. Read-only. Requires --enable-msk."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetBrokerMetricsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"cluster_name":{"type":"string","description":"Name of the MSK cluster"},
			"broker_id":{"type":"string","description":"Optional broker ID to scope metrics to"},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"period":{"type":"integer","description":"Aggregation period in seconds; a multiple of 60 between 60 and 86400 (0 or omitted uses the default of 300)","minimum":0,"maximum":86400}
		},
		"required":["cluster_name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetBrokerMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a BrokerMetricsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	a.ClusterName = strings.TrimSpace(a.ClusterName)
	a.BrokerID = strings.TrimSpace(a.BrokerID)
	a.StartTime = strings.TrimSpace(a.StartTime)
	a.EndTime = strings.TrimSpace(a.EndTime)
	if a.ClusterName == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "cluster_name is required"}
	}
	period, penv := validatePeriod(a.Period)
	if penv != nil {
		return nil, penv
	}
	a.Period = period
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetBrokerMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(BrokerMetricsArgs)

	clusterDims := []cwtools.Dimension{
		{Name: "Cluster Name", Value: a.ClusterName},
	}

	var specs []cwtools.MetricSpec
	if a.BrokerID != "" {
		brokerDims := []cwtools.Dimension{
			{Name: "Cluster Name", Value: a.ClusterName},
			{Name: "Broker ID", Value: a.BrokerID},
		}
		specs = []cwtools.MetricSpec{
			{ID: "cpu_user", MetricName: "CpuUser", Dimensions: brokerDims, Stat: "Average", Period: a.Period},
			{ID: "disk_used", MetricName: "KafkaDataLogsDiskUsed", Dimensions: brokerDims, Stat: "Average", Period: a.Period},
			{ID: "under_replicated", MetricName: "UnderReplicatedPartitions", Dimensions: brokerDims, Stat: "Maximum", Period: a.Period},
			{ID: "active_controller", MetricName: "ActiveControllerCount", Dimensions: clusterDims, Stat: "Maximum", Period: a.Period},
		}
	} else {
		specs = []cwtools.MetricSpec{
			{ID: "active_controller", MetricName: "ActiveControllerCount", Dimensions: clusterDims, Stat: "Maximum", Period: a.Period},
		}
	}

	return runMSKMetricRead(ctx, deps, "msk_get_broker_metrics", a.StartTime, a.EndTime, specs,
		func(total int) string {
			return fmt.Sprintf("Cluster %s: broker metrics retrieved (%d datapoints)",
				tools.ScrubRedact(a.ClusterName), total)
		})
}
