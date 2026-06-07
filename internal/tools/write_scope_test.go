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

package tools_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestCheckWriteNamespaceScope(t *testing.T) {
	tests := []struct {
		name      string
		allow     []string
		namespace string
		wantNil   bool
		wantSub   string
	}{
		{
			name:      "in scope single namespace",
			allow:     []string{"payments"},
			namespace: "payments",
			wantNil:   true,
		},
		{
			name:      "out of scope single namespace",
			allow:     []string{"payments"},
			namespace: "kube-system",
			wantSub:   `refusing to mutate namespace "kube-system": run is scoped to "payments"`,
		},
		{
			name:      "empty scope fails closed",
			allow:     nil,
			namespace: "default",
			wantSub:   "no write scope configured",
		},
		{
			name:      "allow list match",
			allow:     []string{"payments", "billing"},
			namespace: "billing",
			wantNil:   true,
		},
		{
			name:      "allow list miss",
			allow:     []string{"payments", "billing"},
			namespace: "default",
			wantSub:   `run is scoped to "payments", "billing"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			deps := tools.Deps{
				Target: tools.Target{WriteNamespaces: tc.allow},
			}
			env := tools.CheckWriteNamespaceScope(tc.namespace, deps)
			if tc.wantNil {
				require.Nil(t, env)
				return
			}
			require.NotNil(t, env)
			assert.Equal(t, tools.OutcomeBlocked, env.Outcome)
			assert.Contains(t, env.Summary, tc.wantSub)
		})
	}
}
