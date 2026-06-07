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
	state      *runState
	toolCtx    context.Context
	mu         sync.Mutex
	outcomes   []incrementalToolOutcome
	terminal   *FinalReport
	dispatched bool
}

func newIncrementalToolBatch(s *runState, toolCtx context.Context) *incrementalToolBatch {
	return &incrementalToolBatch{state: s, toolCtx: toolCtx}
}

func (b *incrementalToolBatch) onToolCall(ctx context.Context, tc ollamaapi.ToolCall) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if tc.Function.Name == finalReportTool {
		return nil
	}
	env, terminal, err := b.state.runOneToolCall(b.toolCtx, tc)
	if err != nil {
		return err
	}

	idx := tc.Function.Index
	if idx < 0 {
		idx = 0
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.dispatched = true
	for len(b.outcomes) <= idx {
		b.outcomes = append(b.outcomes, incrementalToolOutcome{})
	}
	b.outcomes[idx] = incrementalToolOutcome{envelope: env, terminal: terminal}
	if terminal != nil && b.terminal == nil {
		b.terminal = terminal
	}
	return nil
}

func (b *incrementalToolBatch) wasDispatched() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dispatched
}

func (b *incrementalToolBatch) terminalReport() *FinalReport {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.terminal
}

func (b *incrementalToolBatch) toolResults() []ollama.ToolResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]ollama.ToolResult, len(b.outcomes))
	for i, o := range b.outcomes {
		out[i] = ollama.ToolResult{Envelope: o.envelope}
	}
	return out
}
