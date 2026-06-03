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
	"encoding/json"
	"strings"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// jsonUnmarshal is a package-level variable to allow testing JSON unmarshal failures.
var jsonUnmarshal = json.Unmarshal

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
	if len(loadBalancer) > 255 {
		return "", "", 0, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "load_balancer must be ≤255 characters"}
	}
	if len(targetGroup) > 255 {
		return "", "", 0, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "target_group must be ≤255 characters"}
	}
	if period != 0 && (period < 60 || period > 86400 || period%60 != 0) {
		return "", "", 0, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 between 60 and 86400 seconds"}
	}
	if period == 0 {
		period = 60
	}
	return loadBalancer, targetGroup, period, nil
}
