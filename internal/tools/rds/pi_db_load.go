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
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/pi"
	pitypes "github.com/aws/aws-sdk-go-v2/service/pi/types"

	"github.com/devops-thiago/opsllama/internal/tools"
	cloudwatch "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

// dbLoadMetric is the only Performance Insights metric this tool reads: DB load
// expressed as Average Active Sessions.
const dbLoadMetric = "db.load.avg"

const (
	defaultPILoadPeriod = int32(300)
	maxPILoadDatapoints = 1440
)

// loadGroupings maps the friendly group_by argument to the Performance Insights
// dimension group name used to decompose DB load.
var loadGroupings = map[string]string{
	"sql":        "db.sql_tokenized",
	"wait_event": "db.wait_event",
	"user":       "db.user",
	"host":       "db.host",
}

// PIDBLoadArgs holds the arguments for rds_pi_db_load.
type PIDBLoadArgs struct {
	DBInstanceIdentifier string `json:"db_instance_identifier"`
	GroupBy              string `json:"group_by,omitempty"`
	Period               int32  `json:"period,omitempty"`
	StartTime            string `json:"start_time,omitempty"`
	EndTime              string `json:"end_time,omitempty"`
}

// PIDBLoadTool implements rds_pi_db_load.
type PIDBLoadTool struct{}

// Name returns the tool identifier.
func (PIDBLoadTool) Name() string { return "rds_pi_db_load" }

// Description returns a short summary for the model.
func (PIDBLoadTool) Description() string {
	return "Read RDS Performance Insights DB load (Average Active Sessions) for a DB instance over a bounded window via GetResourceMetrics, optionally decomposed by sql, wait_event, user, or host. Time range defaults to the last 1h and is hard-capped at 7d (PI retention). Read-only. Requires --enable-rds and Performance Insights enabled on the instance."
}

// Schema returns the JSON Schema for the tool's arguments.
func (PIDBLoadTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"db_instance_identifier":{"type":"string","description":"RDS DB instance identifier, e.g. 'prod-db'","minLength":1,"maxLength":255},
			"group_by":{"type":"string","description":"Optional dimension to decompose DB load by","enum":["sql","wait_event","user","host"]},
			"period":{"type":"integer","description":"Granularity in seconds; one of 1, 60, 300, 3600, 86400 (default 300)","enum":[1,60,300,3600,86400]},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"}
		},
		"required":["db_instance_identifier"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (PIDBLoadTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a PIDBLoadArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.DBInstanceIdentifier = strings.TrimSpace(a.DBInstanceIdentifier)
	a.GroupBy = strings.TrimSpace(a.GroupBy)
	if a.DBInstanceIdentifier == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "db_instance_identifier is required"}
	}
	if len(a.DBInstanceIdentifier) > maxIdentifierLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("db_instance_identifier must be ≤%d characters", maxIdentifierLen)}
	}
	if a.GroupBy != "" {
		if _, ok := loadGroupings[a.GroupBy]; !ok {
			return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "group_by must be one of sql, wait_event, user, host"}
		}
	}
	if a.Period == 0 {
		a.Period = defaultPILoadPeriod
	} else if !validPIPeriods[a.Period] {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be one of 1, 60, 300, 3600, 86400 seconds"}
	}
	return a, nil
}

type loadPoint struct {
	Time  string `json:"time"`
	Value string `json:"value"`
}

type loadSeries struct {
	Dimensions map[string]string `json:"dimensions,omitempty"`
	Points     []loadPoint       `json:"points"`
}

// Execute runs the tool and returns an envelope.
func (PIDBLoadTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	const toolName = "rds_pi_db_load"
	piAPI, env := requirePI(deps, toolName)
	if env != nil {
		return *env, nil
	}
	rdsAPI, env := requireRDS(deps, toolName)
	if env != nil {
		return *env, nil
	}
	a := args.(PIDBLoadArgs)

	start, end, wenv := cloudwatch.ResolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}

	if capEnv := validatePILoadDatapointCap(start, end, a.Period); capEnv != nil {
		return *capEnv, nil
	}

	di, denv, err := resolveDBInstance(ctx, deps, rdsAPI, a.DBInstanceIdentifier)
	if err != nil {
		return tools.MapExecutionError(err, "RDS DescribeDBInstances failed")
	}
	if denv != nil {
		return *denv, nil
	}
	if !di.PerformanceInsightsEnabled {
		return piDisabledEnvelope(di), nil
	}
	resourceID, rerr := requirePIResourceID(di)
	if rerr != nil {
		return *rerr, nil
	}

	query := pitypes.MetricQuery{Metric: aws.String(dbLoadMetric)}
	if a.GroupBy != "" {
		query.GroupBy = &pitypes.DimensionGroup{Group: aws.String(loadGroupings[a.GroupBy])}
	}

	input := &pi.GetResourceMetricsInput{
		ServiceType:     pitypes.ServiceTypeRds,
		Identifier:      aws.String(resourceID),
		StartTime:       aws.Time(start),
		EndTime:         aws.Time(end),
		PeriodInSeconds: aws.Int32(a.Period),
		MetricQueries:   []pitypes.MetricQuery{query},
	}

	res, err := withPIBreaker(deps, func() (any, error) {
		return piAPI.GetResourceMetrics(ctx, input)
	})
	if err != nil {
		return tools.MapExecutionError(err, "Performance Insights GetResourceMetrics failed")
	}
	out := res.(*pi.GetResourceMetricsOutput)

	series, totalPoints := buildLoadSeries(out)

	data, truncated := tools.TruncateForModel(series, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("DB load (AAS) for %s: %d series, %d datapoint(s) over %s",
		tools.ScrubRedact(di.Identifier), len(series), totalPoints, end.Sub(start).String())
	if a.GroupBy != "" {
		summary += " grouped by " + a.GroupBy
	}
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"rds_pi_top_sql", "rds_pi_sql_text", "cloudwatch_get_metric"},
	}, nil
}

// validatePILoadDatapointCap rejects requests whose datapoint count
// (range/period) would exceed the cap. It uses ceil so a sub-period remainder
// (e.g. an end_time defaulted to now with nanoseconds) is counted, keeping this
// safety bound conservative. A nil return means the request is within the cap.
func validatePILoadDatapointCap(start, end time.Time, period int32) *tools.Envelope {
	want := int(math.Ceil(end.Sub(start).Seconds() / float64(period)))
	if want > maxPILoadDatapoints {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: fmt.Sprintf("requested %d datapoints exceeds the cap of %d; widen period or narrow the time range", want, maxPILoadDatapoints),
		}
	}
	return nil
}

// buildLoadSeries converts the PI GetResourceMetrics output into the scrubbed
// loadSeries slice returned to the model, skipping datapoints with no timestamp
// or value. It returns the series and the total number of retained datapoints.
func buildLoadSeries(out *pi.GetResourceMetricsOutput) ([]loadSeries, int) {
	series := make([]loadSeries, 0, len(out.MetricList))
	totalPoints := 0
	for _, mk := range out.MetricList {
		pts := make([]loadPoint, 0, len(mk.DataPoints))
		for _, dp := range mk.DataPoints {
			if dp.Timestamp == nil || dp.Value == nil {
				continue
			}
			pts = append(pts, loadPoint{
				Time:  dp.Timestamp.UTC().Format(dateFormat),
				Value: strconv.FormatFloat(*dp.Value, 'f', -1, 64),
			})
		}
		totalPoints += len(pts)
		s := loadSeries{Points: pts}
		if mk.Key != nil && len(mk.Key.Dimensions) > 0 {
			s.Dimensions = scrubStringMap(mk.Key.Dimensions)
		}
		series = append(series, s)
	}
	return series, totalPoints
}

// scrubStringMap returns a copy of m with both keys and values passed through
// the shared scrubber. PI dimension maps can carry SQL text and user/host
// names that may include secrets.
func scrubStringMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[tools.ScrubRedact(k)] = tools.ScrubRedact(v)
	}
	return out
}
