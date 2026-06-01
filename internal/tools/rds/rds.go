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
	"time"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	// namespace is the CloudWatch namespace for all RDS metrics.
	namespace = "AWS/RDS"

	// maxIdentifierLen bounds DB instance/cluster identifiers and ARNs accepted
	// by the tools (DB identifiers are ≤63 chars; ARNs are longer, so allow 255).
	maxIdentifierLen = 255

	// dateFormat is the RFC3339 layout used for all timestamp fields.
	dateFormat = time.RFC3339
)

// requireRDS returns an error envelope when no RDS client is configured for the
// run, and the client otherwise. Used by the control-plane Describe tools; the
// metric tools require CloudWatch instead and validate that via FetchMetrics.
func requireRDS(deps tools.Deps, tool string) (clients.RDSAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.RDS == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-rds and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.RDS, nil
}

// withRDSBreaker routes fn through the shared RDS circuit breaker when one is
// configured, falling back to a direct call otherwise.
func withRDSBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.RDS != nil {
		return guard.Execute(deps.Breakers.RDS, fn)
	}
	return fn()
}
