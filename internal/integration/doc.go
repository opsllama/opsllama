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

// Package integration contains end-to-end tests that exercise the opsllama
// tool set against a real Kubernetes API server via client-go.
//
// The suite is skipped by default. Enable it with:
//
//	INTEGRATION=1 go test ./internal/integration/...
//
// When enabled it requires `kind` and `kubectl` on PATH (and a working Docker
// daemon) unless an existing, reachable cluster is provided via KUBECONFIG.
// See internal/integration/harness_test.go for the cluster lifecycle.
package integration
