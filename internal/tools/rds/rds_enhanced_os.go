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
	// osMetricsLogGroup is the CloudWatch Logs group RDS Enhanced Monitoring
	// publishes per-second OS metrics to. Each instance's data lives in a log
	// stream named after its DbiResourceId.
	osMetricsLogGroup = "RDSOSMetrics"

	defaultOSLimit = int32(5)
	maxOSLimit     = int32(60)
)

// EnhancedOSMetricsArgs holds the arguments for rds_enhanced_os_metrics.
type EnhancedOSMetricsArgs struct {
	DBInstanceIdentifier string `json:"db_instance_identifier"`
	StartTime            string `json:"start_time,omitempty"`
	EndTime              string `json:"end_time,omitempty"`
	Limit                int32  `json:"limit,omitempty"`
}

// EnhancedOSMetricsTool implements rds_enhanced_os_metrics.
type EnhancedOSMetricsTool struct{}

// Name returns the tool identifier.
func (EnhancedOSMetricsTool) Name() string { return "rds_enhanced_os_metrics" }

// Description returns a short summary for the model.
func (EnhancedOSMetricsTool) Description() string {
	return "Read OS-level CPU / memory / swap / per-process metrics for an RDS instance from the Enhanced Monitoring RDSOSMetrics CloudWatch Logs group. Requires Enhanced Monitoring enabled on the instance; degrades clearly when it is off. Returns the most recent samples (default 5, max 60). Time range defaults to the last 1h and is hard-capped at 7d. Read-only. Requires --enable-rds."
}

// Schema returns the JSON Schema for the tool's arguments.
func (EnhancedOSMetricsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"db_instance_identifier":{"type":"string","description":"RDS DB instance identifier, e.g. 'prod-db'","minLength":1,"maxLength":255},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"limit":{"type":"integer","description":"Maximum samples to return, newest first (default 5, max 60)","minimum":1,"maximum":60}
		},
		"required":["db_instance_identifier"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (EnhancedOSMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a EnhancedOSMetricsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.DBInstanceIdentifier = strings.TrimSpace(a.DBInstanceIdentifier)
	if a.DBInstanceIdentifier == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "db_instance_identifier is required"}
	}
	if len(a.DBInstanceIdentifier) > maxIdentifierLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("db_instance_identifier must be ≤%d characters", maxIdentifierLen)}
	}
	if a.Limit < 0 || a.Limit > maxOSLimit {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("limit must be between 1 and %d", maxOSLimit)}
	}
	if a.Limit == 0 {
		a.Limit = defaultOSLimit
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (EnhancedOSMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	const toolName = "rds_enhanced_os_metrics"
	rdsAPI, env := requireRDS(deps, toolName)
	if env != nil {
		return *env, nil
	}
	cwl, env := requireCloudWatchLogs(deps, toolName)
	if env != nil {
		return *env, nil
	}
	a := args.(EnhancedOSMetricsArgs)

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

	if di.MonitoringInterval <= 0 && di.EnhancedMonitoringARN == "" {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("Enhanced Monitoring is not enabled on DB instance %q; enable it to use rds_enhanced_os_metrics", tools.ScrubRedact(di.Identifier)),
			Retryable: false,
		}, nil
	}
	if di.DbiResourceID == "" {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("could not resolve the resource ID for DB instance %q; Enhanced Monitoring metrics are keyed by resource ID", tools.ScrubRedact(di.Identifier)),
			Retryable: false,
		}, nil
	}

	// Enhanced Monitoring publishes one JSON document per sample into a log
	// stream named after the instance's DbiResourceId. Filter to that stream and
	// return the most recent samples newest-first.
	query := fmt.Sprintf("fields @timestamp, @logStream, @message | filter @logStream = %q | sort @timestamp desc", di.DbiResourceID)

	rows, qenv, err := cloudwatch.RunInsightsQuery(ctx, deps, cwl, cloudwatch.InsightsQueryInput{
		QueryString:   query,
		LogGroupNames: []string{osMetricsLogGroup},
		Start:         start,
		End:           end,
		Limit:         a.Limit,
	})
	if err != nil {
		return tools.MapExecutionError(err, "RDS enhanced OS metrics query failed")
	}
	if qenv != nil {
		return *qenv, nil
	}

	data, truncated := tools.TruncateForModel(rows, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Enhanced OS metrics for %s: %d sample(s)", tools.ScrubRedact(di.Identifier), len(rows))
	if len(rows) == 0 {
		summary += " (no samples in the requested window; widen start_time/end_time)"
	}
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"rds_pi_db_load", "rds_query_slow_log", "cloudwatch_get_metric"},
	}, nil
}
