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

package ec2

import (
	"context"
	"encoding/json"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// --- ec2_get_metrics ------------------------------------------------------

// GetMetricsTool implements ec2_get_metrics.
type GetMetricsTool struct{}

// Name returns the tool identifier.
func (GetMetricsTool) Name() string { return "ec2_get_metrics" }

// Description returns a short summary for the model.
func (GetMetricsTool) Description() string {
	return "Read EC2 host metrics for an instance via CloudWatch: CPUUtilization, NetworkIn, NetworkOut, StatusCheckFailed_System, and StatusCheckFailed_Instance. Time range defaults to the last 1h and is hard-capped at 7d. Read-only. Requires --enable-ec2."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetMetricsTool) Schema() json.RawMessage { return metricSchema() }

// Validate parses and validates raw JSON arguments.
func (GetMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := validateMetricArgs(raw)
	if env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(metricArgs)
	return runMetrics(ctx, deps, "ec2_get_metrics", a,
		[]metricSpec{
			{name: "CPUUtilization", stat: "Average"},
			// NetworkIn/NetworkOut are per-period byte counters, so Sum reflects
			// total bytes over the aggregation period; Average would understate
			// traffic when multiple samples fall in one period.
			{name: "NetworkIn", stat: "Sum"},
			{name: "NetworkOut", stat: "Sum"},
			{name: "StatusCheckFailed_System", stat: "Maximum"},
			{name: "StatusCheckFailed_Instance", stat: "Maximum"},
		},
		[]string{"ec2_get_instance_status", "ec2_get_console_output", "ec2_describe_instance"})
}
