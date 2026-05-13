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

package agent

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTruncateLogBody_ShortContent(t *testing.T) {
	assert.Equal(t, `{"key":"value"}`, truncateLogBody(`{"key":"value"}`))
}

func TestTruncateLogBody_Empty(t *testing.T) {
	assert.Equal(t, "", truncateLogBody(""))
}

func TestTruncateLogBody_AtLimit(t *testing.T) {
	s := strings.Repeat("a", maxLogBodyBytes)
	assert.Equal(t, s, truncateLogBody(s))
}

func TestTruncateLogBody_OverLimit(t *testing.T) {
	const extra = 1000
	s := strings.Repeat("a", maxLogBodyBytes+extra)
	result := truncateLogBody(s)
	assert.Contains(t, result, "bytes truncated")
	assert.Less(t, len(result), len(s))
}

func TestTruncateLogBody_AlwaysTruncates(t *testing.T) {
	s := strings.Repeat("a", maxLogBodyBytes+1)
	result := truncateLogBody(s)
	assert.NotEqual(t, s, result)
	assert.Contains(t, result, "bytes truncated")
}

func TestTruncateLogBody_RuneBoundary(t *testing.T) {
	prefix := strings.Repeat("a", maxLogBodyBytes-1)
	s := prefix + "é" + strings.Repeat("b", 100)
	result := truncateLogBody(s)
	assert.True(t, len(result) <= maxLogBodyBytes+50, "result should be near cap")
	assert.Contains(t, result, "bytes truncated")
}
