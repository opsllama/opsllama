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

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

const (
	// namespace is the CloudWatch namespace for all Amazon MSK metrics.
	namespace = "AWS/Kafka"
	// defaultPeriod is the CloudWatch aggregation period (seconds) used when a
	// metric tool call omits one.
	defaultPeriod int32 = 300
	// minPeriod / maxPeriod bound the CloudWatch aggregation period; CloudWatch
	// requires a multiple of 60 between these values.
	minPeriod int32 = 60
	maxPeriod int32 = 86400
)

// requireKafka returns the KafkaAPI client if configured, otherwise an error envelope.
func requireKafka(deps tools.Deps, tool string) (clients.KafkaAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.Kafka == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-msk and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.Kafka, nil
}

// requireCloudWatchForMSK guards the MSK metric tools, which read from
// CloudWatch but are gated behind --enable-msk. It surfaces that flag (not
// --enable-cloudwatch) when the AWS/CloudWatch client is missing.
func requireCloudWatchForMSK(deps tools.Deps, tool string) *tools.Envelope {
	if deps.AWS == nil || deps.AWS.CloudWatch == nil {
		return &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-msk and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return nil
}

// withMSKBreaker executes fn through the MSK circuit breaker when configured.
func withMSKBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.MSK != nil {
		return guard.Execute(deps.Breakers.MSK, fn)
	}
	return fn()
}

// runMSKMetricRead is the shared execution path for the MSK CloudWatch metric
// tools (consumer lag, broker metrics). It guards the CloudWatch client, resolves
// the bounded window, runs the batched GetMetricData read through the shared
// CloudWatch breaker and datapoint cap, and builds the OK envelope. summarize
// receives the total datapoint count and returns the tool-specific summary line.
//
// It returns an error envelope (nil error) for a missing client, window/datapoint
// validation failures, or breaker-open, and a non-nil error only for context
// cancellation/deadline so the agent loop stops promptly.
func runMSKMetricRead(
	ctx context.Context,
	deps tools.Deps,
	tool, startStr, endStr string,
	specs []cwtools.MetricSpec,
	summarize func(total int) string,
) (tools.Envelope, error) {
	if env := requireCloudWatchForMSK(deps, tool); env != nil {
		return *env, nil
	}

	start, end, wenv := cwtools.ResolveWindow(deps, startStr, endStr)
	if wenv != nil {
		return *wenv, nil
	}

	series, total, env, err := cwtools.FetchMetrics(ctx, deps, namespace, specs, start, end)
	if env != nil {
		return *env, nil
	}
	if err != nil {
		// MapExecutionError returns a non-nil error for context
		// cancellation/deadline (stopping the agent loop promptly), maps
		// breaker-open consistently, and scrubs general error messages.
		return tools.MapExecutionError(err, tool+" failed")
	}

	data, truncated := tools.TruncateForModel(series, deps.Limits.MaxToolBytes)
	summary := summarize(total)
	if total == 0 {
		summary += "; no metrics found (verify that the cluster exists, dimensions are correct, and enhanced monitoring is enabled)"
	}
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

// validatePeriod enforces the shared CloudWatch period bounds (a multiple of 60
// between 60 and 86400 seconds) and applies the default when omitted. It returns
// the resolved period and an invalid_args envelope on violation.
func validatePeriod(period int32) (int32, *tools.Envelope) {
	if period != 0 && (period < minPeriod || period > maxPeriod || period%60 != 0) {
		return 0, &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "period must be a multiple of 60 between 60 and 86400 seconds (0 uses the default of 300)",
		}
	}
	if period == 0 {
		period = defaultPeriod
	}
	return period, nil
}

func safeStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
