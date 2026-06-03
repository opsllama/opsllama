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

package elasticache

import (
	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	// namespace is the CloudWatch namespace for ElastiCache metrics.
	namespace = "AWS/ElastiCache"
	// maxClusterIDLen bounds the cluster identifier argument.
	maxClusterIDLen = 256
	// defaultMetricPeriod is the aggregation period (seconds) used for metric
	// tools when the caller does not override it. 60s matches ElastiCache's
	// finest published resolution.
	defaultMetricPeriod = 60
)

// requireElastiCache returns an error envelope when no ElastiCache client is
// configured for the run, and the client otherwise.
func requireElastiCache(deps tools.Deps, tool string) (clients.ElastiCacheAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.ElastiCache == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-elasticache and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.ElastiCache, nil
}

// withElastiCacheBreaker routes fn through the dedicated ElastiCache circuit
// breaker when one is configured, falling back to a direct call otherwise.
func withElastiCacheBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.ElastiCache != nil {
		return guard.Execute(deps.Breakers.ElastiCache, fn)
	}
	return fn()
}
