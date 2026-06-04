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

package opensearch

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/opensearch"

	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

// GetCapacityMetricsArgs holds the arguments for opensearch_get_capacity_metrics.
type GetCapacityMetricsArgs struct {
	DomainName string `json:"domain_name"`
	StartTime  string `json:"start_time,omitempty"`
	EndTime    string `json:"end_time,omitempty"`
	Period     int32  `json:"period,omitempty"`
}

// GetCapacityMetricsTool implements opensearch_get_capacity_metrics.
type GetCapacityMetricsTool struct{}

// Name returns the tool identifier.
func (GetCapacityMetricsTool) Name() string { return "opensearch_get_capacity_metrics" }

// Description returns a short summary for the model.
func (GetCapacityMetricsTool) Description() string {
	return "Read OpenSearch domain capacity metrics from CloudWatch: ClusterIndexWritesBlocked, FreeStorageSpace, JVMMemoryPressure, and CPUUtilization. Time range defaults to the last 1h and is hard-capped at 7d. Read-only. Requires --enable-opensearch."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetCapacityMetricsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"domain_name":{"type":"string","description":"OpenSearch Service domain name (e.g. 'prod-logs')","minLength":3,"maxLength":28},
			"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
			"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"},
			"period":{"type":"integer","description":"Aggregation period in seconds; a multiple of 60 between 60 and 86400 (0 or omitted uses the default of 60)","minimum":0,"maximum":86400}
		},
		"required":["domain_name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetCapacityMetricsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetCapacityMetricsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	name, env := validateDomainName(a.DomainName)
	if env != nil {
		return nil, env
	}
	a.DomainName = name
	if a.Period != 0 && (a.Period < 60 || a.Period > 86400 || a.Period%60 != 0) {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 between 60 and 86400 seconds (0 uses the default of 60)"}
	}
	if a.Period == 0 {
		a.Period = defaultMetricPeriod
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetCapacityMetricsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	client, env := requireOpenSearch(deps, "opensearch_get_capacity_metrics")
	if env != nil {
		return *env, nil
	}
	// AWS/ES metrics are dimensioned by ClientId (the account id) plus DomainName.
	// Both metric tools share the CloudWatch client, gated behind --enable-opensearch.
	if deps.AWS.CloudWatch == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "opensearch_get_capacity_metrics requires AWS access; start opsllama with --enable-opensearch and --region (plus AWS credentials)",
			Retryable: false,
		}, nil
	}
	a := args.(GetCapacityMetricsArgs)

	// Resolve the account id (ClientId dimension) from the domain ARN rather than
	// accepting it from the model.
	res, err := withOpenSearchBreaker(deps, func() (any, error) {
		return client.DescribeDomain(ctx, &opensearch.DescribeDomainInput{
			DomainName: aws.String(a.DomainName),
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "OpenSearch DescribeDomain failed")
	}
	out := res.(*opensearch.DescribeDomainOutput)
	if out.DomainStatus == nil {
		return tools.Envelope{
			Outcome: tools.OutcomeOK,
			Summary: fmt.Sprintf("No OpenSearch domain found with name %q", tools.ScrubRedact(a.DomainName)),
		}, nil
	}
	clientID := accountIDFromARN(aws.ToString(out.DomainStatus.ARN))
	if clientID == "" {
		return tools.Envelope{
			Outcome: tools.OutcomeError,
			Summary: fmt.Sprintf("could not resolve account id from OpenSearch domain %q ARN", tools.ScrubRedact(a.DomainName)),
		}, nil
	}

	start, end, wenv := cwtools.ResolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return *wenv, nil
	}

	specs := []struct {
		name string
		stat string
	}{
		{"ClusterIndexWritesBlocked", "Maximum"},
		{"FreeStorageSpace", "Minimum"},
		{"JVMMemoryPressure", "Maximum"},
		{"CPUUtilization", "Average"},
	}
	cwSpecs := make([]cwtools.MetricSpec, 0, len(specs))
	for i, s := range specs {
		cwSpecs = append(cwSpecs, cwtools.MetricSpec{
			ID:         fmt.Sprintf("m%d", i),
			MetricName: s.name,
			Dimensions: []cwtools.Dimension{
				{Name: "ClientId", Value: clientID},
				{Name: "DomainName", Value: a.DomainName},
			},
			Stat:   s.stat,
			Period: a.Period,
		})
	}

	series, total, menv, err := cwtools.FetchMetrics(ctx, deps, namespace, cwSpecs, start, end)
	if menv != nil {
		return *menv, nil
	}
	if err != nil {
		return tools.MapExecutionError(err, "opensearch_get_capacity_metrics failed")
	}

	data, truncated := tools.TruncateForModel(series, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("opensearch_get_capacity_metrics: %d datapoint(s) across %d metric(s) over %s for %q",
		total, len(series), end.Sub(start).String(), tools.ScrubRedact(a.DomainName))
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"opensearch_get_cluster_health", "opensearch_describe_domain"},
	}, nil
}
