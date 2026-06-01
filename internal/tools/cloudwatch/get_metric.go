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

package cloudwatch

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	// maxDatapoints caps the number of datapoints a single get_metric call may
	// request. The number of datapoints is range/period; the call is rejected
	// when it would exceed this, with a hint to widen period or narrow range.
	maxDatapoints = 1440
	// minPeriod / maxPeriod bound the aggregation period in seconds. Periods
	// must be a multiple of 60 (one minute) within this range.
	minPeriod = 60
	maxPeriod = 86400

	// Bounds enforced in Validate (the runtime does not enforce JSON Schema).
	maxNamespaceLen  = 255
	maxMetricNameLen = 255
	maxDimensions    = 30
	maxDimNameLen    = 255
	maxDimValueLen   = 1024
)

// validStatistics is the set of standard CloudWatch statistics. Extended
// statistics (percentiles such as p99 or p99.9) are matched separately.
var validStatistics = map[string]bool{
	"Average": true, "Sum": true, "Minimum": true, "Maximum": true, "SampleCount": true,
}

var percentileRe = regexp.MustCompile(`^p(\d{1,2}(\.\d{1,2})?|100)$`)

// dimensionArg is a single CloudWatch metric dimension.
type dimensionArg struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// GetMetricArgs holds the arguments for cloudwatch_get_metric.
type GetMetricArgs struct {
	Namespace  string         `json:"namespace"`
	MetricName string         `json:"metric_name"`
	Dimensions []dimensionArg `json:"dimensions"`
	Statistic  string         `json:"statistic"`
	Period     int32          `json:"period"`
	StartTime  string         `json:"start_time,omitempty"`
	EndTime    string         `json:"end_time,omitempty"`
}

// GetMetricTool implements cloudwatch_get_metric.
type GetMetricTool struct{}

// Name returns the tool identifier.
func (GetMetricTool) Name() string { return "cloudwatch_get_metric" }

// Description returns a short summary for the model.
func (GetMetricTool) Description() string {
	return "Read a bounded CloudWatch metric timeseries via GetMetricData. Requires namespace, metric_name, dimensions, statistic, and period (seconds). Time range defaults to the last 1h and is hard-capped at 7d; the number of datapoints (range/period) is capped at 1440. Read-only. Requires --enable-cloudwatch."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetMetricTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","description":"CloudWatch namespace, e.g. 'AWS/RDS'","minLength":1,"maxLength":255},
			"metric_name":{"type":"string","description":"Metric name, e.g. 'CPUUtilization'","minLength":1,"maxLength":255},
			"dimensions":{
				"type":"array",
				"description":"Metric dimensions identifying the resource, e.g. [{\"name\":\"DBInstanceIdentifier\",\"value\":\"prod-db\"}]",
				"minItems":1,
				"maxItems":30,
				"items":{
					"type":"object",
					"additionalProperties":false,
					"properties":{
						"name":{"type":"string","minLength":1,"maxLength":255},
						"value":{"type":"string","minLength":1,"maxLength":1024}
					},
					"required":["name","value"]
				}
			},
			"statistic":{"type":"string","description":"Average, Sum, Minimum, Maximum, SampleCount, or a percentile like p99"},
			"period":{"type":"integer","description":"Aggregation period in seconds; multiple of 60 between 60 and 86400","minimum":60,"maximum":86400},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"}
		},
		"required":["namespace","metric_name","dimensions","statistic","period"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetMetricTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetMetricArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.Namespace = strings.TrimSpace(a.Namespace)
	a.MetricName = strings.TrimSpace(a.MetricName)
	a.Statistic = strings.TrimSpace(a.Statistic)
	if a.Namespace == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace is required"}
	}
	if len(a.Namespace) > maxNamespaceLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("namespace must be ≤%d characters", maxNamespaceLen)}
	}
	if a.MetricName == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "metric_name is required"}
	}
	if len(a.MetricName) > maxMetricNameLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("metric_name must be ≤%d characters", maxMetricNameLen)}
	}
	dims, env := validateDimensions(a.Dimensions)
	if env != nil {
		return nil, env
	}
	a.Dimensions = dims
	if !validStatistics[a.Statistic] && !percentileRe.MatchString(a.Statistic) {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "statistic must be Average, Sum, Minimum, Maximum, SampleCount, or a percentile such as p99"}
	}
	if a.Period < minPeriod || a.Period > maxPeriod || a.Period%60 != 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 between 60 and 86400 seconds"}
	}
	return a, nil
}

func validateDimensions(dims []dimensionArg) ([]dimensionArg, *tools.Envelope) {
	if len(dims) == 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "at least one dimension is required"}
	}
	if len(dims) > maxDimensions {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("at most %d dimensions are allowed", maxDimensions)}
	}
	for i := range dims {
		dims[i].Name = strings.TrimSpace(dims[i].Name)
		dims[i].Value = strings.TrimSpace(dims[i].Value)
		if dims[i].Name == "" || dims[i].Value == "" {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "each dimension requires a non-empty name and value"}
		}
		if len(dims[i].Name) > maxDimNameLen {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("dimension name must be ≤%d characters", maxDimNameLen)}
		}
		if len(dims[i].Value) > maxDimValueLen {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("dimension value must be ≤%d characters", maxDimValueLen)}
		}
	}
	return dims, nil
}

type metricPoint struct {
	Time  string `json:"time"`
	Value string `json:"value"`
}

type metricResult struct {
	ID         string        `json:"id"`
	Label      string        `json:"label,omitempty"`
	StatusCode string        `json:"status_code,omitempty"`
	Points     []metricPoint `json:"points"`
}

// Execute runs the tool and returns an envelope.
func (GetMetricTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	cw, env := requireCloudWatch(deps, "cloudwatch_get_metric")
	if env != nil {
		return *env, nil
	}
	a := args.(GetMetricArgs)

	start, end, wenv := resolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}

	// Reject requests whose datapoint count (range/period) would exceed the cap.
	want := int(math.Ceil(end.Sub(start).Seconds() / float64(a.Period)))
	if want > maxDatapoints {
		return tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: fmt.Sprintf("requested %d datapoints exceeds the cap of %d; widen period or narrow the time range", want, maxDatapoints),
		}, nil
	}

	dims := make([]cwtypes.Dimension, 0, len(a.Dimensions))
	for _, d := range a.Dimensions {
		dims = append(dims, cwtypes.Dimension{Name: aws.String(d.Name), Value: aws.String(d.Value)})
	}

	input := &cloudwatch.GetMetricDataInput{
		StartTime:     aws.Time(start),
		EndTime:       aws.Time(end),
		MaxDatapoints: aws.Int32(maxDatapoints),
		MetricDataQueries: []cwtypes.MetricDataQuery{{
			Id: aws.String("m1"),
			MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{
					Namespace:  aws.String(a.Namespace),
					MetricName: aws.String(a.MetricName),
					Dimensions: dims,
				},
				Period: aws.Int32(a.Period),
				Stat:   aws.String(a.Statistic),
			},
			ReturnData: aws.Bool(true),
		}},
	}

	res, err := withCloudWatchBreaker(deps, func() (any, error) {
		return cw.GetMetricData(ctx, input)
	})
	if err != nil {
		return tools.MapExecutionError(err, "CloudWatch GetMetricData failed")
	}
	out := res.(*cloudwatch.GetMetricDataOutput)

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
			ID:         aws.ToString(r.Id),
			Label:      tools.ScrubRedact(aws.ToString(r.Label)),
			StatusCode: string(r.StatusCode),
			Points:     pts,
		})
	}

	data, truncated := tools.TruncateForModel(results, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("%s/%s %s: %d datapoint(s) over %s",
		a.Namespace, a.MetricName, a.Statistic, total, end.Sub(start).String())
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"cloudwatch_describe_alarms", "cloudwatch_logs_query"},
	}, nil
}
