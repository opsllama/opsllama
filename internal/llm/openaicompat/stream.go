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

package openaicompat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/llm"
)

const (
	sseInitialBufSize    = 64 * 1024
	sseMaxLineSize       = 4 * 1024 * 1024
	toolDispatchQueueCap = 64
	defaultMaxStreamIdx  = 64
	finalReportToolName  = "final_report"
)

var maxToolCallStreamIndex = max(guard.DefaultBudget().MaxToolCalls, defaultMaxStreamIdx)

type streamChunk struct {
	Choices []streamChoice `json:"choices"`
	Usage   *wireUsage     `json:"usage,omitempty"`
}

type streamChoice struct {
	Delta        streamDelta `json:"delta"`
	FinishReason *string     `json:"finish_reason,omitempty"`
}

type streamDelta struct {
	Role             string                `json:"role,omitempty"`
	Content          string                `json:"content,omitempty"`
	ReasoningContent string                `json:"reasoning_content,omitempty"`
	Reasoning        string                `json:"reasoning,omitempty"`
	ToolCalls        []streamToolCallDelta `json:"tool_calls,omitempty"`
}

type streamToolCallDelta struct {
	Index    *int                    `json:"index,omitempty"`
	ID       string                  `json:"id,omitempty"`
	Type     string                  `json:"type,omitempty"`
	Function streamToolCallFuncDelta `json:"function,omitempty"`
}

type streamToolCallFuncDelta struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type wireUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type toolCallSlot struct {
	index      int
	id         string
	name       strings.Builder
	args       strings.Builder
	dispatched bool
}

type toolCallStreamAssembler struct {
	slots             []toolCallSlot
	lastIdx           int
	firstUndispatched int
	skipAllDispatch   bool
	onComplete        func(llm.ToolCall) error
}

func newToolCallStreamAssembler(onComplete func(llm.ToolCall) error) *toolCallStreamAssembler {
	return &toolCallStreamAssembler{
		lastIdx:    -1,
		onComplete: onComplete,
	}
}

func (a *toolCallStreamAssembler) ingest(deltas []streamToolCallDelta) error {
	for _, d := range deltas {
		idx, err := a.resolveSlotIndex(d.Index)
		if err != nil {
			return err
		}
		a.ensureSlot(idx)
		if idx != a.lastIdx && idx > a.firstUndispatched {
			if err := a.dispatchPriorSlots(idx); err != nil {
				return err
			}
		}
		a.lastIdx = idx
		slot := &a.slots[idx]
		slot.index = idx
		if d.ID != "" {
			slot.id = d.ID
		}
		if d.Function.Name != "" {
			slot.name.WriteString(d.Function.Name)
		}
		if d.Function.Arguments != "" {
			slot.args.WriteString(d.Function.Arguments)
		}
		if slot.name.String() == finalReportToolName {
			a.skipAllDispatch = true
		}
	}
	return nil
}

func (a *toolCallStreamAssembler) resolveSlotIndex(idx *int) (int, error) {
	if idx != nil && *idx >= 0 && *idx <= maxToolCallStreamIndex {
		return *idx, nil
	}
	next := len(a.slots)
	if next > maxToolCallStreamIndex {
		return 0, fmt.Errorf("openaicompat: tool call stream exceeded maximum of %d slots", maxToolCallStreamIndex+1)
	}
	return next, nil
}

func (a *toolCallStreamAssembler) ensureSlot(idx int) {
	for len(a.slots) <= idx {
		a.slots = append(a.slots, toolCallSlot{index: len(a.slots)})
	}
}

func (a *toolCallStreamAssembler) dispatchPriorSlots(until int) error {
	if a.skipAllDispatch || a.onComplete == nil {
		return nil
	}
	for j := a.firstUndispatched; j < until && j < len(a.slots); j++ {
		if err := a.tryDispatchSlot(j); err != nil {
			return err
		}
		if j == a.firstUndispatched && a.slots[j].dispatched {
			a.firstUndispatched++
		}
	}
	return nil
}

func (a *toolCallStreamAssembler) tryDispatchSlot(idx int) error {
	slot := &a.slots[idx]
	if slot.dispatched {
		return nil
	}
	name := slot.name.String()
	if name == "" || name == finalReportToolName {
		return nil
	}
	// Defer slots that have not received any argument fragments yet: an empty
	// buffer is indistinguishable from arguments that have not started streaming.
	if slot.args.Len() == 0 {
		return nil
	}
	args := normalizedArgs(slot.args.String())
	if !json.Valid(args) {
		return nil
	}
	slot.dispatched = true
	return a.onComplete(llm.ToolCall{
		ID:        normalizedCallID(slot.id, idx),
		Index:     idx,
		Name:      name,
		Arguments: args,
	})
}

func (a *toolCallStreamAssembler) finalize() ([]llm.ToolCall, error) {
	out := make([]llm.ToolCall, 0, len(a.slots))
	for i := range a.slots {
		tc, ok, err := a.buildFinalToolCall(i)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if !a.slots[i].dispatched && !a.skipAllDispatch && tc.Name != finalReportToolName && a.onComplete != nil {
			a.slots[i].dispatched = true
			if err := a.onComplete(tc); err != nil {
				return nil, err
			}
		}
		out = append(out, tc)
	}
	return out, nil
}

func (a *toolCallStreamAssembler) buildFinalToolCall(idx int) (llm.ToolCall, bool, error) {
	slot := &a.slots[idx]
	name := slot.name.String()
	if name == "" {
		if slot.args.Len() > 0 || slot.id != "" {
			return llm.ToolCall{}, false, fmt.Errorf("openaicompat: tool call at index %d has missing function name", idx)
		}
		return llm.ToolCall{}, false, nil
	}
	args := normalizedArgs(slot.args.String())
	if !json.Valid(args) {
		return llm.ToolCall{}, false, fmt.Errorf("openaicompat: tool call %q (index %d) has invalid JSON arguments", name, idx)
	}
	return llm.ToolCall{
		ID:        normalizedCallID(slot.id, idx),
		Index:     idx,
		Name:      name,
		Arguments: args,
	}, true, nil
}

func normalizedArgs(raw string) json.RawMessage {
	return llm.NormalizeToolArguments(json.RawMessage(raw))
}

func normalizedCallID(id string, idx int) string {
	if id != "" {
		return id
	}
	return fmt.Sprintf("call_%d", idx)
}

type asyncToolDispatch struct {
	ctx       context.Context
	cancel    context.CancelFunc
	handler   llm.ToolCallHandler
	jobs      chan llm.ToolCall
	done      chan struct{}
	closeOnce sync.Once
	mu        sync.Mutex
	err       error
}

func newAsyncToolDispatch(parent context.Context, handler llm.ToolCallHandler) *asyncToolDispatch {
	if handler == nil {
		return &asyncToolDispatch{}
	}
	ctx, cancel := context.WithCancel(parent)
	d := &asyncToolDispatch{
		ctx:     ctx,
		cancel:  cancel,
		handler: handler,
		jobs:    make(chan llm.ToolCall, toolDispatchQueueCap),
		done:    make(chan struct{}),
	}
	go d.worker()
	return d
}

func (d *asyncToolDispatch) worker() {
	defer close(d.done)
	for tc := range d.jobs {
		if d.isStopped() {
			continue
		}
		if err := d.handler(d.ctx, tc); err != nil {
			d.recordError(err)
		}
	}
}

func (d *asyncToolDispatch) isStopped() bool {
	d.mu.Lock()
	stopped := d.err != nil
	d.mu.Unlock()
	return stopped || d.ctx.Err() != nil
}

func (d *asyncToolDispatch) recordError(err error) {
	d.mu.Lock()
	if d.err == nil {
		d.err = err
	}
	d.cancel()
	d.mu.Unlock()
}

func (d *asyncToolDispatch) onComplete(tc llm.ToolCall) error {
	if d.handler == nil {
		return nil
	}
	d.mu.Lock()
	if d.err != nil {
		err := d.err
		d.mu.Unlock()
		return err
	}
	d.mu.Unlock()

	select {
	case d.jobs <- tc:
		return nil
	case <-d.ctx.Done():
		d.mu.Lock()
		err := d.err
		if err == nil {
			err = d.ctx.Err()
		}
		d.mu.Unlock()
		return err
	}
}

func (d *asyncToolDispatch) wait() error {
	if d.handler == nil || d.jobs == nil {
		return nil
	}
	d.closeOnce.Do(func() { close(d.jobs) })
	<-d.done
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.err
}

func (d *asyncToolDispatch) shutdown() {
	if d.handler == nil {
		return
	}
	if d.cancel != nil {
		d.cancel()
	}
	_ = d.wait()
}

type sseStreamState struct {
	role      string
	content   strings.Builder
	usage     llm.TokenUsage
	assembler *toolCallStreamAssembler
	hook      llm.StreamChunkHook
}

func consumeSSEStream(ctx context.Context, r io.Reader, thinkingOn bool, opts llm.ChatOptions) (llm.TurnResult, error) {
	dispatch := newAsyncToolDispatch(ctx, opts.OnToolCall)
	defer dispatch.shutdown()

	var onComplete func(llm.ToolCall) error
	if opts.OnToolCall != nil {
		onComplete = dispatch.onComplete
	}
	state := &sseStreamState{
		assembler: newToolCallStreamAssembler(onComplete),
		hook:      opts.OnStreamChunk,
	}

	if err := scanSSELines(r, state); err != nil {
		return llm.TurnResult{}, err
	}

	calls, err := state.assembler.finalize()
	if err != nil {
		return llm.TurnResult{}, err
	}
	if err := dispatch.wait(); err != nil {
		return llm.TurnResult{}, err
	}

	role := state.role
	if role == "" {
		role = "assistant"
	}
	msg := llm.Message{
		Role:      role,
		Content:   state.content.String(),
		ToolCalls: calls,
	}
	if !thinkingOn {
		msg = llm.StripThinking(msg)
	}
	return llm.TurnResult{Message: msg, Usage: state.usage}, nil
}

func scanSSELines(r io.Reader, state *sseStreamState) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, sseInitialBufSize), sseMaxLineSize)

	for scanner.Scan() {
		payload, ok := extractSSEData(scanner.Text())
		if !ok {
			continue
		}
		if payload == "[DONE]" {
			break
		}
		if err := processSSEChunk(payload, state); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("openaicompat: read SSE stream: %w", err)
	}
	return nil
}

func extractSSEData(rawLine string) (string, bool) {
	line := strings.TrimRight(rawLine, "\r")
	if line == "" || strings.HasPrefix(line, ":") {
		return "", false
	}
	if !strings.HasPrefix(line, "data:") {
		return "", false
	}
	payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	return payload, payload != ""
}

func processSSEChunk(payload string, state *sseStreamState) error {
	var chunk streamChunk
	if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
		return fmt.Errorf("openaicompat: decode SSE chunk: %w", err)
	}
	if chunk.Usage != nil {
		state.usage.PromptEvalCount = chunk.Usage.PromptTokens
		state.usage.EvalCount = chunk.Usage.CompletionTokens
	}
	for _, choice := range chunk.Choices {
		if err := processStreamChoice(choice, state); err != nil {
			return err
		}
	}
	return nil
}

func processStreamChoice(choice streamChoice, state *sseStreamState) error {
	if isSubstantiveChoice(choice) && state.hook != nil {
		if err := state.hook(); err != nil {
			return err
		}
	}
	if choice.Delta.Role != "" {
		state.role = choice.Delta.Role
	}
	// ReasoningContent / Reasoning deltas are intentionally not merged into
	// Content because llm.Message has no separate Thinking field; they are
	// still observed by isSubstantiveChoice so liveness hooks stay active.
	if choice.Delta.Content != "" {
		state.content.WriteString(choice.Delta.Content)
	}
	if len(choice.Delta.ToolCalls) > 0 {
		return state.assembler.ingest(choice.Delta.ToolCalls)
	}
	return nil
}

func isSubstantiveChoice(choice streamChoice) bool {
	d := choice.Delta
	if d.Content != "" || d.ReasoningContent != "" || d.Reasoning != "" || len(d.ToolCalls) > 0 {
		return true
	}
	return choice.FinishReason == nil
}

type httpStatusError struct {
	statusCode int
	body       string
}

func (e *httpStatusError) Error() string {
	if e.body != "" {
		return fmt.Sprintf("openaicompat: HTTP %d: %s", e.statusCode, e.body)
	}
	return fmt.Sprintf("openaicompat: HTTP %d", e.statusCode)
}

func shouldNonStreamFallback(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) {
		return true
	}
	var statusErr *httpStatusError
	if errors.As(err, &statusErr) && statusErr.statusCode == http.StatusBadRequest {
		lower := strings.ToLower(statusErr.body)
		return strings.Contains(lower, "stream_options") || strings.Contains(lower, "stream")
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalid character") ||
		strings.Contains(msg, "unexpected end of json") ||
		strings.Contains(msg, "unexpected eof")
}
