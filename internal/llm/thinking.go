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

import "strings"

// StripThinkTags removes all <think>...</think> blocks from s and trims
// surrounding whitespace. An unclosed <think> tag strips through the end of s.
func StripThinkTags(s string) string {
	content := s
	for {
		start := strings.Index(content, "<think>")
		if start < 0 {
			break
		}
		end := strings.Index(content[start:], "</think>")
		if end < 0 {
			content = content[:start]
			break
		}
		content = content[:start] + content[start+end+len("</think>"):]
	}
	return strings.TrimSpace(content)
}

// StripThinking removes <think>...</think> blocks from msg.Content and returns
// the updated Message.
func StripThinking(msg Message) Message {
	msg.Content = StripThinkTags(msg.Content)
	return msg
}
