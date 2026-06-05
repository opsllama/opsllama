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

// Package opensearch implements read-only Amazon OpenSearch Service diagnostic
// tools for the AWS provider: domain status via the typed opensearch SDK,
// cluster health via a SigV4-signed GET to the domain's _cluster/health
// endpoint, and capacity metrics via the shared CloudWatch path.
//
// All tools are read-only and closed-schema. The domain endpoint used for the
// signed HTTP call is always resolved from DescribeDomain, never supplied by the
// model, and signing uses the run's AWS credential chain. The package never
// touches index/document data or any admin endpoint beyond _cluster/health.
package opensearch
