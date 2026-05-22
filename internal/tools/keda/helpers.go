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

package keda

import (
	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/k8s/crd"
)

// condition is a typed representation of a Kubernetes-style status condition.
type condition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason,omitempty"`
	Message            string `json:"message,omitempty"`
	LastTransitionTime string `json:"last_transition_time,omitempty"`
}

// allConditions extracts all status conditions from a status map.
func allConditions(status map[string]any) []condition {
	if status == nil {
		return nil
	}
	raw, ok := status["conditions"].([]any)
	if !ok {
		return nil
	}
	var result []condition
	for _, c := range raw {
		cond, ok := c.(map[string]any)
		if !ok {
			continue
		}
		result = append(result, condition{
			Type:               crd.StrField(cond, "type"),
			Status:             crd.StrField(cond, "status"),
			Reason:             tools.ScrubRedact(crd.StrField(cond, "reason")),
			Message:            tools.ScrubRedact(crd.StrField(cond, "message")),
			LastTransitionTime: crd.StrField(cond, "lastTransitionTime"),
		})
	}
	return result
}
