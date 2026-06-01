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
	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// requireELBv2 returns the configured ELBv2 client or an error envelope if not configured.
func requireELBv2(deps tools.Deps, tool string) (clients.ELBv2API, *tools.Envelope) {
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
