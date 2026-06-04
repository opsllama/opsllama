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
	"math"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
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
			"topic":{"type":"string","description":"Optional Kafka topic name"},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"period":{"type":"integer","description":"Aggregation period in seconds (multiple of 60, default 300)"}
		},
		"required":["cluster_name","consumer_group"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetPartitionLagMetricTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a PartitionLagArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.ClusterName == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "cluster_name is required"}
	}
	if a.ConsumerGroup == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "consumer_group is required"}
	}
	if a.Period == 0 {
		a.Period = 300
	}
	if a.Period < 60 || a.Period%60 != 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 seconds"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetPartitionLagMetricTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cw, env := requireCloudWatch(deps, "msk_get_partition_lag_metric")
	if env != nil {
		return *env, nil
	}
	a := args.(PartitionLagArgs)

	start, end, wenv := resolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}

	// Range validations
	want := int(math.Ceil(end.Sub(start).Seconds() / float64(a.Period)))
	if want > 1440 {
		return tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: fmt.Sprintf("requested %d datapoints exceeds the cap of 1440; widen period or narrow the time range", want),
		}, nil
	}

	dims := []cwtypes.Dimension{
		{Name: aws.String("Cluster Name"), Value: aws.String(a.ClusterName)},
		{Name: aws.String("Consumer Group"), Value: aws.String(a.ConsumerGroup)},
	}
	if a.Topic != "" {
		dims = append(dims, cwtypes.Dimension{Name: aws.String("Topic"), Value: aws.String(a.Topic)})
	}

	input := &cloudwatch.GetMetricDataInput{
		StartTime:     aws.Time(start),
		EndTime:       aws.Time(end),
		MaxDatapoints: aws.Int32(1440),
		MetricDataQueries: []cwtypes.MetricDataQuery{
			{
				Id: aws.String("sum_lag"),
				MetricStat: &cwtypes.MetricStat{
					Metric: &cwtypes.Metric{
						Namespace:  aws.String("AWS/Kafka"),
						MetricName: aws.String("SumOffsetLag"),
						Dimensions: dims,
					},
					Period: aws.Int32(a.Period),
					Stat:   aws.String("Sum"),
				},
				ReturnData: aws.Bool(true),
			},
			{
				Id: aws.String("max_lag"),
				MetricStat: &cwtypes.MetricStat{
					Metric: &cwtypes.Metric{
						Namespace:  aws.String("AWS/Kafka"),
						MetricName: aws.String("MaxOffsetLag"),
						Dimensions: dims,
					},
					Period: aws.Int32(a.Period),
					Stat:   aws.String("Maximum"),
				},
				ReturnData: aws.Bool(true),
			},
			{
				Id: aws.String("time_lag"),
				MetricStat: &cwtypes.MetricStat{
					Metric: &cwtypes.Metric{
						Namespace:  aws.String("AWS/Kafka"),
						MetricName: aws.String("EstimatedMaxTimeLag"),
						Dimensions: dims,
					},
					Period: aws.Int32(a.Period),
					Stat:   aws.String("Maximum"),
				},
				ReturnData: aws.Bool(true),
			},
		},
	}

	res, err := withCloudWatchBreaker(deps, func() (any, error) {
		return cw.GetMetricData(ctx, input)
	})
	if err != nil {
		if guard.IsOpenCircuit(err) {
			return tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}, nil
		}
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error(), Retryable: true}, nil
	}
	out := res.(*cloudwatch.GetMetricDataOutput)

	type metricPoint struct {
		Time  string `json:"time"`
		Value string `json:"value"`
	}
	type metricResult struct {
		ID     string        `json:"id"`
		Points []metricPoint `json:"points"`
	}

	results := make([]metricResult, 0, len(out.MetricDataResults))
	total := 0
	for _, r := range out.MetricDataResults {
		pts := make([]metricPoint, 0, len(r.Timestamps))
		for i := range r.Timestamps {
			if i >= len(r.Values) {
				break
			}
			pts = append(pts, metricPoint{
				Time:  r.Timestamps[i].UTC().Format("2006-01-02T15:04:05Z07:00"),
				Value: strconv.FormatFloat(r.Values[i], 'f', -1, 64),
			})
		}
		total += len(pts)
		results = append(results, metricResult{
			ID:     aws.ToString(r.Id),
			Points: pts,
		})
	}

	data, truncated := tools.TruncateForModel(results, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Cluster %s: consumer group %s lag metrics retrieved (%d datapoints)",
		a.ClusterName, a.ConsumerGroup, total)
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
	}, nil
}
