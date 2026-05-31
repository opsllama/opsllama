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
	"time"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	// defaultWindow is the look-back applied when the caller does not provide a
	// time range. Kept small so an unscoped call cannot pull a large series.
	defaultWindow = time.Hour
	// maxWindow is the hard cap on the requested time range. Calls exceeding it
	// are rejected with invalid_args.
	maxWindow = 7 * 24 * time.Hour
)

// resolveWindow derives the [start, end] bounds for a tool call. Empty strings
// default to the last defaultWindow ending now. Both bounds, when supplied,
// must be RFC3339, end must be after start, and the span must not exceed
// maxWindow. On any violation it returns a populated *tools.Envelope.
func resolveWindow(deps tools.Deps, startStr, endStr string) (start, end time.Time, env *tools.Envelope) {
	now := time.Now().UTC()
	if deps.Clock != nil {
		now = deps.Clock.Now().UTC()
	}

	if endStr == "" {
		end = now
	} else {
		t, err := time.Parse(time.RFC3339, endStr)
		if err != nil {
			return start, end, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "end_time must be RFC3339 format", Error: err.Error()}
		}
		end = t.UTC()
	}

	if startStr == "" {
		start = end.Add(-defaultWindow)
	} else {
		t, err := time.Parse(time.RFC3339, startStr)
		if err != nil {
			return start, end, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "start_time must be RFC3339 format", Error: err.Error()}
		}
		start = t.UTC()
	}

	if !end.After(start) {
		return start, end, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "end_time must be after start_time"}
	}
	if end.Sub(start) > maxWindow {
		return start, end, &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "time range exceeds the maximum of " + maxWindow.String() + "; narrow start_time/end_time",
		}
	}
	return start, end, nil
}

// withCloudWatchBreaker routes fn through the single shared CloudWatch circuit
// breaker when one is configured, falling back to a direct call otherwise.
func withCloudWatchBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.CloudWatch != nil {
		return guard.Execute(deps.Breakers.CloudWatch, fn)
	}
	return fn()
}

// requireCloudWatch returns an error envelope when no CloudWatch client is
// configured for the run, and the client otherwise.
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

// requireCloudWatchLogs returns an error envelope when no CloudWatch Logs client
// is configured for the run, and the client otherwise.
func requireCloudWatchLogs(deps tools.Deps, tool string) (clients.CloudWatchLogsAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.CloudWatchLogs == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-cloudwatch and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.CloudWatchLogs, nil
}

// breakerEnvelope maps a CloudWatch call error to an envelope, distinguishing an
// open circuit from a retryable transient error.
func breakerEnvelope(err error) tools.Envelope {
	if guard.IsOpenCircuit(err) {
		return tools.Envelope{Outcome: tools.OutcomeBreakerOpen, Summary: err.Error(), Retryable: false}
	}
	scrubbed := tools.ScrubRedact(err.Error())
	return tools.Envelope{Outcome: tools.OutcomeError, Summary: scrubbed, Error: scrubbed, Retryable: true}
}
