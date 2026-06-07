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

package tools

import (
	"fmt"
	"strings"
)

// CheckWriteNamespaceScope verifies that namespace is within the run's resolved
// write allow-list (deps.Target.WriteNamespaces). Returns nil when allowed.
// Fails closed when no write scope is configured.
func CheckWriteNamespaceScope(namespace string, deps Deps) *Envelope {
	allow := deps.Target.WriteNamespaces
	if len(allow) == 0 {
		return &Envelope{
			Outcome:   OutcomeBlocked,
			Summary:   "refusing mutation: no write scope configured; set --namespace or --write-namespaces",
			Retryable: false,
		}
	}
	for _, ns := range allow {
		if ns == namespace {
			return nil
		}
	}
	return &Envelope{
		Outcome:   OutcomeBlocked,
		Summary:   fmt.Sprintf("refusing to mutate namespace %q: run is scoped to %s", namespace, formatWriteScope(allow)),
		Retryable: false,
	}
}

func formatWriteScope(allow []string) string {
	if len(allow) == 1 {
		return fmt.Sprintf("%q", allow[0])
	}
	quoted := make([]string, len(allow))
	for i, ns := range allow {
		quoted[i] = fmt.Sprintf("%q", ns)
	}
	return strings.Join(quoted, ", ")
}
