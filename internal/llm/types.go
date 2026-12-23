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
	"context"
	"encoding/json"

	"github.com/opsllama/opsllama/internal/tools"
)

// Client is the runtime-neutral interface implemented by LLM backend clients
// (for example internal/ollama.Client and future OpenAI-compatible backends).
type Client interface {
	// Backend returns the canonical lowercase backend identifier (e.g. "ollama").
	Backend() string
	// Model returns the configured model identifier.
	Model() string
	// NumCtx returns the requested context window size in tokens (0 = server default).
	NumCtx() int
	// Ping verifies the backend server is reachable.
	Ping(ctx context.Context) error
	// Version queries the backend server version string, if available.
	Version(ctx context.Context) (string, error)
	// InspectModel returns non-generative metadata about the configured model.
	InspectModel(ctx context.Context) (ModelInfo, error)
	// CheckToolCapability verifies the configured model supports tool calling.
	CheckToolCapability(ctx context.Context) error
	// Chat sends a chat request with default ChatOptions.
	Chat(ctx context.Context, msgs []Message, reg *tools.Registry, isFinalTurn bool) (TurnResult, error)
	// ChatWithOptions sends a chat request with optional streaming hooks.
	ChatWithOptions(ctx context.Context, msgs []Message, reg *tools.Registry, isFinalTurn bool, opts ChatOptions) (TurnResult, error)
	// Close releases idle connections held exclusively by this client. Safe to call multiple times.
	Close()
}

// Options configures runtime-neutral inference parameters for an LLM client.
type Options struct {
	// EnableThinkingAllTurns controls whether thinking is enabled for tool-driven turns.
	// When false (default), thinking is enabled only on the final synthesis turn.
	EnableThinkingAllTurns bool

	// NumCtx is the context window size in tokens. 0 means use the server default.
	NumCtx int
	// NumPredict caps tokens generated per turn. 0 means use the server default.
	NumPredict int
	// Temperature, TopK, and TopP use pointer types so that nil means
	// "do not override the server default" while a pointer to 0 means
	// "explicitly set to zero".
	Temperature *float64
	TopK        *int
	TopP        *float64
	// RepeatPenalty uses the same pointer convention; nil means server default.
	RepeatPenalty *float64
	// Seed is the random seed. 0 means use a random seed (server default).
	Seed int
}

// Message is a single turn in the runtime-neutral chat history.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolName   string     `json:"tool_name,omitempty"`
}

// ToolCall represents a single model-requested tool invocation.
type ToolCall struct {
	ID        string          `json:"id,omitempty"`
	Index     int             `json:"index"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ToolResult pairs an executed tool's Envelope with the call metadata that
// produced it, ready for history appending via AppendAssistantAndToolResults.
type ToolResult struct {
	ToolCallID string
	ToolName   string
	Envelope   tools.Envelope
}

// TokenUsage tracks token consumption for a single model turn.
type TokenUsage struct {
	PromptEvalCount int
	EvalCount       int
}

// TurnResult is the assembled result of one chat call.
type TurnResult struct {
	Message Message
	Usage   TokenUsage
}

// ToolCallHandler is invoked for each complete tool call detected during a
// streaming chat response. Chat waits for all handlers before returning.
type ToolCallHandler func(ctx context.Context, tc ToolCall) error

// StreamChunkHook is invoked before each substantive streaming chunk (content,
// tool calls, or non-terminal frames). Empty terminal done markers are skipped.
type StreamChunkHook func() error

// ChatOptions configures optional behaviour for Client.ChatWithOptions.
type ChatOptions struct {
	// OnToolCall, when set, is called as soon as each tool call is fully
	// decoded from the stream. Handlers run serially to match the agent loop's
	// sequential tool-state contract; Chat blocks until every handler returns.
	OnToolCall ToolCallHandler
	// OnStreamChunk, when set, is called before each substantive stream chunk.
	OnStreamChunk StreamChunkHook
}

// ToolSupport reports whether a model is known to support tool calling.
type ToolSupport int

const (
	// ToolSupportUnknown means the runtime did not report tool-calling capability metadata.
	ToolSupportUnknown ToolSupport = iota
	// ToolSupportYes means the runtime confirmed tool-calling support.
	ToolSupportYes
	// ToolSupportNo means the runtime confirmed the model does not support tool calling.
	ToolSupportNo
)

// ModelInfo holds runtime-neutral metadata about the configured model without
// running generation.
type ModelInfo struct {
	Capabilities         []string
	ToolSupport          ToolSupport
	ServingContextLength int
	ModelContextLength   int
}
