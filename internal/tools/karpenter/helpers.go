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

package karpenter

import "github.com/devops-thiago/opsllama/internal/tools/k8s/crd"

// conditionFields scans status.conditions for the entry matching condType and
// returns its status and message strings (both "" when absent).
func conditionFields(status map[string]any, condType string) (condStatus, message string) {
	if status == nil {
		return
	}
	conditions, ok := status["conditions"].([]any)
	if !ok {
		return
	}
	for _, c := range conditions {
		cond, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if crd.StrField(cond, "type") == condType {
			return crd.StrField(cond, "status"), crd.StrField(cond, "message")
		}
	}
	return
}
