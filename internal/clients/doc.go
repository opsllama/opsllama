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

// Package clients constructs AWS EKS and Kubernetes API clients. Kubeconfig
// loading enforces safety rules (no arbitrary exec plugins, no auth-provider,
// no proxy-url). Recognised GKE and EKS exec plugin forms are handled
// in-process without running any external binary. EKS authentication uses an
// in-process STS presign token so profile and region are honoured consistently.
package clients
