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

package guard

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sony/gobreaker/v2"
)

// Breakers holds dependency-level circuit breakers for each external system.
// Each breaker tracks failures and opens after repeated errors, preventing
// repeated futile calls from consuming the tool budget.
type Breakers struct {
	Ollama     *gobreaker.CircuitBreaker[any]
	Kubernetes *gobreaker.CircuitBreaker[any]
	EKS        *gobreaker.CircuitBreaker[any]
	ECS        *gobreaker.CircuitBreaker[any]
	Metrics    *gobreaker.CircuitBreaker[any]
	Logs       *gobreaker.CircuitBreaker[any]
	Datadog    *gobreaker.CircuitBreaker[any]
	NewRelic   *gobreaker.CircuitBreaker[any]
	// CloudWatch is the single shared circuit breaker for all AWS CloudWatch
	// and CloudWatch Logs calls. Every metric- and log-returning AWS provider
	// tool routes through this breaker so that a CloudWatch outage trips one
	// circuit instead of many.
	CloudWatch *gobreaker.CircuitBreaker[any]
	// DynamoDB is the shared circuit breaker for AWS DynamoDB calls.
	DynamoDB *gobreaker.CircuitBreaker[any]
	// RDS is the shared circuit breaker for AWS RDS control-plane (Describe*)
	// calls, including the DescribeDBInstances lookups the Performance Insights
	// and log-backed tools use to resolve a DB instance. RDS metric tools read
	// through CloudWatch and use that breaker instead; only the typed RDS SDK
	// calls route through this one. It is kept separate from PI so a Performance
	// Insights outage does not short-circuit the log-backed tools
	// (rds_query_slow_log / rds_enhanced_os_metrics), which need only RDS + Logs.
	RDS *gobreaker.CircuitBreaker[any]
	// SQS bounds AWS SQS API usage across SQS queue and message diagnostic tools.
	SQS *gobreaker.CircuitBreaker[any]
	// ElastiCache is the circuit breaker for AWS ElastiCache control-plane calls
	// (DescribeCacheClusters, DescribeEvents). Metric reads route through the
	// shared CloudWatch breaker instead.
	ElastiCache *gobreaker.CircuitBreaker[any]
	// OpenSearch is the circuit breaker for AWS OpenSearch Service calls: the
	// typed DescribeDomain control-plane call and the SigV4-signed
	// _cluster/health GET. Capacity metric reads route through the shared
	// CloudWatch breaker instead.
	OpenSearch *gobreaker.CircuitBreaker[any]
	// PI is the single shared circuit breaker for all RDS Performance Insights
	// calls (GetResourceMetrics, DescribeDimensionKeys, GetDimensionKeyDetails).
	// A PI outage trips one circuit instead of many.
	PI *gobreaker.CircuitBreaker[any]
	// EC2 is the circuit breaker for AWS EC2 control-plane calls
	// (DescribeInstances, DescribeInstanceStatus, GetConsoleOutput,
	// DescribeSpotInstanceRequests). EC2 metric reads route through the shared
	// CloudWatch breaker instead.
	EC2 *gobreaker.CircuitBreaker[any]
	// ELBv2 bounds AWS ELBv2 API usage (e.g., DescribeTargetHealth). ELBv2 metric reads route through the shared CloudWatch breaker instead.
	ELBv2 *gobreaker.CircuitBreaker[any]
	// MSK is the circuit breaker for AWS MSK (kafka) control-plane calls
	// (DescribeCluster, GetBootstrapBrokers). MSK metric reads
	// (consumer lag, broker metrics) route through the shared CloudWatch breaker
	// instead.
	MSK *gobreaker.CircuitBreaker[any]
	// Lambda bounds AWS Lambda API usage (e.g., GetFunction, ListEventSourceMappings). Lambda metric and log queries route through the shared CloudWatch breaker instead.
	Lambda *gobreaker.CircuitBreaker[any]
}

// NewBreakers creates a default set of dependency circuit breakers.
func NewBreakers() *Breakers {
	return &Breakers{
		Ollama:      newBreaker("ollama", 5, 30*time.Second),
		Kubernetes:  newBreaker("kubernetes", 5, 30*time.Second),
		EKS:         newBreaker("eks", 5, 30*time.Second),
		ECS:         newBreaker("ecs", 5, 30*time.Second),
		Metrics:     newBreaker("metrics", 3, 20*time.Second),
		Logs:        newBreaker("logs", 3, 20*time.Second),
		Datadog:     newBreaker("datadog", 3, 20*time.Second),
		NewRelic:    newBreaker("newrelic", 3, 20*time.Second),
		CloudWatch:  newBreaker("cloudwatch", 3, 20*time.Second),
		DynamoDB:    newBreaker("dynamodb", 5, 30*time.Second),
		RDS:         newBreaker("rds", 5, 30*time.Second),
		SQS:         newBreaker("sqs", 3, 20*time.Second),
		ElastiCache: newBreaker("elasticache", 5, 30*time.Second),
		OpenSearch:  newBreaker("opensearch", 5, 30*time.Second),
		PI:          newBreaker("pi", 3, 20*time.Second),
		EC2:         newBreaker("ec2", 5, 30*time.Second),
		ELBv2:       newBreaker("elbv2", 5, 30*time.Second),
		MSK:         newBreaker("msk", 5, 30*time.Second),
		Lambda:      newBreaker("lambda", 5, 30*time.Second),
	}
}

func newBreaker(name string, maxFails uint32, timeout time.Duration) *gobreaker.CircuitBreaker[any] {
	return gobreaker.NewCircuitBreaker[any](gobreaker.Settings{
		Name:        name,
		MaxRequests: 1,
		Interval:    10 * time.Second,
		Timeout:     timeout,
		ReadyToTrip: func(counts gobreaker.Counts) bool {
			return counts.ConsecutiveFailures >= maxFails
		},
		IsSuccessful: func(err error) bool {
			if err == nil {
				return true
			}
			// context errors do not count as dependency failures
			return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
		},
	})
}

// Execute wraps a function in the circuit breaker, translating an open-circuit
// error into a clear message the caller can put into a tool Envelope.
func Execute(cb *gobreaker.CircuitBreaker[any], fn func() (any, error)) (any, error) {
	result, err := cb.Execute(fn)
	if errors.Is(err, gobreaker.ErrOpenState) || errors.Is(err, gobreaker.ErrTooManyRequests) {
		return nil, fmt.Errorf("circuit breaker open for %q: %w", cb.Name(), err)
	}
	return result, err
}

// IsOpenCircuit returns true if the error indicates the circuit breaker is open.
func IsOpenCircuit(err error) bool {
	return errors.Is(err, gobreaker.ErrOpenState) || errors.Is(err, gobreaker.ErrTooManyRequests)
}
