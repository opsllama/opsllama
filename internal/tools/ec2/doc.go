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

// Package ec2 provides read-only AWS EC2 instance diagnostics tools: instance
// state and placement, the three status checks (System, Instance, Attached-EBS)
// plus scheduled maintenance events, bounded last-boot console output, host
// metrics (CPU/network/status-check), and recent spot interruption signals.
// Control-plane calls (DescribeInstances, DescribeInstanceStatus,
// GetConsoleOutput, DescribeSpotInstanceRequests) route through a dedicated EC2
// circuit breaker; metric reads reuse the shared CloudWatch breaker via the
// cloudwatch package. There is no exec, stop/start/reboot/terminate, volume, or
// SSM operation: the client interface only exposes Describe*/Get* reads. Console
// output is scrubbed and hard-capped before return, and identifiers, tags, and
// free-form AWS messages pass through the shared scrubber. These tools are gated
// behind --enable-ec2.
package ec2
