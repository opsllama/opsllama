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

package guard

import (
	"fmt"
	"math"
	"sync"
	"time"
)

// BudgetConfig holds all hard limits for a single agent run.
type BudgetConfig struct {
	MaxIterations    int
	MaxToolCalls     int
	MaxRepeatedKey   int // max same equivalent call key before breaker opens
	MaxWallClock     time.Duration
	MaxToolBytes     int // cumulative raw bytes across all tool results
	MaxContextTokens int // estimated context tokens before summarisation

	// StartTime overrides the run start time used for wall-clock checks.
	// Zero means time.Now() at the moment NewBudget is called.
	// Set a past time in tests to pre-expire the wall-clock budget deterministically.
	StartTime time.Time
}

// DefaultBudget returns safe defaults for an interactive run.
func DefaultBudget() BudgetConfig {
	return BudgetConfig{
		MaxIterations:    30,
		MaxToolCalls:     60,
		MaxRepeatedKey:   3,
		MaxWallClock:     15 * time.Minute,
		MaxToolBytes:     512 * 1024, // 512 KB
		MaxContextTokens: 180_000,    // conservative for 256K context models
	}
}

// Budget tracks consumption against limits for one agent run.
//
// A Budget is shared between the agent's orchestration goroutine and, once
// parallel tool execution lands (#279), the concurrent tool goroutines. Every
// access to the mutable counters below must hold mu; cfg and startTime are
// write-once in NewBudget and so need no locking. Callers that need to read or
// mutate a counter outside a Budget method must use the accessor methods
// (IterationCount, ActiveContext, ToolBytesUsed, IncrementIteration,
// SetActiveContextSize) rather than touching the fields directly. The exported
// fields remain for read-only inspection in single-threaded tests.
type Budget struct {
	cfg       BudgetConfig
	startTime time.Time

	mu                sync.Mutex
	Iterations        int
	ToolCalls         int
	ToolBytes         int
	reservedToolBytes int // bytes reserved for in-flight hinted tools, not yet finalized
	ContextToks       int // cumulative context tokens tracked (Prompt + Eval across all LLM turns)
	ActiveContextSize int // active context size of the latest turn (Prompt + Eval of the latest LLM turn)

	// keyCounts tracks how many times each equivalent call key has been seen.
	keyCounts map[string]int
}

// NewBudget creates a fresh budget for a run.
func NewBudget(cfg BudgetConfig) *Budget {
	start := cfg.StartTime
	if start.IsZero() {
		start = time.Now()
	}
	return &Budget{cfg: cfg, startTime: start, keyCounts: make(map[string]int)}
}

// BudgetError describes which budget was exceeded.
type BudgetError struct{ Reason string }

func (e *BudgetError) Error() string { return "budget: " + e.Reason }

// CheckIteration returns an error if incrementing would exceed the limit.
func (b *Budget) CheckIteration() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cfg.MaxIterations > 0 && b.Iterations >= b.cfg.MaxIterations {
		return &BudgetError{Reason: fmt.Sprintf("max iterations (%d) reached", b.cfg.MaxIterations)}
	}
	b.Iterations++
	return nil
}

// IncrementIteration advances the iteration counter and returns the new count.
// Unlike CheckIteration it does not enforce MaxIterations; it is used by the
// orchestration loop, which checks the limit separately before recording the
// iteration.
func (b *Budget) IncrementIteration() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Iterations++
	return b.Iterations
}

// IterationCount returns the number of iterations consumed so far.
func (b *Budget) IterationCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Iterations
}

// CheckToolCall returns an error if the tool-call count would be exceeded.
func (b *Budget) CheckToolCall() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cfg.MaxToolCalls > 0 && b.ToolCalls >= b.cfg.MaxToolCalls {
		return &BudgetError{Reason: fmt.Sprintf("max tool calls (%d) reached", b.cfg.MaxToolCalls)}
	}
	b.ToolCalls++
	return nil
}

// AddToolBytes accumulates output size and returns an error if capped.
func (b *Budget) AddToolBytes(n int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ToolBytes += n
	if b.cfg.MaxToolBytes > 0 && b.ToolBytes > b.cfg.MaxToolBytes {
		return &BudgetError{Reason: fmt.Sprintf("max tool output bytes (%d) exceeded", b.cfg.MaxToolBytes)}
	}
	return nil
}

// ToolBytesUsed returns the cumulative tool-output bytes accumulated so far.
func (b *Budget) ToolBytesUsed() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ToolBytes
}

// MaxToolBytesLimit returns the configured cumulative tool-output byte cap.
// Returns math.MaxInt when no limit is configured.
func (b *Budget) MaxToolBytesLimit() int {
	if b.cfg.MaxToolBytes <= 0 {
		return math.MaxInt
	}
	return b.cfg.MaxToolBytes
}

// ToolBytesRemaining returns bytes left before MaxToolBytes is exceeded, after
// subtracting bytes reserved for in-flight hinted tools. Returns math.MaxInt when
// no limit is configured.
func (b *Budget) ToolBytesRemaining() int {
	if b.cfg.MaxToolBytes <= 0 {
		return math.MaxInt
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.cfg.MaxToolBytes - b.ToolBytes - b.reservedToolBytes
	if remaining < 0 {
		return 0
	}
	return remaining
}

// TryReserveToolBytes atomically reserves n bytes against the remaining tool-byte
// budget for an in-flight tool whose actual output size is not yet known. It
// returns true and records the reservation when the budget (already accounting
// for prior reservations and consumed bytes) can accommodate n, or false
// otherwise. Reservations must be released via ReleaseToolBytes once the actual
// output is accounted via AddToolBytes. When no MaxToolBytes limit is configured
// it is a no-op that always returns true.
func (b *Budget) TryReserveToolBytes(n int) bool {
	if b.cfg.MaxToolBytes <= 0 {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cfg.MaxToolBytes-b.ToolBytes-b.reservedToolBytes < n {
		return false
	}
	b.reservedToolBytes += n
	return true
}

// ReleaseToolBytes releases a reservation previously made by TryReserveToolBytes.
// It is a no-op when no MaxToolBytes limit is configured or n <= 0. The counter is
// clamped at zero to stay safe against accidental double releases.
func (b *Budget) ReleaseToolBytes(n int) {
	if b.cfg.MaxToolBytes <= 0 || n <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reservedToolBytes -= n
	if b.reservedToolBytes < 0 {
		b.reservedToolBytes = 0
	}
}

// AddTokens accumulates context token estimates.
func (b *Budget) AddTokens(prompt, eval int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ContextToks += prompt + eval
	b.ActiveContextSize = prompt + eval
	if b.cfg.MaxContextTokens > 0 && b.ActiveContextSize > b.cfg.MaxContextTokens {
		return &BudgetError{Reason: fmt.Sprintf("max context tokens (%d) exceeded", b.cfg.MaxContextTokens)}
	}
	return nil
}

// AddTokensUnbounded accumulates context token estimates for cumulative
// tracking without enforcing the MaxContextTokens limit. It is intended for
// the history-summarisation LLM call, whose purpose is to reduce future
// context usage; counting it against the same limit it relieves would
// otherwise cause the summarisation to abort itself. ActiveContextSize is
// left untouched because the caller recomputes it from the compressed
// history after summarisation completes.
func (b *Budget) AddTokensUnbounded(prompt, eval int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ContextToks += prompt + eval
}

// ActiveContext returns the estimated active context size of the latest turn.
func (b *Budget) ActiveContext() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ActiveContextSize
}

// SetActiveContextSize overrides the active context size. The orchestration
// loop uses it to record estimates computed outside any budget method: the
// incremental estimate for newly appended tool output and the post-summary
// estimate of the compressed history.
func (b *Budget) SetActiveContextSize(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ActiveContextSize = n
}

// CheckWallClock returns an error if the run has exceeded the wall-clock limit.
// It reads only cfg and startTime, both write-once in NewBudget, so it needs no
// lock.
func (b *Budget) CheckWallClock() error {
	if b.cfg.MaxWallClock > 0 && time.Since(b.startTime) > b.cfg.MaxWallClock {
		return &BudgetError{Reason: fmt.Sprintf("max wall-clock duration (%s) exceeded", b.cfg.MaxWallClock)}
	}
	return nil
}

// IterationsRemaining returns MaxIterations minus the number of iterations
// already consumed, i.e. the count advanced by CheckIteration and
// IncrementIteration. A return value of 0 means all budget has been spent and
// no further iterations can be started. Returns math.MaxInt when no limit is
// configured.
func (b *Budget) IterationsRemaining() int {
	if b.cfg.MaxIterations <= 0 {
		return math.MaxInt // effectively unlimited
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cfg.MaxIterations <= b.Iterations {
		return 0
	}
	return b.cfg.MaxIterations - b.Iterations
}

// RecordCallKey tracks equivalent call counts and returns true when the
// repeated-action breaker threshold is reached.
func (b *Budget) RecordCallKey(key string) (open bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.keyCounts[key]++
	if b.cfg.MaxRepeatedKey > 0 && b.keyCounts[key] > b.cfg.MaxRepeatedKey {
		return true
	}
	return false
}

// ContextTokensRemaining returns the estimated remaining context token capacity.
// Returns math.MaxInt when no token limit is configured.
func (b *Budget) ContextTokensRemaining() int {
	if b.cfg.MaxContextTokens <= 0 {
		return math.MaxInt
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.cfg.MaxContextTokens - b.ActiveContextSize
	if remaining < 0 {
		return 0
	}
	return remaining
}
