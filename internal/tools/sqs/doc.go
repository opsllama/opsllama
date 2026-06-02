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

// Package sqs provides read-only AWS SQS diagnostic tools: queue depth
// (GetQueueAttributes), age of the oldest message and throughput rates
// (CloudWatch metrics over the AWS/SQS namespace), and dead-letter queue
// inspection (RedrivePolicy + ListDeadLetterSourceQueues). The tools never
// receive, send, delete, or redrive messages — they read attributes and
// metrics only. SQS control-plane calls route through the shared SQS circuit
// breaker; metric reads route through the shared CloudWatch breaker. All
// returned text passes through the shared scrubber.
package sqs
