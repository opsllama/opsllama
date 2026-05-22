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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAllConditions_EdgeCases(t *testing.T) {
	// Nil status
	assert.Nil(t, allConditions(nil))

	// Wrong conditions type
	assert.Nil(t, allConditions(map[string]any{"conditions": "not-an-array"}))

	// Wrong element type in array
	status := map[string]any{
		"conditions": []any{
			"string-element-instead-of-map",
			map[string]any{"type": "Ready", "status": "True"},
		},
	}
	conds := allConditions(status)
	require.Len(t, conds, 1)
	assert.Equal(t, "Ready", conds[0].Type)
}
