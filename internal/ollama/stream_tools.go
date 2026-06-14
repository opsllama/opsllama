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

package ollama

import (
	"encoding/json"

	ollamaapi "github.com/ollama/ollama/api"

	"github.com/devops-thiago/opsllama/internal/guard"
)

// maxToolCallStreamIndex tracks guard.DefaultBudget().MaxToolCalls so streamed
// tool-call indices remain reassemblable for a full turn.
var maxToolCallStreamIndex = guard.DefaultBudget().MaxToolCalls

// toolCallAccumulator reassembles tool calls that may arrive across multiple
// stream chunks, keyed by function.index.
type toolCallAccumulator struct {
	slots           []ollamaapi.ToolCall
	dispatched      []bool
	skipAllDispatch bool
	onComplete      func(ollamaapi.ToolCall) error
}

func newToolCallAccumulator(onComplete func(ollamaapi.ToolCall) error) *toolCallAccumulator {
	return &toolCallAccumulator{onComplete: onComplete}
}

func (a *toolCallAccumulator) ingest(chunks []ollamaapi.ToolCall, streamDone bool) error {
	if hasFinalReportInChunks(chunks) {
		a.skipAllDispatch = true
	}
	skipDispatch := a.skipAllDispatch
	for _, chunk := range chunks {
		if a.ignorePostDispatchArgFragment(chunk) {
			continue
		}
		priorLen := len(a.slots)
		idx := a.resolveIndex(chunk)
		if idx == priorLen && priorLen > 0 {
			if err := a.dispatchUndispatchedBeforeIndex(priorLen, skipDispatch); err != nil {
				return err
			}
		}
		a.ensureSlot(idx)
		a.mergeInto(idx, chunk)

		if !skipDispatch && shouldDispatchAfterChunk(a.slots[idx], chunk) {
			if err := a.tryDispatch(idx); err != nil {
				return err
			}
		}
	}
	if streamDone {
		return a.flushRemaining(skipDispatch)
	}
	return nil
}

func hasFinalReportInChunks(chunks []ollamaapi.ToolCall) bool {
	for _, chunk := range chunks {
		if chunk.Function.Name == "final_report" {
			return true
		}
	}
	return false
}

func (a *toolCallAccumulator) ignorePostDispatchArgFragment(chunk ollamaapi.ToolCall) bool {
	idx := chunk.Function.Index
	if idx < 0 || idx > maxToolCallStreamIndex {
		return false
	}
	if idx >= len(a.dispatched) || !a.dispatched[idx] {
		return false
	}
	// Trailing arg-only fragments after dispatch were already executed via
	// onComplete; merging them would make assembled() diverge from what ran.
	return chunk.Function.Name == ""
}

func (a *toolCallAccumulator) resolveIndex(chunk ollamaapi.ToolCall) int {
	idx := chunk.Function.Index
	if idx < 0 || idx > maxToolCallStreamIndex {
		return len(a.slots)
	}
	if idx < len(a.dispatched) && a.dispatched[idx] {
		return len(a.slots)
	}
	if idx < len(a.slots) {
		existing := a.slots[idx]
		if existing.Function.Name != "" && chunk.Function.Name != "" {
			if existing.Function.Name != chunk.Function.Name {
				return len(a.slots)
			}
			// Two standalone zero-arg calls may both use index 0.
			if existing.Function.Arguments.Len() == 0 && chunk.Function.Arguments.Len() == 0 {
				return len(a.slots)
			}
		}
	}
	return idx
}

func (a *toolCallAccumulator) ensureSlot(idx int) {
	for len(a.slots) <= idx {
		a.slots = append(a.slots, ollamaapi.ToolCall{})
		a.dispatched = append(a.dispatched, false)
	}
}

func (a *toolCallAccumulator) mergeInto(idx int, chunk ollamaapi.ToolCall) {
	slot := &a.slots[idx]
	if chunk.ID != "" {
		slot.ID = chunk.ID
	}
	if chunk.Function.Name != "" {
		slot.Function.Name = chunk.Function.Name
	}
	slot.Function.Index = idx
	mergeToolArguments(&slot.Function.Arguments, chunk.Function.Arguments)
}

func mergeToolArguments(dst *ollamaapi.ToolCallFunctionArguments, src ollamaapi.ToolCallFunctionArguments) {
	for k, v := range src.All() {
		dst.Set(k, v)
	}
}

func hasValidToolCallJSON(tc ollamaapi.ToolCall) bool {
	if tc.Function.Name == "" {
		return false
	}
	_, err := json.Marshal(tc.Function.Arguments)
	return err == nil
}

// shouldDispatchAfterChunk reports whether a merged tool call is ready for
// mid-stream dispatch after applying chunk. Dispatch requires a named chunk
// with arguments in the same fragment; name-only and arg-only fragments
// complete when a later index starts or at stream end.
func shouldDispatchAfterChunk(merged ollamaapi.ToolCall, chunk ollamaapi.ToolCall) bool {
	if !hasValidToolCallJSON(merged) || merged.Function.Name == "final_report" {
		return false
	}
	if chunk.Function.Name == "" {
		return false
	}
	return chunk.Function.Arguments.Len() > 0
}

func (a *toolCallAccumulator) dispatchUndispatchedBeforeIndex(until int, skipDispatch bool) error {
	if skipDispatch {
		return nil
	}
	for i := 0; i < until; i++ {
		if err := a.tryDispatch(i); err != nil {
			return err
		}
	}
	return nil
}

func (a *toolCallAccumulator) tryDispatch(idx int) error {
	if a.dispatched[idx] {
		return nil
	}
	tc := a.slots[idx]
	if tc.Function.Name == "final_report" || !hasValidToolCallJSON(tc) {
		return nil
	}
	a.dispatched[idx] = true
	if a.onComplete != nil {
		return a.onComplete(tc)
	}
	return nil
}

func (a *toolCallAccumulator) flushRemaining(skipDispatch bool) error {
	if skipDispatch {
		return nil
	}
	for i := range a.slots {
		if a.dispatched[i] {
			continue
		}
		tc := a.slots[i]
		if tc.Function.Name == "" || tc.Function.Name == "final_report" {
			continue
		}
		if !hasValidToolCallJSON(tc) {
			continue
		}
		a.dispatched[i] = true
		if a.onComplete != nil {
			if err := a.onComplete(tc); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *toolCallAccumulator) assembled() []ollamaapi.ToolCall {
	out := make([]ollamaapi.ToolCall, 0, len(a.slots))
	for _, tc := range a.slots {
		if tc.Function.Name != "" {
			out = append(out, tc)
		}
	}
	return out
}
