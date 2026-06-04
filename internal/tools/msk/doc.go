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

// Package msk provides read-only Amazon MSK (managed Apache Kafka) diagnostics
// tools: cluster topology (broker count and state, Kafka version, instance type,
// storage, enhanced-monitoring level, bootstrap brokers), consumer-group lag
// (SumOffsetLag/MaxOffsetLag/EstimatedMaxTimeLag), and broker-level metrics
// (CpuUser/KafkaDataLogsDiskUsed/UnderReplicatedPartitions/ActiveControllerCount).
// Control-plane calls (DescribeCluster, ListClusters, GetBootstrapBrokers) route
// through a dedicated MSK circuit breaker; metric reads use the shared CloudWatch
// breaker via the cloudwatch package. There is no cluster create/update/delete,
// topic admin, or produce/consume operation: the client interface only exposes
// Describe*/List*/Get* reads. Time ranges are bounded with sane defaults, and
// identifiers and free-form AWS messages pass through the shared scrubber. These
// tools are gated behind --enable-msk.
package msk
