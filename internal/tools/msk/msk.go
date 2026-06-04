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
	"time"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	defaultWindow = time.Hour
	maxWindow     = 7 * 24 * time.Hour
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

// withMSKBreaker executes fn through the MSK circuit breaker when configured.
func withMSKBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.MSK != nil {
		return guard.Execute(deps.Breakers.MSK, fn)
	}
	return fn()
}

// requireCloudWatch returns the CloudWatchAPI client if configured, otherwise an error envelope.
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

// withCloudWatchBreaker executes fn through the CloudWatch circuit breaker when configured.
func withCloudWatchBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.CloudWatch != nil {
		return guard.Execute(deps.Breakers.CloudWatch, fn)
	}
	return fn()
}

// resolveWindow derives the [start, end] bounds for a tool call.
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

func safeStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
