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

package guard_test

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/guard"
)

func TestBudget_Iterations(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxIterations: 2})
	require.NoError(t, b.CheckIteration())
	require.NoError(t, b.CheckIteration())
	err := b.CheckIteration()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max iterations")
}

func TestBudget_ToolCalls(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxToolCalls: 1})
	require.NoError(t, b.CheckToolCall())
	err := b.CheckToolCall()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max tool calls")
}

func TestBudget_ToolBytes(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 10})
	require.NoError(t, b.AddToolBytes(5))
	err := b.AddToolBytes(6)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max tool output bytes")
}

func TestBudget_WallClock(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxWallClock: 1 * time.Millisecond})
	time.Sleep(5 * time.Millisecond)
	err := b.CheckWallClock()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max wall-clock")
}

func TestBudget_RepeatedKey_Opens(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxRepeatedKey: 2})
	assert.False(t, b.RecordCallKey("key1"))
	assert.False(t, b.RecordCallKey("key1"))
	// 3rd time exceeds the threshold
	assert.True(t, b.RecordCallKey("key1"))
}

func TestBudget_RepeatedKey_DifferentKeys(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxRepeatedKey: 1})
	assert.False(t, b.RecordCallKey("key1"))
	assert.False(t, b.RecordCallKey("key2"))
}

func TestBudget_Tokens(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxContextTokens: 10})
	require.NoError(t, b.AddTokens(5, 4))
	err := b.AddTokens(6, 5)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max context tokens")
}

func TestBudget_AddTokensUnbounded(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxContextTokens: 10})
	require.NoError(t, b.AddTokens(3, 2)) // ContextToks → 5, ActiveContextSize → 5

	// A large unbounded add accumulates cumulative tokens without enforcing the
	// limit or disturbing the active context size.
	b.AddTokensUnbounded(100, 50)
	assert.Equal(t, 155, b.ContextToks)
	assert.Equal(t, 5, b.ActiveContextSize)
}

func TestBudget_IterationsRemaining(t *testing.T) {
	t.Run("counts down as iterations are consumed", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxIterations: 3})
		assert.Equal(t, 3, b.IterationsRemaining())
		require.NoError(t, b.CheckIteration()) // Iterations → 1
		assert.Equal(t, 2, b.IterationsRemaining())
		require.NoError(t, b.CheckIteration()) // Iterations → 2
		assert.Equal(t, 1, b.IterationsRemaining())
		require.NoError(t, b.CheckIteration()) // Iterations → 3
		assert.Equal(t, 0, b.IterationsRemaining())
	})

	t.Run("clamps to zero when at limit", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxIterations: 1})
		require.NoError(t, b.CheckIteration()) // Iterations → 1
		assert.Equal(t, 0, b.IterationsRemaining())
	})

	t.Run("returns large value when limit is unset", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxIterations: 0})
		assert.Greater(t, b.IterationsRemaining(), 1_000_000)
	})
}

func TestBudget_ContextTokensRemaining(t *testing.T) {
	t.Run("counts down as tokens are added", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxContextTokens: 1000})
		assert.Equal(t, 1000, b.ContextTokensRemaining())
		require.NoError(t, b.AddTokens(300, 0))
		assert.Equal(t, 700, b.ContextTokensRemaining())
	})

	t.Run("clamps to zero when limit is exceeded", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxContextTokens: 100})
		// Overshoot the limit (AddTokens returns an error but still records)
		_ = b.AddTokens(200, 0)
		assert.Equal(t, 0, b.ContextTokensRemaining())
	})

	t.Run("returns math.MaxInt when uncapped", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{}) // MaxContextTokens = 0 → no cap
		assert.Equal(t, math.MaxInt, b.ContextTokensRemaining())
	})
}
