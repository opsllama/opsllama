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

package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	openToolCallTag  = "<tool_call>"
	closeToolCallTag = "</tool_call>"
)

var jsonNullLiteral = []byte("null")

// AppendAssistantAndToolResults appends the assistant turn and its matching
// role="tool" result messages to msgs, returning the updated slice.
//
// Guarantees:
//  1. When !isFinalTurn && !enableThinkingAllTurns, <think>...</think> blocks
//     are stripped from assistant.Content via StripThinking.
//  2. The caller's assistant.ToolCalls slice is never mutated in place.
//  3. Every ToolCall in assistant.ToolCalls with an empty ID receives a
//     deterministic, conversation-unique fallback ID ("call_<seq>_<slot>").
//  4. Every ToolCall with nil, empty, or "null" Arguments is normalized to "{}".
//  5. Each appended role="tool" message carries ToolCallID and ToolName
//     paired 1:1 with assistant.ToolCalls[i] (falling back to assistant.ToolCalls[i].ID
//     and assistant.ToolCalls[i].Name when ToolResult omits them).
func AppendAssistantAndToolResults(
	msgs []Message,
	assistant Message,
	results []ToolResult,
	isFinalTurn bool,
	enableThinkingAllTurns bool,
) []Message {
	if !isFinalTurn && !enableThinkingAllTurns {
		assistant = StripThinking(assistant)
	}
	if len(assistant.ToolCalls) > 0 {
		assistant.ToolCalls = cloneAndNormalizeToolCalls(msgs, assistant.ToolCalls)
	}
	msgs = append(msgs, assistant)
	for i, r := range results {
		callID := r.ToolCallID
		toolName := r.ToolName
		if i < len(assistant.ToolCalls) {
			if callID == "" {
				callID = assistant.ToolCalls[i].ID
			}
			if toolName == "" {
				toolName = assistant.ToolCalls[i].Name
			}
		}
		raw, _ := json.Marshal(r.Envelope)
		msgs = append(msgs, Message{
			Role:       "tool",
			Content:    string(raw),
			ToolCallID: callID,
			ToolName:   toolName,
		})
	}
	return msgs
}

func cloneAndNormalizeToolCalls(history []Message, calls []ToolCall) []ToolCall {
	cloned := make([]ToolCall, len(calls))
	copy(cloned, calls)

	needsFallback := false
	for i := range cloned {
		cloned[i].Arguments = NormalizeToolArguments(cloned[i].Arguments)
		if cloned[i].ID == "" {
			needsFallback = true
		}
	}
	if !needsFallback {
		return cloned
	}

	used := collectUsedToolCallIDs(history, cloned)
	seq := len(history)
	for i := range cloned {
		if cloned[i].ID != "" {
			continue
		}
		id := fmt.Sprintf("call_%d_%d", seq, i)
		for {
			if _, exists := used[id]; !exists {
				break
			}
			seq++
			id = fmt.Sprintf("call_%d_%d", seq, i)
		}
		cloned[i].ID = id
		used[id] = struct{}{}
	}
	return cloned
}

func collectUsedToolCallIDs(history []Message, current []ToolCall) map[string]struct{} {
	used := make(map[string]struct{})
	for _, m := range history {
		if m.ToolCallID != "" {
			used[m.ToolCallID] = struct{}{}
		}
		for _, tc := range m.ToolCalls {
			if tc.ID != "" {
				used[tc.ID] = struct{}{}
			}
		}
	}
	for _, tc := range current {
		if tc.ID != "" {
			used[tc.ID] = struct{}{}
		}
	}
	return used
}

// NormalizeToolArguments returns json.RawMessage("{}") when raw is empty,
// whitespace-only, or the JSON literal "null"; otherwise returns raw unchanged.
func NormalizeToolArguments(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, jsonNullLiteral) {
		return json.RawMessage("{}")
	}
	return raw
}

// ContainsRawToolCallText reports whether content contains a raw model-emitted
// <tool_call> block (e.g. from a runtime whose tool-call parser is disabled or
// misconfigured) outside of markdown fenced code blocks and inline backticks.
// It never parses or executes tool calls.
func ContainsRawToolCallText(content string) bool {
	if !strings.Contains(content, "<") {
		return false
	}
	lower := strings.ToLower(stripMarkdownCode(content))
	offset := 0
	closeCursor := 0
	for {
		idx := strings.Index(lower[offset:], openToolCallTag)
		if idx < 0 {
			return false
		}
		after := offset + idx + len(openToolCallTag)
		if strings.HasPrefix(strings.TrimLeft(lower[after:], " \t\n\r"), "{") {
			return true
		}
		closeCursor = advanceCloseToolCallCursor(lower, after, closeCursor)
		if closeCursor >= after && strings.Contains(lower[after:closeCursor], "{") {
			return true
		}
		offset = after
	}
}

func advanceCloseToolCallCursor(lower string, after, closeCursor int) int {
	if closeCursor < 0 || closeCursor >= after {
		return closeCursor
	}
	if rel := strings.Index(lower[after:], closeToolCallTag); rel >= 0 {
		return after + rel
	}
	return -1
}

func stripMarkdownCode(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	i := 0
	for i < len(s) {
		if strings.HasPrefix(s[i:], "```") {
			end := strings.Index(s[i+3:], "```")
			if end < 0 {
				break
			}
			i += 3 + end + 3
			sb.WriteByte(' ')
			continue
		}
		if s[i] == '`' {
			i = skipInlineBacktick(s, i, &sb)
			continue
		}
		sb.WriteByte(s[i])
		i++
	}
	return sb.String()
}

func skipInlineBacktick(s string, start int, sb *strings.Builder) int {
	endTick := strings.IndexByte(s[start+1:], '`')
	endNL := strings.IndexByte(s[start+1:], '\n')
	if endTick >= 0 && (endNL < 0 || endTick < endNL) {
		sb.WriteByte(' ')
		return start + 1 + endTick + 1
	}
	if endNL >= 0 {
		return start + 1 + endNL
	}
	return len(s)
}
