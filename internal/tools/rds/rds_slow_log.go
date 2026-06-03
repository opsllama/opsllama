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

	"github.com/devops-thiago/opsllama/internal/tools"
	cloudwatch "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

const (
	defaultSlowLogLimit = int32(100)
	maxSlowLogLimit     = int32(1000)
	maxSlowLogQueryLen  = 4096

	// slowLogTypeMySQL / slowLogTypePostgres are the RDS log-export type names
	// that contain slow / error query data, keyed by engine family.
	slowLogTypeMySQL    = "slowquery"
	slowLogTypePostgres = "postgresql"
	slowLogTypeError    = "error"
)

// defaultSlowLogQuery is the Logs Insights query used when the caller does not
// supply one: the most recent slow-query log lines, newest-first.
const defaultSlowLogQuery = "fields @timestamp, @message | sort @timestamp desc"

// SlowLogArgs holds the arguments for rds_query_slow_log.
type SlowLogArgs struct {
	DBInstanceIdentifier string `json:"db_instance_identifier"`
	QueryString          string `json:"query_string,omitempty"`
	StartTime            string `json:"start_time,omitempty"`
	EndTime              string `json:"end_time,omitempty"`
	Limit                int32  `json:"limit,omitempty"`
}

// SlowLogTool implements rds_query_slow_log.
type SlowLogTool struct{}

// Name returns the tool identifier.
func (SlowLogTool) Name() string { return "rds_query_slow_log" }

// Description returns a short summary for the model.
func (SlowLogTool) Description() string {
	return "Run a bounded CloudWatch Logs Insights query over an RDS instance's exported slow-query / error log and return scrubbed results. Requires the instance to export those logs to CloudWatch Logs; degrades clearly when log exports are disabled. Time range defaults to the last 1h and is hard-capped at 7d; results capped (default 100, max 1000). Read-only. Requires --enable-rds."
}

// Schema returns the JSON Schema for the tool's arguments.
func (SlowLogTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"db_instance_identifier":{"type":"string","description":"RDS DB instance identifier, e.g. 'prod-db'","minLength":1,"maxLength":255},
			"query_string":{"type":"string","description":"Optional Logs Insights query; defaults to the most recent log lines newest-first","maxLength":4096},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"limit":{"type":"integer","description":"Maximum rows to return (default 100, max 1000)","minimum":1,"maximum":1000}
		},
		"required":["db_instance_identifier"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (SlowLogTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a SlowLogArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.DBInstanceIdentifier = strings.TrimSpace(a.DBInstanceIdentifier)
	a.QueryString = strings.TrimSpace(a.QueryString)
	if a.DBInstanceIdentifier == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "db_instance_identifier is required"}
	}
	if len(a.DBInstanceIdentifier) > maxIdentifierLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("db_instance_identifier must be ≤%d characters", maxIdentifierLen)}
	}
	if len(a.QueryString) > maxSlowLogQueryLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("query_string exceeds the maximum length of %d characters", maxSlowLogQueryLen)}
	}
	if a.QueryString == "" {
		a.QueryString = defaultSlowLogQuery
	}
	if a.Limit < 0 || a.Limit > maxSlowLogLimit {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("limit must be between 1 and %d", maxSlowLogLimit)}
	}
	if a.Limit == 0 {
		a.Limit = defaultSlowLogLimit
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (SlowLogTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	const toolName = "rds_query_slow_log"
	rdsAPI, env := requireRDS(deps, toolName)
	if env != nil {
		return *env, nil
	}
	cwl, env := requireCloudWatchLogs(deps, toolName)
	if env != nil {
		return *env, nil
	}
	a := args.(SlowLogArgs)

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

	groups := slowLogGroups(di)
	if len(groups) == 0 {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("DB instance %q does not export a slow-query or error log to CloudWatch Logs; enable log exports to use rds_query_slow_log", tools.ScrubRedact(di.Identifier)),
			Retryable: false,
		}, nil
	}

	rows, qenv, err := cloudwatch.RunInsightsQuery(ctx, deps, cwl, cloudwatch.InsightsQueryInput{
		QueryString:   a.QueryString,
		LogGroupNames: groups,
		Start:         start,
		End:           end,
		Limit:         a.Limit,
	})
	if err != nil {
		return tools.MapExecutionError(err, "RDS slow-log query failed")
	}
	if qenv != nil {
		return *qenv, nil
	}

	data, truncated := tools.TruncateForModel(rows, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Slow-log query for %s returned %d row(s) from %d log group(s)", tools.ScrubRedact(di.Identifier), len(rows), len(groups))
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"rds_pi_top_sql", "rds_pi_sql_text", "rds_enhanced_os_metrics"},
	}, nil
}

// slowLogGroups returns the CloudWatch Logs group names for an instance's
// exported slow-query / error logs, derived from its enabled log exports.
// Non-Aurora RDS publishes these under /aws/rds/instance/<id>/<logtype>, while
// Aurora publishes cluster-level logs under /aws/rds/cluster/<cluster-id>/<type>.
func slowLogGroups(di *dbInstance) []string {
	prefix := fmt.Sprintf("/aws/rds/instance/%s", di.Identifier)
	if di.isAurora() && di.DBClusterIdentifier != "" {
		prefix = fmt.Sprintf("/aws/rds/cluster/%s", di.DBClusterIdentifier)
	}
	var groups []string
	candidates := []string{slowLogTypeMySQL, slowLogTypePostgres, slowLogTypeError}
	for _, lt := range candidates {
		if hasLogExport(di, lt) {
			groups = append(groups, fmt.Sprintf("%s/%s", prefix, lt))
		}
	}
	return groups
}
