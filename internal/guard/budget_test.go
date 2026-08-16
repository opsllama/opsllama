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
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/guard"
)

func TestBudget_Iterations(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxIterations: 2})
	require.NoError(t, b.CheckIteration())
	require.NoError(t, b.CheckIteration())
	err := b.CheckIteration()
	require.Error(t, err)
	require.Contains(t, err.Error(), "max iterations")
}

func TestBudget_ToolCalls(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxToolCalls: 1})
	require.NoError(t, b.CheckToolCall())
	err := b.CheckToolCall()
	require.Error(t, err)
	require.Contains(t, err.Error(), "max tool calls")
}

func TestBudget_ToolBytes(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 10})
	require.NoError(t, b.AddToolBytes(5))
	err := b.AddToolBytes(6)
	require.Error(t, err)
	require.Contains(t, err.Error(), "max tool output bytes")
}

func TestBudget_MaxToolBytesLimit(t *testing.T) {
	t.Run("returns configured limit", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 512 * 1024})
		require.Equal(t, 512*1024, b.MaxToolBytesLimit())
	})

	t.Run("returns math.MaxInt when uncapped", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{})
		require.Equal(t, math.MaxInt, b.MaxToolBytesLimit())
	})
}

func TestBudget_ToolBytesRemaining(t *testing.T) {
	t.Run("counts down as bytes are added", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 100})
		require.Equal(t, 100, b.ToolBytesRemaining())
		require.NoError(t, b.AddToolBytes(30))
		require.Equal(t, 70, b.ToolBytesRemaining())
	})

	t.Run("clamps to zero when exhausted", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 10})
		_ = b.AddToolBytes(12)
		require.Equal(t, 0, b.ToolBytesRemaining())
	})

	t.Run("returns math.MaxInt when uncapped", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{})
		require.Equal(t, math.MaxInt, b.ToolBytesRemaining())
	})
}

func TestBudget_ReserveToolBytes(t *testing.T) {
	t.Run("reservation reduces remaining and is released", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 100})
		require.True(t, b.TryReserveToolBytes(60))
		require.Equal(t, 40, b.ToolBytesRemaining())

		// A second reservation that would exceed the remaining budget fails.
		require.False(t, b.TryReserveToolBytes(60))
		require.Equal(t, 40, b.ToolBytesRemaining())

		b.ReleaseToolBytes(60)
		require.Equal(t, 100, b.ToolBytesRemaining())
	})

	t.Run("release clamps at zero and ignores non-positive", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 100})
		require.True(t, b.TryReserveToolBytes(10))
		b.ReleaseToolBytes(50) // over-release
		b.ReleaseToolBytes(-5) // no-op
		require.Equal(t, 100, b.ToolBytesRemaining())
	})

	t.Run("no-op when uncapped", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{})
		require.True(t, b.TryReserveToolBytes(1<<40))
		require.Equal(t, math.MaxInt, b.ToolBytesRemaining())
		b.ReleaseToolBytes(1 << 40)
		require.Equal(t, math.MaxInt, b.ToolBytesRemaining())
	})

	t.Run("reservation and consumed bytes combine", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 100})
		require.NoError(t, b.AddToolBytes(30))
		require.True(t, b.TryReserveToolBytes(50))
		require.Equal(t, 20, b.ToolBytesRemaining())
	})
}

func TestBudget_WallClock(t *testing.T) {
	// StartTime is injectable, so backdate it rather than sleeping past a 1ms
	// budget: a sleep-based version depends on the scheduler waking the test
	// within a few milliseconds, which is not guaranteed on a loaded runner.
	t.Run("exceeded", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{
			MaxWallClock: time.Minute,
			StartTime:    time.Now().Add(-2 * time.Minute),
		})
		err := b.CheckWallClock()
		require.Error(t, err)
		require.Contains(t, err.Error(), "max wall-clock")
	})

	t.Run("within budget", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{
			MaxWallClock: time.Hour,
			StartTime:    time.Now(),
		})
		require.NoError(t, b.CheckWallClock())
	})
}

func TestBudget_RepeatedKey_Opens(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxRepeatedKey: 2})
	require.False(t, b.RecordCallKey("key1"))
	require.False(t, b.RecordCallKey("key1"))
	// 3rd time exceeds the threshold
	require.True(t, b.RecordCallKey("key1"))
}

func TestBudget_RepeatedKey_DifferentKeys(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxRepeatedKey: 1})
	require.False(t, b.RecordCallKey("key1"))
	require.False(t, b.RecordCallKey("key2"))
}

func TestBudget_Tokens(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxContextTokens: 10})
	require.NoError(t, b.AddTokens(5, 4))
	err := b.AddTokens(6, 5)
	require.Error(t, err)
	require.Contains(t, err.Error(), "max context tokens")
}

func TestBudget_AddTokensUnbounded(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{MaxContextTokens: 10})
	require.NoError(t, b.AddTokens(3, 2)) // ContextToks → 5, ActiveContextSize → 5

	// A large unbounded add accumulates cumulative tokens without enforcing the
	// limit or disturbing the active context size.
	b.AddTokensUnbounded(100, 50)
	require.Equal(t, 155, b.ContextToks)
	require.Equal(t, 5, b.ActiveContextSize)
}

func TestBudget_IterationsRemaining(t *testing.T) {
	t.Run("counts down as iterations are consumed", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxIterations: 3})
		require.Equal(t, 3, b.IterationsRemaining())
		require.NoError(t, b.CheckIteration()) // Iterations → 1
		require.Equal(t, 2, b.IterationsRemaining())
		require.NoError(t, b.CheckIteration()) // Iterations → 2
		require.Equal(t, 1, b.IterationsRemaining())
		require.NoError(t, b.CheckIteration()) // Iterations → 3
		require.Equal(t, 0, b.IterationsRemaining())
	})

	t.Run("clamps to zero when at limit", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxIterations: 1})
		require.NoError(t, b.CheckIteration()) // Iterations → 1
		require.Equal(t, 0, b.IterationsRemaining())
	})

	t.Run("returns large value when limit is unset", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxIterations: 0})
		require.Greater(t, b.IterationsRemaining(), 1_000_000)
	})
}

func TestBudget_ContextTokensRemaining(t *testing.T) {
	t.Run("counts down as tokens are added", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxContextTokens: 1000})
		require.Equal(t, 1000, b.ContextTokensRemaining())
		require.NoError(t, b.AddTokens(300, 0))
		require.Equal(t, 700, b.ContextTokensRemaining())
	})

	t.Run("clamps to zero when limit is exceeded", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{MaxContextTokens: 100})
		// Overshoot the limit (AddTokens returns an error but still records)
		_ = b.AddTokens(200, 0)
		require.Equal(t, 0, b.ContextTokensRemaining())
	})

	t.Run("returns math.MaxInt when uncapped", func(t *testing.T) {
		b := guard.NewBudget(guard.BudgetConfig{}) // MaxContextTokens = 0 → no cap
		require.Equal(t, math.MaxInt, b.ContextTokensRemaining())
	})
}

// TestBudget_ConcurrentAccess hammers every mutable field from many goroutines
// at once. Run under `go test -race` it fails loudly if any budget method drops
// its lock, and the final ToolCalls assertion catches lost updates from a torn
// read-modify-write. This mirrors the concurrent access pattern that parallel
// tool execution (#279) introduces.
func TestBudget_ConcurrentAccess(t *testing.T) {
	b := guard.NewBudget(guard.BudgetConfig{
		MaxIterations:    1_000_000,
		MaxToolCalls:     1_000_000,
		MaxToolBytes:     1 << 30,
		MaxContextTokens: 1 << 30,
		MaxRepeatedKey:   1_000_000,
	})

	const (
		goroutines   = 16
		perGoroutine = 500
	)

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				_ = b.CheckToolCall()
				_ = b.AddToolBytes(8)
				_ = b.CheckIteration()
				_ = b.AddTokens(3, 4)
				b.AddTokensUnbounded(1, 1)
				b.RecordCallKey(fmt.Sprintf("key-%d", g%4))
				_ = b.CheckWallClock()
				_ = b.IncrementIteration()
				_ = b.IterationCount()
				_ = b.ActiveContext()
				_ = b.ToolBytesUsed()
				_ = b.ToolBytesRemaining()
				_ = b.IterationsRemaining()
				_ = b.ContextTokensRemaining()
				b.SetActiveContextSize(i)
			}
		}(g)
	}
	wg.Wait()

	// Every CheckToolCall increment must be reflected — a racy increment would
	// drop some and leave ToolCalls below the expected total.
	require.Equal(t, goroutines*perGoroutine, b.ToolCalls)
}

// BenchmarkBudget_CheckToolCall measures the uncontended cost of a mutating
// budget method. The mutex on the uncontended path should keep this well under
// the 50ns/op overhead budget called out in #294.
func BenchmarkBudget_CheckToolCall(b *testing.B) {
	bud := guard.NewBudget(guard.BudgetConfig{}) // MaxToolCalls = 0 → never errors
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = bud.CheckToolCall()
	}
}
