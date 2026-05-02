package guard_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thiago-gonzaga/sre-agent/internal/guard"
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
	err := b.AddTokens(1, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max context tokens")
}
