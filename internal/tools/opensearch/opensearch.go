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
	"fmt"
	"strings"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	// namespace is the CloudWatch namespace for Amazon OpenSearch Service
	// (still "AWS/ES" for both Elasticsearch and OpenSearch engines).
	namespace = "AWS/ES"
	// maxDomainNameLen bounds the domain_name argument. OpenSearch domain names
	// are 3–28 characters; the bound is deliberately loose to give a clear
	// validation error rather than rejecting near-limit names.
	maxDomainNameLen = 28
	// defaultMetricPeriod is the aggregation period (seconds) used for the
	// capacity metric tool when the caller does not override it. 60s matches the
	// finest resolution OpenSearch publishes to CloudWatch.
	defaultMetricPeriod = 60
)

// requireOpenSearch returns an error envelope when no OpenSearch client is
// configured for the run, and the client otherwise.
func requireOpenSearch(deps tools.Deps, tool string) (clients.OpenSearchAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.OpenSearch == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-opensearch and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.OpenSearch, nil
}

// withOpenSearchBreaker routes fn through the dedicated OpenSearch circuit
// breaker when one is configured, falling back to a direct call otherwise. Both
// the typed DescribeDomain control-plane call and the SigV4-signed
// _cluster/health GET route through this one breaker, so an OpenSearch outage
// trips a single circuit.
func withOpenSearchBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.OpenSearch != nil {
		return guard.Execute(deps.Breakers.OpenSearch, fn)
	}
	return fn()
}

// validateDomainName trims and bounds a domain_name argument, returning the
// cleaned value or an invalid-args envelope.
func validateDomainName(name string) (string, *tools.Envelope) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "domain_name is required"}
	}
	if len(name) > maxDomainNameLen {
		return "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("domain_name must be ≤%d characters", maxDomainNameLen)}
	}
	return name, nil
}

// accountIDFromARN extracts the account-id segment from an AWS ARN of the form
// arn:partition:service:region:account-id:resource. It returns "" when the ARN
// is malformed. The account id is the CloudWatch "ClientId" dimension for
// AWS/ES metrics, derived from the domain ARN rather than supplied by the model.
func accountIDFromARN(arn string) string {
	parts := strings.Split(arn, ":")
	if len(parts) < 5 {
		return ""
	}
	return parts[4]
}
