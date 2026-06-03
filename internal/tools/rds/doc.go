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

// Package rds provides read-only AWS RDS / Aurora diagnostic tools.
//
// Control-plane topology and health: instance and cluster topology
// (DescribeDBInstances/DescribeDBClusters), recent events (DescribeEvents), and
// pending maintenance (DescribePendingMaintenanceActions), plus connection, IO,
// and capacity metric reads. Control-plane Describe calls route through the
// shared RDS circuit breaker; metric reads go through the shared CloudWatch
// breaker via the cloudwatch package's FetchMetrics helper.
//
// Performance Insights root-cause depth: DB load decomposed into Average Active
// Sessions (GetResourceMetrics), top SQL / wait events / users / hosts by load
// (DescribeDimensionKeys), and full SQL statement text (GetDimensionKeyDetails),
// plus two CloudWatch-Logs-backed tools — the exported slow-query / error log
// (Logs Insights) and OS-level Enhanced Monitoring metrics (RDSOSMetrics).
// Performance Insights calls route through the shared PI circuit breaker; the
// log-backed tools route through the shared CloudWatch breaker. These tools
// first resolve the friendly DB instance identifier to its Performance Insights
// resource ID via RDS DescribeDBInstances and degrade gracefully — with a clear,
// non-retryable envelope — when Performance Insights, Enhanced Monitoring, or
// log exports are disabled on the instance.
//
// All returned text passes through the shared scrubber. Every tool is read-only
// with closed argument schemas and bounded output.
package rds
