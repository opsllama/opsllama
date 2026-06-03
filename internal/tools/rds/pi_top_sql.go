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
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/pi"
	pitypes "github.com/aws/aws-sdk-go-v2/service/pi/types"

	"github.com/devops-thiago/opsllama/internal/tools"
	cloudwatch "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

const (
	defaultTopN       = int32(10)
	maxTopN           = int32(25)
	defaultTopSQLPeri = int32(300)
)

// PITopSQLArgs holds the arguments for rds_pi_top_sql.
type PITopSQLArgs struct {
	DBInstanceIdentifier string `json:"db_instance_identifier"`
	GroupBy              string `json:"group_by,omitempty"`
	TopN                 int32  `json:"top_n,omitempty"`
	Period               int32  `json:"period,omitempty"`
	StartTime            string `json:"start_time,omitempty"`
	EndTime              string `json:"end_time,omitempty"`
}

// PITopSQLTool implements rds_pi_top_sql.
type PITopSQLTool struct{}

// Name returns the tool identifier.
func (PITopSQLTool) Name() string { return "rds_pi_top_sql" }

// Description returns a short summary for the model.
func (PITopSQLTool) Description() string {
	return "List the top-N RDS Performance Insights dimension keys by DB load (Average Active Sessions) via DescribeDimensionKeys — tokenized SQL digests by default, or wait_event / user / host. This is the long-running / hot-query signal. Time range defaults to the last 1h and is hard-capped at 7d. Read-only. Requires --enable-rds and Performance Insights enabled on the instance."
}

// Schema returns the JSON Schema for the tool's arguments.
func (PITopSQLTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"db_instance_identifier":{"type":"string","description":"RDS DB instance identifier, e.g. 'prod-db'","minLength":1,"maxLength":255},
			"group_by":{"type":"string","description":"Dimension to rank by (default sql)","enum":["sql","wait_event","user","host"]},
			"top_n":{"type":"integer","description":"Number of top keys to return (default 10, max 25)","minimum":1,"maximum":25},
			"period":{"type":"integer","description":"Granularity in seconds; one of 1, 60, 300, 3600, 86400 (default 300)","enum":[1,60,300,3600,86400]},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"}
		},
		"required":["db_instance_identifier"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (PITopSQLTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a PITopSQLArgs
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
	if a.GroupBy == "" {
		a.GroupBy = "sql"
	} else if _, ok := loadGroupings[a.GroupBy]; !ok {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "group_by must be one of sql, wait_event, user, host"}
	}
	if a.TopN < 0 || a.TopN > maxTopN {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("top_n must be between 1 and %d", maxTopN)}
	}
	if a.TopN == 0 {
		a.TopN = defaultTopN
	}
	if a.Period == 0 {
		a.Period = defaultTopSQLPeri
	} else if !validPIPeriods[a.Period] {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be one of 1, 60, 300, 3600, 86400 seconds"}
	}
	return a, nil
}

type topKey struct {
	Dimensions map[string]string `json:"dimensions"`
	Load       string            `json:"load"`
}

// Execute runs the tool and returns an envelope.
func (PITopSQLTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	const toolName = "rds_pi_top_sql"
	piAPI, env := requirePI(deps, toolName)
	if env != nil {
		return *env, nil
	}
	rdsAPI, env := requireRDS(deps, toolName)
	if env != nil {
		return *env, nil
	}
	a := args.(PITopSQLArgs)

	start, end, wenv := cloudwatch.ResolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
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

	input := &pi.DescribeDimensionKeysInput{
		ServiceType:     pitypes.ServiceTypeRds,
		Identifier:      aws.String(resourceID),
		StartTime:       aws.Time(start),
		EndTime:         aws.Time(end),
		Metric:          aws.String(dbLoadMetric),
		PeriodInSeconds: aws.Int32(a.Period),
		GroupBy: &pitypes.DimensionGroup{
			Group: aws.String(loadGroupings[a.GroupBy]),
			Limit: aws.Int32(a.TopN),
		},
	}

	res, err := withPIBreaker(deps, func() (any, error) {
		return piAPI.DescribeDimensionKeys(ctx, input)
	})
	if err != nil {
		return tools.MapExecutionError(err, "Performance Insights DescribeDimensionKeys failed")
	}
	out := res.(*pi.DescribeDimensionKeysOutput)

	keys := make([]topKey, 0, len(out.Keys))
	for _, k := range out.Keys {
		tk := topKey{Dimensions: scrubStringMap(k.Dimensions)}
		if k.Total != nil {
			tk.Load = strconv.FormatFloat(*k.Total, 'f', -1, 64)
		}
		keys = append(keys, tk)
	}

	data, byteTruncated := tools.TruncateForModel(keys, deps.Limits.MaxToolBytes)
	// PI returns a NextToken when more keys exist beyond the requested top-N
	// page; we intentionally read one bounded page, so surface that as truncation.
	morePages := out.NextToken != nil
	truncated := byteTruncated || morePages

	summary := fmt.Sprintf("Top %d %s by DB load for %s: %d key(s)", a.TopN, a.GroupBy, tools.ScrubRedact(di.Identifier), len(keys))
	if byteTruncated {
		summary += " (output truncated to byte limit)"
	}
	if morePages {
		summary += " (more keys exist beyond the top_n cap)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"rds_pi_sql_text", "rds_pi_db_load", "rds_query_slow_log"},
	}, nil
}
