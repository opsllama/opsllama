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
type Budget struct {
	cfg       BudgetConfig
	startTime time.Time

	Iterations        int
	ToolCalls         int
	ToolBytes         int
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
	if b.cfg.MaxIterations > 0 && b.Iterations >= b.cfg.MaxIterations {
		return &BudgetError{Reason: fmt.Sprintf("max iterations (%d) reached", b.cfg.MaxIterations)}
	}
	b.Iterations++
	return nil
}

// CheckToolCall returns an error if the tool-call count would be exceeded.
func (b *Budget) CheckToolCall() error {
	if b.cfg.MaxToolCalls > 0 && b.ToolCalls >= b.cfg.MaxToolCalls {
		return &BudgetError{Reason: fmt.Sprintf("max tool calls (%d) reached", b.cfg.MaxToolCalls)}
	}
	b.ToolCalls++
	return nil
}

// AddToolBytes accumulates output size and returns an error if capped.
func (b *Budget) AddToolBytes(n int) error {
	b.ToolBytes += n
	if b.cfg.MaxToolBytes > 0 && b.ToolBytes > b.cfg.MaxToolBytes {
		return &BudgetError{Reason: fmt.Sprintf("max tool output bytes (%d) exceeded", b.cfg.MaxToolBytes)}
	}
	return nil
}

// AddTokens accumulates context token estimates.
func (b *Budget) AddTokens(prompt, eval int) error {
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
	b.ContextToks += prompt + eval
}

// CheckWallClock returns an error if the run has exceeded the wall-clock limit.
func (b *Budget) CheckWallClock() error {
	if b.cfg.MaxWallClock > 0 && time.Since(b.startTime) > b.cfg.MaxWallClock {
		return &BudgetError{Reason: fmt.Sprintf("max wall-clock duration (%s) exceeded", b.cfg.MaxWallClock)}
	}
	return nil
}

// IterationsRemaining returns MaxIterations minus the number of iterations
// already consumed by CheckIteration calls. A return value of 0 means all
// budget has been spent and no further iterations can be started. Returns
// math.MaxInt when no limit is configured.
func (b *Budget) IterationsRemaining() int {
	if b.cfg.MaxIterations <= 0 {
		return math.MaxInt // effectively unlimited
	}
	if b.cfg.MaxIterations <= b.Iterations {
		return 0
	}
	return b.cfg.MaxIterations - b.Iterations
}

// RecordCallKey tracks equivalent call counts and returns true when the
// repeated-action breaker threshold is reached.
func (b *Budget) RecordCallKey(key string) (open bool) {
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
	remaining := b.cfg.MaxContextTokens - b.ActiveContextSize
	if remaining < 0 {
		return 0
	}
	return remaining
}
