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
)

func TestStripThinkTags(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "single block", in: "<think>reasoning</think>answer", want: "answer"},
		{name: "multiple blocks", in: "<think>a</think>mid<think>b</think>end", want: "midend"},
		{name: "unclosed tag", in: "prefix<think>dangling", want: "prefix"},
		{name: "no tags", in: "plain answer", want: "plain answer"},
		{name: "trims surrounding whitespace", in: "  <think>x</think>  hi  ", want: "hi"},
		{name: "empty string", in: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, llm.StripThinkTags(tc.in))
		})
	}
}

func TestStripThinking(t *testing.T) {
	calls := []llm.ToolCall{
		{ID: "call_1", Index: 0, Name: "echo", Arguments: json.RawMessage(`{"k":"v"}`)},
	}
	msg := llm.Message{
		Role:      "assistant",
		Content:   "<think>x</think> hi",
		ToolCalls: calls,
	}
	got := llm.StripThinking(msg)
	require.Equal(t, "assistant", got.Role)
	require.Equal(t, "hi", got.Content)
	require.Equal(t, calls, got.ToolCalls)
}
