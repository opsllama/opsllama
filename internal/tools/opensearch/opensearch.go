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
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/opensearch"
	ostypes "github.com/aws/aws-sdk-go-v2/service/opensearch/types"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	// namespace is the CloudWatch namespace for Amazon OpenSearch Service
	// (still "AWS/ES" for both Elasticsearch and OpenSearch engines).
	namespace = "AWS/ES"
	// minDomainNameLen and maxDomainNameLen bound the domain_name argument.
	// OpenSearch Service domain names are 3–28 characters; enforcing the same
	// range in code keeps runtime validation consistent with the tool schemas.
	minDomainNameLen = 3
	maxDomainNameLen = 28
	// defaultMetricPeriod is the aggregation period (seconds) used for the
	// capacity metric tool when the caller does not override it. 60s matches the
	// finest resolution OpenSearch publishes to CloudWatch.
	defaultMetricPeriod = 60
)

// requireOpenSearch returns an error envelope when no OpenSearch client is
// configured for the run, and the client otherwise.
func requireOpenSearch(deps tools.Deps, tool string) (clients.OpenSearchDescriber, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.OpenSearch == nil {
		return nil, &tools.Envelope{
			Summary:   tool + " requires AWS access; start opsllama with --enable-opensearch and --region (plus AWS credentials)",
			Outcome:   tools.OutcomeError,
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
	if len(name) < minDomainNameLen || len(name) > maxDomainNameLen {
		return "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("domain_name must be between %d and %d characters", minDomainNameLen, maxDomainNameLen)}
	}
	return name, nil
}

// domainOnlySchema is the shared JSON Schema for tools whose only argument is a
// domain_name (describe_domain and get_cluster_health). Centralising it avoids
// duplicating the identical schema literal across tools.
func domainOnlySchema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"domain_name":{"type":"string","description":"OpenSearch Service domain name (e.g. 'prod-logs')","minLength":3,"maxLength":28}
		},
		"required":["domain_name"]
	}`)
}

// parseDomainArgs unmarshals raw into dst and validates the domain field that
// domain points at, writing back the trimmed value. It returns an invalid-args
// envelope on bad JSON or an invalid name, nil otherwise. Shared by all three
// tools so the parse+validate boilerplate lives in one place.
func parseDomainArgs(raw json.RawMessage, dst any, domain *string) *tools.Envelope {
	if err := json.Unmarshal(raw, dst); err != nil {
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	name, env := validateDomainName(*domain)
	if env != nil {
		return env
	}
	*domain = name
	return nil
}

// describeDomainStatus resolves a domain's status through the OpenSearch circuit
// breaker. It returns:
//   - (status, nil, nil) on success;
//   - (nil, envelope, nil) for a not-found OK envelope or a mapped execution-error
//     envelope (e.g. breaker open, AccessDenied);
//   - (nil, nil, err) only for context cancellation/deadline, so the agent loop
//     can stop promptly.
//
// All three tools start from a DescribeDomain lookup, so centralising it keeps
// the breaker routing, error mapping, and not-found handling identical.
func describeDomainStatus(ctx context.Context, deps tools.Deps, client clients.OpenSearchDescriber, domainName string) (*ostypes.DomainStatus, *tools.Envelope, error) {
	res, err := withOpenSearchBreaker(deps, func() (any, error) {
		return client.DescribeDomain(ctx, &opensearch.DescribeDomainInput{DomainName: aws.String(domainName)})
	})
	if err != nil {
		// DescribeDomain returns ResourceNotFoundException for a non-existent
		// domain; surface that as a clean OK/not-found envelope rather than a
		// retryable error.
		var notFound *ostypes.ResourceNotFoundException
		if errors.As(err, &notFound) {
			return nil, notFoundEnvelope(domainName), nil
		}
		env, eerr := tools.MapExecutionError(err, "OpenSearch DescribeDomain failed")
		if eerr != nil {
			return nil, nil, eerr
		}
		return nil, &env, nil
	}
	out := res.(*opensearch.DescribeDomainOutput)
	if out.DomainStatus == nil {
		// Defensive: the API normally errors for a missing domain rather than
		// returning a nil status, but handle it the same way.
		return nil, notFoundEnvelope(domainName), nil
	}
	return out.DomainStatus, nil, nil
}

// notFoundEnvelope builds the shared OK/not-found envelope for a missing domain.
func notFoundEnvelope(domainName string) *tools.Envelope {
	return &tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: fmt.Sprintf("No OpenSearch domain found with name %q", tools.ScrubRedact(domainName)),
	}
}

// accountIDFromARN extracts the account-id segment from an AWS ARN of the form
// arn:partition:service:region:account-id:resource. It returns "" when the ARN
// is malformed — including partial ARNs missing the resource component or with
// an empty account-id — so a wrong ClientId dimension is never silently used.
// The account id is the CloudWatch "ClientId" dimension for AWS/ES metrics,
// derived from the domain ARN rather than supplied by the model.
func accountIDFromARN(arn string) string {
	parts := strings.Split(arn, ":")
	// A complete ARN has 6 colon-separated segments; require the account-id
	// (index 4) and a non-empty resource (index 5) to be present.
	if len(parts) < 6 || parts[0] != "arn" || parts[4] == "" || parts[5] == "" {
		return ""
	}
	return parts[4]
}
