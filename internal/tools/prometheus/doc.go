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

// Package prometheus provides read-only tools for querying a Prometheus
// (or compatible) server. All tools are gated behind --enable-prometheus and
// require a configured --prometheus-url. No writes are performed.
//
// Discovery tools (prometheus_list_metrics, prometheus_get_label_names,
// prometheus_get_label_values) let the agent find correct metric names and
// label values before constructing PromQL queries, preventing label-mismatch
// errors at query time.
package prometheus
