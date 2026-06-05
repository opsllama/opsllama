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

// PartitionLagArgs holds the arguments for msk_get_partition_lag_metric.
type PartitionLagArgs struct {
	ClusterName   string `json:"cluster_name"`
	ConsumerGroup string `json:"consumer_group"`
	Topic         string `json:"topic,omitempty"`
	StartTime     string `json:"start_time,omitempty"`
	EndTime       string `json:"end_time,omitempty"`
	Period        int32  `json:"period,omitempty"`
}

// GetPartitionLagMetricTool implements tools.Tool for msk_get_partition_lag_metric.
type GetPartitionLagMetricTool struct{}

// Name returns the tool identifier.
func (GetPartitionLagMetricTool) Name() string { return "msk_get_partition_lag_metric" }

// Description returns a short summary for the model.
func (GetPartitionLagMetricTool) Description() string {
	return "Retrieve MSK consumer group lag metrics (SumOffsetLag, MaxOffsetLag, EstimatedMaxTimeLag) from CloudWatch. Read-only. Requires --enable-msk."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetPartitionLagMetricTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"cluster_name":{"type":"string","description":"Name of the MSK cluster"},
			"consumer_group":{"type":"string","description":"Kafka consumer group name"},
			"topic":{"type":"string","description":"Kafka topic name. Required: MSK publishes SumOffsetLag/MaxOffsetLag/EstimatedMaxTimeLag only with a Topic dimension, so omitting it returns no datapoints"},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"period":{"type":"integer","description":"Aggregation period in seconds; a multiple of 60 between 60 and 86400 (0 or omitted uses the default of 300)","minimum":0,"maximum":86400}
		},
		"required":["cluster_name","consumer_group","topic"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetPartitionLagMetricTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a PartitionLagArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	a.ClusterName = strings.TrimSpace(a.ClusterName)
	a.ConsumerGroup = strings.TrimSpace(a.ConsumerGroup)
	a.Topic = strings.TrimSpace(a.Topic)
	a.StartTime = strings.TrimSpace(a.StartTime)
	a.EndTime = strings.TrimSpace(a.EndTime)
	if a.ClusterName == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "cluster_name is required"}
	}
	if a.ConsumerGroup == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "consumer_group is required"}
	}
	// MSK publishes the consumer-lag metrics (SumOffsetLag, MaxOffsetLag,
	// EstimatedMaxTimeLag) only with a Topic dimension, so a query without one
	// matches no series and returns 0 datapoints. Require topic up front rather
	// than surfacing a misleading "no metrics found" result.
	if a.Topic == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "topic is required"}
	}
	period, penv := validatePeriod(a.Period)
	if penv != nil {
		return nil, penv
	}
	a.Period = period
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetPartitionLagMetricTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(PartitionLagArgs)

	// Topic is required (see Validate): MSK emits these consumer-lag metrics only
	// with all three dimensions.
	dims := []cwtools.Dimension{
		{Name: "Cluster Name", Value: a.ClusterName},
		{Name: "Consumer Group", Value: a.ConsumerGroup},
		{Name: "Topic", Value: a.Topic},
	}

	specs := []cwtools.MetricSpec{
		{ID: "sum_lag", MetricName: "SumOffsetLag", Dimensions: dims, Stat: "Sum", Period: a.Period},
		{ID: "max_lag", MetricName: "MaxOffsetLag", Dimensions: dims, Stat: "Maximum", Period: a.Period},
		{ID: "time_lag", MetricName: "EstimatedMaxTimeLag", Dimensions: dims, Stat: "Maximum", Period: a.Period},
	}

	return runMSKMetricRead(ctx, deps, "msk_get_partition_lag_metric", a.StartTime, a.EndTime, specs,
		func(total int) string {
			return fmt.Sprintf("Cluster %s: consumer group %s lag metrics retrieved (%d datapoints)",
				tools.ScrubRedact(a.ClusterName), tools.ScrubRedact(a.ConsumerGroup), total)
		})
}
