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
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"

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

	// rdsAWSAccessMsg is the suffix appended to a tool name when the run lacks the
	// AWS client a tool needs. Shared by the require* helpers so the guidance stays
	// identical across RDS, Performance Insights, and CloudWatch Logs.
	rdsAWSAccessMsg = " requires AWS access; start opsllama with --enable-rds and --region (plus AWS credentials)"
)

// validPIPeriods is the set of granularities (seconds) accepted by the
// Performance Insights GetResourceMetrics / DescribeDimensionKeys APIs.
var validPIPeriods = map[int32]bool{1: true, 60: true, 300: true, 3600: true, 86400: true}

// requireRDS returns an error envelope when no RDS client is configured for the
// run, and the client otherwise. Used by the control-plane Describe tools and
// by every tool that resolves a DB instance via resolveDBInstance — including
// the Performance Insights tools and the log-backed rds_query_slow_log /
// rds_enhanced_os_metrics. The control-plane metric tools require CloudWatch
// instead and validate that via FetchMetrics.
func requireRDS(deps tools.Deps, tool string) (clients.RDSAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.RDS == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + rdsAWSAccessMsg,
			Retryable: false,
		}
	}
	return deps.AWS.RDS, nil
}

// requirePI returns an error envelope when no Performance Insights client is
// configured for the run, and the client otherwise.
func requirePI(deps tools.Deps, tool string) (clients.PIAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.PI == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + rdsAWSAccessMsg,
			Retryable: false,
		}
	}
	return deps.AWS.PI, nil
}

// requireCloudWatchLogs returns an error envelope when no CloudWatch Logs client
// is configured for the run, and the client otherwise.
func requireCloudWatchLogs(deps tools.Deps, tool string) (clients.CloudWatchLogsAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.CloudWatchLogs == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + rdsAWSAccessMsg,
			Retryable: false,
		}
	}
	return deps.AWS.CloudWatchLogs, nil
}

// withRDSBreaker routes fn through the shared RDS circuit breaker when one is
// configured, falling back to a direct call otherwise. It is kept separate from
// the PI breaker so a Performance Insights outage cannot short-circuit the
// log-backed tools, which only depend on RDS + CloudWatch Logs.
func withRDSBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.RDS != nil {
		return guard.Execute(deps.Breakers.RDS, fn)
	}
	return fn()
}

// withPIBreaker routes fn through the single shared Performance Insights circuit
// breaker when one is configured, falling back to a direct call otherwise.
func withPIBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.PI != nil {
		return guard.Execute(deps.Breakers.PI, fn)
	}
	return fn()
}

// dbInstance is the resolved view of an RDS DB instance the Performance Insights
// and log-backed tools need: its PI resource ID plus the feature flags that
// determine which signals are available.
type dbInstance struct {
	Identifier                 string
	DBClusterIdentifier        string
	DbiResourceID              string
	Engine                     string
	PerformanceInsightsEnabled bool
	MonitoringInterval         int32
	EnhancedMonitoringARN      string
	EnabledLogExports          []string
}

// isAurora reports whether the instance belongs to an Aurora cluster. Aurora
// publishes its log exports under /aws/rds/cluster/<cluster-id>/<type> rather
// than the instance-scoped path used by non-Aurora engines.
func (d *dbInstance) isAurora() bool {
	return strings.HasPrefix(strings.ToLower(d.Engine), "aurora") || d.DBClusterIdentifier != ""
}

// resolveDBInstance looks up a DB instance by its friendly identifier and
// returns the fields the Performance Insights / log-backed tools need. The
// lookup routes through the RDS control-plane breaker (not PI), so it stays
// available to the log-backed tools even when Performance Insights is tripped.
// On a missing instance it returns a not_found envelope; on any other API
// failure it returns (nil, nil, err) for the caller to map.
func resolveDBInstance(ctx context.Context, deps tools.Deps, rdsAPI clients.RDSAPI, identifier string) (*dbInstance, *tools.Envelope, error) {
	res, err := withRDSBreaker(deps, func() (any, error) {
		return rdsAPI.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{
			DBInstanceIdentifier: aws.String(identifier),
		})
	})
	if err != nil {
		// A not-found instance comes back as a typed error; surface it cleanly
		// rather than as a generic retryable error.
		if isDBInstanceNotFound(err) {
			return nil, &tools.Envelope{
				Outcome: tools.OutcomeNotFound,
				Summary: fmt.Sprintf("DB instance %q not found in this region", tools.ScrubRedact(identifier)),
			}, nil
		}
		return nil, nil, err
	}
	out := res.(*rds.DescribeDBInstancesOutput)
	if len(out.DBInstances) == 0 {
		return nil, &tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: fmt.Sprintf("DB instance %q not found in this region", tools.ScrubRedact(identifier)),
		}, nil
	}
	in := out.DBInstances[0]
	di := &dbInstance{
		Identifier:                 aws.ToString(in.DBInstanceIdentifier),
		DBClusterIdentifier:        aws.ToString(in.DBClusterIdentifier),
		DbiResourceID:              aws.ToString(in.DbiResourceId),
		Engine:                     aws.ToString(in.Engine),
		PerformanceInsightsEnabled: aws.ToBool(in.PerformanceInsightsEnabled),
		EnhancedMonitoringARN:      aws.ToString(in.EnhancedMonitoringResourceArn),
		EnabledLogExports:          in.EnabledCloudwatchLogsExports,
	}
	if in.MonitoringInterval != nil {
		di.MonitoringInterval = *in.MonitoringInterval
	}
	return di, nil, nil
}

// isDBInstanceNotFound reports whether err is the RDS DBInstanceNotFound fault.
func isDBInstanceNotFound(err error) bool {
	var nf *rdstypes.DBInstanceNotFoundFault
	return errors.As(err, &nf)
}

// piDisabledEnvelope returns a clear, non-retryable envelope describing that
// Performance Insights is not enabled on the instance, so the caller stops
// rather than guessing.
func piDisabledEnvelope(di *dbInstance) tools.Envelope {
	return tools.Envelope{
		Outcome:   tools.OutcomeError,
		Summary:   fmt.Sprintf("Performance Insights is not enabled on DB instance %q; enable it on the instance to use rds_pi_* tools", tools.ScrubRedact(di.Identifier)),
		Retryable: false,
	}
}

// requirePIResourceID returns the instance's Performance Insights resource ID,
// or a clear non-retryable envelope when it could not be resolved. PI APIs are
// keyed by DbiResourceId; without it the call would otherwise fail with an
// opaque generic API error.
func requirePIResourceID(di *dbInstance) (string, *tools.Envelope) {
	if di.DbiResourceID == "" {
		return "", &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("could not resolve the Performance Insights resource ID for DB instance %q; Performance Insights APIs are keyed by resource ID", tools.ScrubRedact(di.Identifier)),
			Retryable: false,
		}
	}
	return di.DbiResourceID, nil
}

// hasLogExport reports whether the named log type (e.g. "slowquery", "error")
// is among the instance's enabled CloudWatch Logs exports.
func hasLogExport(di *dbInstance, names ...string) bool {
	for _, exported := range di.EnabledLogExports {
		for _, want := range names {
			if strings.EqualFold(exported, want) {
				return true
			}
		}
	}
	return false
}
