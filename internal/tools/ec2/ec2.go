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
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	// namespace is the CloudWatch namespace for EC2 instance metrics.
	namespace = "AWS/EC2"
	// dateFormat is the RFC3339 layout used for all timestamp fields.
	dateFormat = time.RFC3339
	// maxInstanceIDLen bounds the instance identifier argument. EC2 instance IDs
	// are short (e.g. i-0123456789abcdef0), but allow headroom for future formats.
	maxInstanceIDLen = 64
	// defaultMetricPeriod is the aggregation period (seconds) used for metric
	// tools when the caller does not override it. 300s matches EC2's default
	// (basic) monitoring resolution.
	defaultMetricPeriod = 300
	// maxConsoleOutputBytes hard-caps the scrubbed console output returned to the
	// model so a multi-megabyte boot log cannot blow the context budget. The
	// most recent (tail) bytes are kept, since boot failures surface at the end.
	maxConsoleOutputBytes = 16 * 1024
)

// instanceIDPattern matches EC2 instance IDs (i- or the legacy 8-hex form with
// the modern 17-hex form). Validating the shape keeps the schema closed and
// avoids forwarding arbitrary strings to the AWS API.
var instanceIDPattern = regexp.MustCompile(`^i-[0-9a-f]{8}([0-9a-f]{9})?$`)

// validateInstanceID trims, length-checks, and shape-checks an instance ID,
// returning an invalid_args envelope on the first violation.
func validateInstanceID(id string) (string, *tools.Envelope) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "instance_id is required"}
	}
	if len(id) > maxInstanceIDLen {
		return "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("instance_id must be ≤%d characters", maxInstanceIDLen)}
	}
	if !instanceIDPattern.MatchString(id) {
		return "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "instance_id must be an EC2 instance ID, e.g. 'i-0123456789abcdef0'"}
	}
	return id, nil
}

// requireEC2 returns an error envelope when no EC2 client is configured for the
// run, and the client otherwise.
func requireEC2(deps tools.Deps, tool string) (clients.EC2API, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.EC2 == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-ec2 and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.EC2, nil
}

// withEC2Breaker routes fn through the dedicated EC2 circuit breaker when one is
// configured, falling back to a direct call otherwise.
func withEC2Breaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.EC2 != nil {
		return guard.Execute(deps.Breakers.EC2, fn)
	}
	return fn()
}
