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

package llm_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/tools"
)

func TestAppendAssistantAndToolResults_PairsRuntimeIDs(t *testing.T) {
	msgs := []llm.Message{{Role: "user", Content: "check pods"}}
	assistant := llm.Message{
		Role:    "assistant",
		Content: "calling tools",
		ToolCalls: []llm.ToolCall{
			{ID: "call_1", Index: 0, Name: "a", Arguments: json.RawMessage(`{"x":1}`)},
			{ID: "call_2", Index: 1, Name: "b", Arguments: json.RawMessage(`{"y":2}`)},
		},
	}
	results := []llm.ToolResult{
		{
			ToolCallID: "call_1",
			ToolName:   "a",
			Envelope:   tools.Envelope{Outcome: tools.OutcomeOK, Summary: "ok a"},
		},
		{
			// Omitted ID/Name should fall back to assistant.ToolCalls[1].
			Envelope: tools.Envelope{Outcome: tools.OutcomeOK, Summary: "ok b"},
		},
	}

	out := llm.AppendAssistantAndToolResults(msgs, assistant, results, false, false)
	require.Len(t, out, 4)
	require.Equal(t, "assistant", out[1].Role)
	require.Len(t, out[1].ToolCalls, 2)
	require.Equal(t, "call_1", out[1].ToolCalls[0].ID)
	require.Equal(t, "call_2", out[1].ToolCalls[1].ID)

	require.Equal(t, "tool", out[2].Role)
	require.Equal(t, "call_1", out[2].ToolCallID)
	require.Equal(t, "a", out[2].ToolName)
	var env0 tools.Envelope
	require.NoError(t, json.Unmarshal([]byte(out[2].Content), &env0))
	require.Equal(t, tools.OutcomeOK, env0.Outcome)
	require.Equal(t, "ok a", env0.Summary)

	require.Equal(t, "tool", out[3].Role)
	require.Equal(t, "call_2", out[3].ToolCallID)
	require.Equal(t, "b", out[3].ToolName)
	var env1 tools.Envelope
	require.NoError(t, json.Unmarshal([]byte(out[3].Content), &env1))
	require.Equal(t, "ok b", env1.Summary)
}

func TestAppendAssistantAndToolResults_SynthesizesFallbackIDs(t *testing.T) {
	msgs := []llm.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "check pods"},
	}
	origCalls := []llm.ToolCall{
		{ID: "", Index: 0, Name: "tool_a", Arguments: json.RawMessage(`{}`)},
		{ID: "", Index: 1, Name: "tool_b", Arguments: json.RawMessage(`{}`)},
	}
	assistant := llm.Message{
		Role:      "assistant",
		ToolCalls: origCalls,
	}
	results := []llm.ToolResult{
		{Envelope: tools.Envelope{Outcome: tools.OutcomeOK, Summary: "res a"}},
		{Envelope: tools.Envelope{Outcome: tools.OutcomeOK, Summary: "res b"}},
	}

	out := llm.AppendAssistantAndToolResults(msgs, assistant, results, false, false)
	require.Len(t, out, 5)
	require.Equal(t, "call_2_0", out[2].ToolCalls[0].ID)
	require.Equal(t, "call_2_1", out[2].ToolCalls[1].ID)
	require.Equal(t, "call_2_0", out[3].ToolCallID)
	require.Equal(t, "tool_a", out[3].ToolName)
	require.Equal(t, "call_2_1", out[4].ToolCallID)
	require.Equal(t, "tool_b", out[4].ToolName)

	// Caller's original ToolCalls slice must NOT be mutated.
	require.Empty(t, origCalls[0].ID)
	require.Empty(t, origCalls[1].ID)
}

func TestAppendAssistantAndToolResults_FallbackIDsUniqueAcrossTurnsAndSummarization(t *testing.T) {
	msgs := []llm.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "task"},
	}
	turn1 := llm.Message{
		Role: "assistant",
		ToolCalls: []llm.ToolCall{
			{ID: "", Index: 0, Name: "first", Arguments: json.RawMessage(`{}`)},
		},
	}
	msgs = llm.AppendAssistantAndToolResults(msgs, turn1, []llm.ToolResult{
		{Envelope: tools.Envelope{Outcome: tools.OutcomeOK}},
	}, false, false)
	require.Len(t, msgs, 4)
	turn1ID := msgs[2].ToolCalls[0].ID
	require.Equal(t, "call_2_0", turn1ID)

	// Simulate history shrink/summarization keeping turn1's assistant+tool messages
	// so len(msgs) drops back to 2 (the exact seq turn1 originally started with).
	shrunk := []llm.Message{msgs[2], msgs[3]}
	turn2 := llm.Message{
		Role: "assistant",
		ToolCalls: []llm.ToolCall{
			{ID: "", Index: 0, Name: "second", Arguments: json.RawMessage(`{}`)},
		},
	}
	out := llm.AppendAssistantAndToolResults(shrunk, turn2, []llm.ToolResult{
		{Envelope: tools.Envelope{Outcome: tools.OutcomeOK}},
	}, false, false)
	require.Len(t, out, 4)
	turn2ID := out[2].ToolCalls[0].ID
	require.NotEmpty(t, turn2ID)
	require.NotEqual(t, turn1ID, turn2ID)
	require.Equal(t, turn2ID, out[3].ToolCallID)
	require.Equal(t, "second", out[3].ToolName)

	// Mix of runtime-supplied ID and empty ID skips already-used IDs.
	turn3 := llm.Message{
		Role: "assistant",
		ToolCalls: []llm.ToolCall{
			{ID: "call_2_0", Index: 0, Name: "dup_guard", Arguments: json.RawMessage(`{}`)},
			{ID: "", Index: 1, Name: "third", Arguments: json.RawMessage(`{}`)},
		},
	}
	out3 := llm.AppendAssistantAndToolResults(out[:2], turn3, []llm.ToolResult{
		{Envelope: tools.Envelope{Outcome: tools.OutcomeOK}},
		{Envelope: tools.Envelope{Outcome: tools.OutcomeOK}},
	}, false, false)
	require.Equal(t, "call_2_0", out3[2].ToolCalls[0].ID)
	require.NotEqual(t, "call_2_0", out3[2].ToolCalls[1].ID)
	require.Equal(t, out3[2].ToolCalls[1].ID, out3[4].ToolCallID)
}

func TestAppendAssistantAndToolResults_NormalizesEmptyArguments(t *testing.T) {
	origCalls := []llm.ToolCall{
		{ID: "c0", Index: 0, Name: "t0", Arguments: nil},
		{ID: "c1", Index: 1, Name: "t1", Arguments: json.RawMessage("")},
		{ID: "c2", Index: 2, Name: "t2", Arguments: json.RawMessage("null")},
		{ID: "c3", Index: 3, Name: "t3", Arguments: json.RawMessage(`{"k":"v"}`)},
	}
	assistant := llm.Message{Role: "assistant", ToolCalls: origCalls}

	out := llm.AppendAssistantAndToolResults(nil, assistant, nil, false, false)
	require.Len(t, out, 1)
	require.JSONEq(t, "{}", string(out[0].ToolCalls[0].Arguments))
	require.JSONEq(t, "{}", string(out[0].ToolCalls[1].Arguments))
	require.JSONEq(t, "{}", string(out[0].ToolCalls[2].Arguments))
	require.JSONEq(t, `{"k":"v"}`, string(out[0].ToolCalls[3].Arguments))

	// Verify caller slice was not mutated.
	require.Nil(t, origCalls[0].Arguments)
	require.JSONEq(t, "null", string(origCalls[2].Arguments))

	// Direct NormalizeToolArguments whitespace case.
	require.JSONEq(t, "{}", string(llm.NormalizeToolArguments(json.RawMessage("  \t\n "))))
}

func TestAppendAssistantAndToolResults_ThinkingStripping(t *testing.T) {
	cases := []struct {
		name                   string
		isFinalTurn            bool
		enableThinkingAllTurns bool
		wantContent            string
	}{
		{name: "tool turn default strips", isFinalTurn: false, enableThinkingAllTurns: false, wantContent: "answer"},
		{name: "final turn preserves", isFinalTurn: true, enableThinkingAllTurns: false, wantContent: "<think>secret</think>answer"},
		{name: "all turns preserves", isFinalTurn: false, enableThinkingAllTurns: true, wantContent: "<think>secret</think>answer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assistant := llm.Message{Role: "assistant", Content: "<think>secret</think>answer"}
			out := llm.AppendAssistantAndToolResults(nil, assistant, nil, tc.isFinalTurn, tc.enableThinkingAllTurns)
			require.Len(t, out, 1)
			require.Equal(t, tc.wantContent, out[0].Content)
		})
	}
}

func TestContainsRawToolCallText(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{
			name:    "complete raw tool_call block",
			content: "<tool_call>\n{\"name\":\"k8s_list_pods\",\"arguments\":{}}\n</tool_call>",
			want:    true,
		},
		{
			name:    "truncated raw tool_call block",
			content: `<tool_call>{"name":"echo"`,
			want:    true,
		},
		{
			name:    "uppercase raw TOOL_CALL block",
			content: `<TOOL_CALL> {"name":"echo"}</TOOL_CALL>`,
			want:    true,
		},
		{
			name:    "raw tool_call with commentary inside tags",
			content: `<tool_call>call: {"name":"echo"}</tool_call>`,
			want:    true,
		},
		{
			name:    "prose mentioning tag",
			content: "Do not emit <tool_call> tags in your response.",
			want:    false,
		},
		{
			name:    "inline backticks",
			content: "Use `<tool_call>{\"name\":\"x\"}</tool_call>` format when explaining.",
			want:    false,
		},
		{
			name:    "fenced markdown code block",
			content: "Example:\n```json\n<tool_call>{\"name\":\"x\"}</tool_call>\n```\nDone.",
			want:    false,
		},
		{
			name:    "unclosed fenced code block",
			content: "Example:\n```\n<tool_call>{\"name\":\"x\"}</tool_call>",
			want:    false,
		},
		{
			name:    "unclosed inline backtick on same line",
			content: "See `<tool_call>{\"name\":\"x\"}</tool_call>",
			want:    false,
		},
		{
			name:    "unclosed inline backtick does not hide next line raw tool call",
			content: "See `example\n<tool_call>{\"name\":\"x\"}</tool_call>",
			want:    true,
		},
		{
			name:    "empty string",
			content: "",
			want:    false,
		},
		{
			name:    "prose and fenced block followed by real raw tool_call",
			content: "Example:\n```\n<tool_call>{\"name\":\"doc\"}</tool_call>\n```\n<tool_call>{\"name\":\"real\"}</tool_call>",
			want:    true,
		},
		{
			name:    "tag without json body",
			content: "<tool_call>just text</tool_call>",
			want:    false,
		},
		{
			name:    "multiple unclosed tags without json body",
			content: "<tool_call>one <tool_call>two",
			want:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, llm.ContainsRawToolCallText(tc.content))
		})
	}
}
