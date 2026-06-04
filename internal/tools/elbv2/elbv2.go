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

// Package elbv2 provides diagnostic tools for ELBv2 load balancers and target groups.
package elbv2

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	cloudwatchtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

// requireELBv2 returns the configured ELBv2 client or an error envelope if not configured.
func requireELBv2(deps tools.Deps, tool string) (clients.ELBv2Describer, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.ELBv2 == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-cloudwatch and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.ELBv2, nil
}

// requireCloudWatch returns the configured CloudWatch client or an error envelope if not configured.
func requireCloudWatch(deps tools.Deps, tool string) (clients.CloudWatchAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.CloudWatch == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-cloudwatch and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.CloudWatch, nil
}

// withELBv2Breaker routes the ELBv2 API calls through the ELBv2 circuit breaker.
func withELBv2Breaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.ELBv2 != nil {
		return guard.Execute(deps.Breakers.ELBv2, fn)
	}
	return fn()
}

// validateMetricParams validates common CloudWatch metric tool parameters.
func validateMetricParams(loadBalancer, targetGroup string, period int32) (string, string, int32, *tools.Envelope) {
	loadBalancer = strings.TrimSpace(loadBalancer)
	targetGroup = strings.TrimSpace(targetGroup)
	if loadBalancer == "" {
		return "", "", 0, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "load_balancer is required"}
	}
	if !strings.HasPrefix(loadBalancer, "app/") && !strings.HasPrefix(loadBalancer, "net/") {
		return "", "", 0, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "load_balancer must be an Application or Network Load Balancer (must start with app/ or net/), but a different format was provided"}
	}
	if len(loadBalancer) > 255 {
		return "", "", 0, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "load_balancer must be ≤255 characters"}
	}
	if len(targetGroup) > 255 {
		return "", "", 0, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "target_group must be ≤255 characters"}
	}
	if targetGroup != "" && !strings.HasPrefix(targetGroup, "targetgroup/") {
		return "", "", 0, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "target_group must start with targetgroup/"}
	}
	if period != 0 && (period < 60 || period > 86400 || period%60 != 0) {
		return "", "", 0, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 between 60 and 86400 seconds"}
	}
	if period == 0 {
		period = 60
	}
	return loadBalancer, targetGroup, period, nil
}

// MetricFetchArgs groups arguments for handleMetricFetch
type MetricFetchArgs struct {
	LBName     string
	ToolName   string
	MetricType string
	CWSpecs    []cloudwatchtools.MetricSpec
	Start      time.Time
	End        time.Time
	NextTools  []string
}

// handleMetricFetch is a helper to fetch ELBv2 metrics from CloudWatch and build a standard result envelope.
func handleMetricFetch(ctx context.Context, deps tools.Deps, args MetricFetchArgs) (tools.Envelope, error) {
	series, total, fenv, err := cloudwatchtools.FetchMetrics(ctx, deps, "AWS/ApplicationELB", args.CWSpecs, args.Start, args.End)
	if fenv != nil {
		return *fenv, nil
	}
	if err != nil {
		return tools.MapExecutionError(err, args.ToolName+" failed")
	}

	data, truncated := tools.TruncateForModel(series, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Retrieved %s metrics for load balancer %s: %d datapoint(s) across %d metric(s)",
		args.MetricType, tools.ScrubRedact(args.LBName), total, len(series))
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: args.NextTools,
	}, nil
}
