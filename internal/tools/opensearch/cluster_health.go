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
	"fmt"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/opensearch"
	ostypes "github.com/aws/aws-sdk-go-v2/service/opensearch/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	// clusterHealthPath is the only OpenSearch HTTP endpoint these tools touch.
	clusterHealthPath = "/_cluster/health"
	// signingService is the SigV4 service name for OpenSearch Service ("es").
	signingService = "es"
	// emptyPayloadHash is the SHA-256 of an empty body, required by SigV4 for a
	// GET with no request body.
	emptyPayloadHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	// healthTimeout bounds the signed HTTP call to the domain.
	healthTimeout = 15 * time.Second
)

// clusterHealthFetcher performs a SigV4-signed GET to the domain's
// _cluster/health endpoint and returns the raw body and HTTP status. It is a
// package var so tests can substitute recorded fixtures without a network call.
var clusterHealthFetcher = signedClusterHealthGet

// GetClusterHealthArgs holds the arguments for opensearch_get_cluster_health.
type GetClusterHealthArgs struct {
	DomainName string `json:"domain_name"`
}

// GetClusterHealthTool implements opensearch_get_cluster_health.
type GetClusterHealthTool struct{}

// Name returns the tool identifier.
func (GetClusterHealthTool) Name() string { return "opensearch_get_cluster_health" }

// Description returns a short summary for the model.
func (GetClusterHealthTool) Description() string {
	return "Read an OpenSearch domain's cluster health (green/yellow/red, node count, active/relocating/initializing/unassigned shards, pending tasks) via a SigV4-signed GET to the domain's _cluster/health endpoint. The endpoint is resolved from the domain, never supplied directly. Read-only. Requires --enable-opensearch."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetClusterHealthTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"domain_name":{"type":"string","description":"OpenSearch Service domain name (e.g. 'prod-logs')","minLength":3,"maxLength":28}
		},
		"required":["domain_name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetClusterHealthTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetClusterHealthArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	name, env := validateDomainName(a.DomainName)
	if env != nil {
		return nil, env
	}
	a.DomainName = name
	return a, nil
}

type clusterHealth struct {
	ClusterName                 string  `json:"cluster_name"`
	Status                      string  `json:"status"`
	TimedOut                    bool    `json:"timed_out"`
	NumberOfNodes               int     `json:"number_of_nodes"`
	NumberOfDataNodes           int     `json:"number_of_data_nodes"`
	ActivePrimaryShards         int     `json:"active_primary_shards"`
	ActiveShards                int     `json:"active_shards"`
	RelocatingShards            int     `json:"relocating_shards"`
	InitializingShards          int     `json:"initializing_shards"`
	UnassignedShards            int     `json:"unassigned_shards"`
	DelayedUnassignedShards     int     `json:"delayed_unassigned_shards"`
	NumberOfPendingTasks        int     `json:"number_of_pending_tasks"`
	NumberOfInFlightFetch       int     `json:"number_of_in_flight_fetch"`
	TaskMaxWaitingInQueueMillis int     `json:"task_max_waiting_in_queue_millis"`
	ActiveShardsPercent         float64 `json:"active_shards_percent_as_number"`
}

// Execute runs the tool and returns an envelope.
func (GetClusterHealthTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	client, env := requireOpenSearch(deps, "opensearch_get_cluster_health")
	if env != nil {
		return *env, nil
	}
	a := args.(GetClusterHealthArgs)

	// Resolve the domain endpoint from the control plane. The endpoint is never
	// model-supplied, so the signed HTTP call can only target a real domain in
	// the run's account/region.
	res, err := withOpenSearchBreaker(deps, func() (any, error) {
		return client.DescribeDomain(ctx, &opensearch.DescribeDomainInput{
			DomainName: aws.String(a.DomainName),
		})
	})
	if err != nil {
		return tools.MapExecutionError(err, "OpenSearch DescribeDomain failed")
	}
	out := res.(*opensearch.DescribeDomainOutput)
	if out.DomainStatus == nil {
		return tools.Envelope{
			Outcome: tools.OutcomeOK,
			Summary: fmt.Sprintf("No OpenSearch domain found with name %q", tools.ScrubRedact(a.DomainName)),
		}, nil
	}

	endpoint := resolveEndpoint(out.DomainStatus)
	if endpoint == "" {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("OpenSearch domain %q has no reachable endpoint yet (still provisioning or VPC-only)", tools.ScrubRedact(a.DomainName)),
			Retryable: true,
		}, nil
	}

	body, status, err := withHealthBreaker(deps, func() ([]byte, int, error) {
		return clusterHealthFetcher(ctx, deps.AWS.Config, endpoint, deps.Limits.MaxToolBytes)
	})
	if err != nil {
		return tools.MapExecutionError(err, "OpenSearch _cluster/health request failed")
	}
	if status < 200 || status >= 300 {
		return tools.MapAPIResponseError("OpenSearch", status, body)
	}

	var health clusterHealth
	if err := json.Unmarshal(body, &health); err != nil {
		return tools.Envelope{
			Outcome: tools.OutcomeError,
			Summary: "OpenSearch _cluster/health returned a response that could not be parsed",
			Error:   tools.ScrubRedact(err.Error()),
		}, nil
	}

	data, truncated := tools.TruncateForModel(health, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Domain %q health=%s nodes=%d active_shards=%d unassigned=%d pending_tasks=%d",
		tools.ScrubRedact(a.DomainName), health.Status, health.NumberOfNodes,
		health.ActiveShards, health.UnassignedShards, health.NumberOfPendingTasks)
	if truncated {
		summary += " (output truncated to byte limit)"
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"opensearch_get_capacity_metrics", "opensearch_describe_domain"},
	}, nil
}

// withHealthBreaker routes the signed health GET through the OpenSearch breaker,
// adapting its ([]byte, int, error) result through the breaker's any payload.
func withHealthBreaker(deps tools.Deps, fn func() ([]byte, int, error)) ([]byte, int, error) {
	type result struct {
		body   []byte
		status int
	}
	res, err := withOpenSearchBreaker(deps, func() (any, error) {
		body, status, err := fn()
		return result{body: body, status: status}, err
	})
	if err != nil {
		return nil, 0, err
	}
	r := res.(result)
	return r.body, r.status, nil
}

// resolveEndpoint picks the domain HTTP endpoint, preferring the public/standard
// endpoint and falling back to any VPC endpoint published in the Endpoints map.
func resolveEndpoint(s *ostypes.DomainStatus) string {
	if ep := aws.ToString(s.Endpoint); ep != "" {
		return ep
	}
	for _, ep := range s.Endpoints {
		if ep != "" {
			return ep
		}
	}
	return ""
}

// signedClusterHealthGet builds, SigV4-signs, and performs the GET to the
// domain's _cluster/health endpoint using the run's AWS credential chain.
func signedClusterHealthGet(ctx context.Context, cfg aws.Config, endpoint string, maxToolBytes int) ([]byte, int, error) {
	req, err := buildSignedHealthRequest(ctx, cfg, endpoint)
	if err != nil {
		return nil, 0, err
	}
	return tools.DoHTTPWithLimit(req, maxToolBytes, healthTimeout)
}

// buildSignedHealthRequest constructs the GET request to the domain's
// _cluster/health endpoint and signs it with SigV4 (service "es") using the
// run's credentials. The endpoint is the bare host resolved from DescribeDomain;
// it is never model-supplied, so the request can only target a real domain.
func buildSignedHealthRequest(ctx context.Context, cfg aws.Config, endpoint string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+endpoint+clusterHealthPath, nil)
	if err != nil {
		return nil, err
	}
	creds, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return nil, fmt.Errorf("retrieve aws credentials: %w", err)
	}
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, emptyPayloadHash, signingService, cfg.Region, time.Now()); err != nil {
		return nil, fmt.Errorf("sign request: %w", err)
	}
	return req, nil
}
