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
	"fmt"
	"strings"
)

// ThinkMode controls how the client suppresses reasoning/thinking on tool turns.
type ThinkMode int

const (
	// ThinkModeNone sends no backend-specific thinking parameter (still strips <think> tags).
	ThinkModeNone ThinkMode = iota
	// ThinkModeChatTemplateKwargs sends chat_template_kwargs: {"enable_thinking": false}
	// when thinking is disabled for a turn.
	ThinkModeChatTemplateKwargs
)

// Profile describes backend-specific capabilities and metadata endpoints for an
// OpenAI-compatible inference server.
type Profile struct {
	// Name is the canonical lowercase backend identifier ("vllm", "llamacpp").
	Name string
	// DefaultHost is used when no explicit host is configured.
	DefaultHost string
	// ThinkMode controls how thinking suppression is signaled in chat requests.
	ThinkMode ThinkMode
	// SupportsTopK reports whether the server accepts top_k in chat requests.
	SupportsTopK bool
	// SupportsRepeatPenalty reports whether the server accepts repeat_penalty in chat requests.
	SupportsRepeatPenalty bool
	// ToolSupportHint is shown by doctor/errors when tool capability is unknown or missing.
	ToolSupportHint string
}

// ProfileVLLM describes a vLLM OpenAI-compatible server.
var ProfileVLLM = Profile{
	Name:                  "vllm",
	DefaultHost:           "http://localhost:8000",
	ThinkMode:             ThinkModeChatTemplateKwargs,
	SupportsTopK:          true,
	SupportsRepeatPenalty: false,
	ToolSupportHint:       "Ensure vLLM was started with --enable-auto-tool-choice and --tool-call-parser <parser> for your model.",
}

// ProfileLlamaCpp describes a llama.cpp llama-server instance.
var ProfileLlamaCpp = Profile{
	Name:                  "llamacpp",
	DefaultHost:           "http://localhost:8080",
	ThinkMode:             ThinkModeChatTemplateKwargs,
	SupportsTopK:          true,
	SupportsRepeatPenalty: true,
	ToolSupportHint:       "Ensure llama-server was started with --jinja for native tool calling.",
}

// ProfileByName returns the predefined Profile matching name (case-insensitive).
func ProfileByName(name string) (Profile, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case ProfileVLLM.Name:
		return ProfileVLLM, nil
	case ProfileLlamaCpp.Name:
		return ProfileLlamaCpp, nil
	default:
		return Profile{}, fmt.Errorf("openaicompat: unknown backend profile %q (expected %q or %q)", name, ProfileVLLM.Name, ProfileLlamaCpp.Name)
	}
}
