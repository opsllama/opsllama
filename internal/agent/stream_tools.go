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
	"context"
	"sync"

	ollamaapi "github.com/ollama/ollama/api"

	"github.com/devops-thiago/opsllama/internal/ollama"
	"github.com/devops-thiago/opsllama/internal/tools"
)

type incrementalToolOutcome struct {
	envelope tools.Envelope
	terminal *FinalReport
}

// incrementalToolBatch executes tool calls as they are decoded from the
// streaming model response.
type incrementalToolBatch struct {
	state        *runState
	toolCtx      context.Context
	toolCancel   context.CancelFunc
	mu           sync.Mutex
	byIndex      map[int]incrementalToolOutcome
	terminal     *FinalReport
	dispatched   bool
	invalid      bool
	streamChunks int
	pending      []ollamaapi.ToolCall
}

func newIncrementalToolBatch(s *runState, toolCtx context.Context) *incrementalToolBatch {
	toolCtx, toolCancel := context.WithCancel(toolCtx)
	return &incrementalToolBatch{state: s, toolCtx: toolCtx, toolCancel: toolCancel}
}

func (b *incrementalToolBatch) cancelTools() {
	if b.toolCancel != nil {
		b.toolCancel()
	}
}

func normalizedToolIndex(idx int) int {
	if idx < 0 {
		return 0
	}
	return idx
}

func (b *incrementalToolBatch) beginChunk() error {
	b.mu.Lock()
	b.streamChunks++
	b.mu.Unlock()
	return nil
}

func (b *incrementalToolBatch) flushPending() error {
	b.mu.Lock()
	pending := append([]ollamaapi.ToolCall(nil), b.pending...)
	b.pending = nil
	b.mu.Unlock()
	for _, tc := range pending {
		if err := b.executeToolCall(tc); err != nil {
			return err
		}
	}
	return nil
}

func (b *incrementalToolBatch) onToolCall(ctx context.Context, tc ollamaapi.ToolCall) error {
	if err := ctx.Err(); err != nil {
		b.cancelTools()
		return err
	}
	if err := b.toolCtx.Err(); err != nil {
		return err
	}
	if tc.Function.Name == finalReportTool {
		b.mu.Lock()
		b.invalid = true
		b.mu.Unlock()
		return nil
	}

	b.mu.Lock()
	invalid := b.invalid
	chunks := b.streamChunks
	b.mu.Unlock()
	if invalid {
		return nil
	}
	if chunks < 2 {
		b.mu.Lock()
		if b.invalid {
			b.mu.Unlock()
			return nil
		}
		b.pending = append(b.pending, tc)
		b.mu.Unlock()
		return nil
	}

	if err := b.flushPending(); err != nil {
		return err
	}
	return b.executeToolCall(tc)
}

func (b *incrementalToolBatch) executeToolCall(tc ollamaapi.ToolCall) error {
	if tools.InvalidatesToolCache(tc.Function.Name) {
		b.state.toolCache.invalidateAll()
	}
	env, terminal, err := b.state.runOneToolCall(b.toolCtx, tc)
	if err != nil {
		return err
	}

	idx := normalizedToolIndex(tc.Function.Index)

	b.mu.Lock()
	defer b.mu.Unlock()
	b.dispatched = true
	if b.byIndex == nil {
		b.byIndex = make(map[int]incrementalToolOutcome)
	}
	b.byIndex[idx] = incrementalToolOutcome{envelope: env, terminal: terminal}
	if terminal != nil && b.terminal == nil {
		b.terminal = terminal
	}
	return nil
}

func (b *incrementalToolBatch) hasDispatchedOutcomes() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dispatched && len(b.byIndex) > 0 && !b.invalid
}

func (b *incrementalToolBatch) executedCalls(calls []ollamaapi.ToolCall) []ollamaapi.ToolCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]ollamaapi.ToolCall, 0, len(calls))
	for _, tc := range calls {
		if tc.Function.Name == finalReportTool {
			continue
		}
		idx := normalizedToolIndex(tc.Function.Index)
		if _, ok := b.byIndex[idx]; ok {
			out = append(out, tc)
		}
	}
	return out
}

func (b *incrementalToolBatch) isUsable() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	// Single-chunk turns defer to executeToolBatch (parallel when applicable).
	return b.dispatched && !b.invalid && b.streamChunks > 1
}

func (b *incrementalToolBatch) terminalReport() *FinalReport {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.terminal
}

func (b *incrementalToolBatch) toolResults(calls []ollamaapi.ToolCall) []ollama.ToolResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]ollama.ToolResult, 0, len(calls))
	for _, tc := range calls {
		if tc.Function.Name == finalReportTool {
			continue
		}
		o, ok := b.byIndex[normalizedToolIndex(tc.Function.Index)]
		if !ok {
			continue
		}
		out = append(out, ollama.ToolResult{Envelope: o.envelope})
	}
	return out
}
