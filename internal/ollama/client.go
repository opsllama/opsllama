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
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	ollamaapi "github.com/ollama/ollama/api"
	ollamaenv "github.com/ollama/ollama/envconfig"
	ollamamodel "github.com/ollama/ollama/types/model"

	"github.com/opsllama/opsllama/internal/errwrap"
	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/tools"
)

var _ llm.Client = (*Client)(nil)

// Options configures the Ollama client.
type Options = llm.Options

// Client wraps the Ollama API client with SRE-agent-specific logic.
type Client struct {
	api           *ollamaapi.Client
	httpClient    *http.Client
	ownsTransport bool
	model         string
	opts          Options
	toolCache     *llm.SchemaCache[ollamaapi.Tools]
}

// newHTTPClient returns an HTTP client and reports whether its transport is
// exclusively owned by this client (cloned from http.DefaultTransport). When
// http.DefaultTransport is not a *http.Transport (for example, replaced by an
// instrumentation wrapper), the fallback uses it directly and reports false so
// Close never tears down the shared process-wide connection pool.
func newHTTPClient() (*http.Client, bool) {
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		return &http.Client{Transport: base.Clone()}, true
	}
	return &http.Client{Transport: http.DefaultTransport}, false
}

// New creates a new Ollama Client using the default Ollama host.
func New(model string, opts Options) (*Client, error) {
	httpClient, ownsTransport := newHTTPClient()
	api := ollamaapi.NewClient(ollamaenv.Host(), httpClient)
	return &Client{
		api:           api,
		httpClient:    httpClient,
		ownsTransport: ownsTransport,
		model:         model,
		opts:          opts,
		toolCache:     llm.NewSchemaCache(buildOllamaTools),
	}, nil
}

// Close releases idle HTTP connections held by the underlying Ollama client.
// If the client fell back to a shared non-cloneable transport, Close is a
// no-op so other clients' connection pools are unaffected. Calling Close on a
// nil Client or multiple times is safe.
func (c *Client) Close() {
	if c == nil || c.httpClient == nil || !c.ownsTransport {
		return
	}
	c.httpClient.CloseIdleConnections()
}

// Backend returns the canonical backend identifier.
func (c *Client) Backend() string { return "ollama" }

// Model returns the model name this client is configured to use.
func (c *Client) Model() string { return c.model }

// NumCtx returns the context window this client requests from Ollama.
func (c *Client) NumCtx() int { return c.opts.NumCtx }

// Ping confirms the Ollama server is reachable.
func (c *Client) Ping(ctx context.Context) error {
	// /api/version or /api/tags — use List as a lightweight probe
	_, err := c.api.List(ctx)
	if err != nil {
		return errwrap.WithSentinel(ErrUnreachable, fmt.Errorf("ollama: server unreachable: %w", err))
	}
	return nil
}

// Version queries the Ollama server version endpoint (/api/version).
func (c *Client) Version(ctx context.Context) (string, error) {
	ver, err := c.api.Version(ctx)
	if err != nil {
		return "", errwrap.WithSentinel(ErrUnreachable, fmt.Errorf("ollama: server unreachable: %w", err))
	}
	return ver, nil
}

// InspectModel queries /api/show for the configured model and returns its
// capabilities and known context length limits.
func (c *Client) InspectModel(ctx context.Context) (llm.ModelInfo, error) {
	resp, err := c.api.Show(ctx, &ollamaapi.ShowRequest{Model: c.model})
	if err != nil {
		showErr := fmt.Errorf("ollama: show model %q: %w", c.model, err)
		if isModelNotFound(err) {
			return llm.ModelInfo{}, errwrap.WithSentinel(ErrModelNotFound, showErr)
		}
		return llm.ModelInfo{}, showErr
	}
	caps := make([]string, len(resp.Capabilities))
	for i, cap := range resp.Capabilities {
		caps[i] = string(cap)
	}
	toolSupport := llm.ToolSupportNo
	if slices.Contains(caps, string(ollamamodel.CapabilityTools)) {
		toolSupport = llm.ToolSupportYes
	}
	return llm.ModelInfo{
		Capabilities:         caps,
		ToolSupport:          toolSupport,
		ServingContextLength: resp.ServingContextLength,
		ModelContextLength:   extractContextLength(resp.ModelInfo),
	}, nil
}

// extractContextLength finds the largest positive context_length value in
// Ollama's model_info metadata map (keys such as "qwen3.context_length").
func extractContextLength(modelInfo map[string]any) int {
	maxCtx := 0
	for k, v := range modelInfo {
		if k != "context_length" && !strings.HasSuffix(k, ".context_length") {
			continue
		}
		if n := toPositiveInt(v); n > maxCtx {
			maxCtx = n
		}
	}
	return maxCtx
}

func toPositiveInt(v any) int {
	switch n := v.(type) {
	case int:
		if n > 0 {
			return n
		}
	case int64:
		if n > 0 {
			return int(n)
		}
	case float64:
		if n > 0 {
			return int(n)
		}
	case json.Number:
		if i, err := n.Int64(); err == nil && i > 0 {
			return int(i)
		}
	}
	return 0
}

// CheckToolCapability verifies the model supports tool calling.
func (c *Client) CheckToolCapability(ctx context.Context) error {
	resp, err := c.api.Show(ctx, &ollamaapi.ShowRequest{Model: c.model})
	if err != nil {
		showErr := fmt.Errorf("ollama: show model %q: %w", c.model, err)
		if isModelNotFound(err) {
			return errwrap.WithSentinel(ErrModelNotFound, showErr)
		}
		return showErr
	}
	for _, cap := range resp.Capabilities {
		if cap == ollamamodel.CapabilityTools {
			return nil
		}
	}
	return &errNoToolSupport{model: c.model, caps: resp.Capabilities}
}

// Chat sends a streaming chat request and returns the assembled message + usage.
// It strips thinking content from the returned message for tool-driven turns
// (isFinalTurn=false) unless EnableThinkingAllTurns is set. Tool schemas built
// from reg are cached per registry and invalidated when reg.Len() changes;
// mutating an already-registered tool in place is unsupported, and concurrent
// calls to reg.Register require external synchronization.
func (c *Client) Chat(ctx context.Context, msgs []llm.Message, reg *tools.Registry, isFinalTurn bool) (llm.TurnResult, error) {
	return c.ChatWithOptions(ctx, msgs, reg, isFinalTurn, llm.ChatOptions{})
}

// ChatWithOptions sends a chat request and returns the assembled message + usage.
// When opts.OnToolCall is set, each complete tool call is dispatched from the
// streaming callback before Chat returns. On stream parse failures the client
// retries once with a non-streaming request only when OnToolCall is nil, so
// partially dispatched tools are never executed twice. Tool schemas built from
// reg are cached per registry and invalidated when reg.Len() changes; mutating
// an already-registered tool in place is unsupported, and concurrent calls to
// reg.Register require external synchronization.
func (c *Client) ChatWithOptions(
	ctx context.Context,
	msgs []llm.Message,
	reg *tools.Registry,
	isFinalTurn bool,
	opts llm.ChatOptions,
) (llm.TurnResult, error) {
	result, err := c.chatStream(ctx, msgs, reg, isFinalTurn, opts)
	// Avoid re-executing tools that were already dispatched before a stream error.
	if err != nil && opts.OnToolCall == nil && shouldNonStreamFallback(err) {
		result, err = c.chatNonStream(ctx, msgs, reg, isFinalTurn, opts)
	}
	return result, err
}

func (c *Client) buildChatRequest(msgs []llm.Message, reg *tools.Registry, isFinalTurn bool, stream bool) *ollamaapi.ChatRequest {
	req := &ollamaapi.ChatRequest{
		Model:    c.model,
		Messages: toOllamaMessages(msgs),
		Tools:    c.getTools(reg),
		Stream:   boolPtr(stream),
	}

	thinkingOn := isFinalTurn || c.opts.EnableThinkingAllTurns
	if !thinkingOn {
		req.Think = &ollamaapi.ThinkValue{Value: false}
	}

	opts := map[string]any{}
	if c.opts.NumCtx > 0 {
		opts["num_ctx"] = c.opts.NumCtx
	}
	if c.opts.NumPredict > 0 {
		opts["num_predict"] = c.opts.NumPredict
	}
	if c.opts.Temperature != nil {
		opts["temperature"] = *c.opts.Temperature
	}
	if c.opts.TopK != nil {
		opts["top_k"] = *c.opts.TopK
	}
	if c.opts.TopP != nil {
		opts["top_p"] = *c.opts.TopP
	}
	if c.opts.RepeatPenalty != nil {
		opts["repeat_penalty"] = *c.opts.RepeatPenalty
	}
	if c.opts.Seed > 0 {
		opts["seed"] = c.opts.Seed
	}
	if len(opts) > 0 {
		req.Options = opts
	}
	return req
}

func (c *Client) chatStream(
	ctx context.Context,
	msgs []llm.Message,
	reg *tools.Registry,
	isFinalTurn bool,
	opts llm.ChatOptions,
) (llm.TurnResult, error) {
	thinkingOn := isFinalTurn || c.opts.EnableThinkingAllTurns
	req := c.buildChatRequest(msgs, reg, isFinalTurn, true)

	streamCtx, streamCancel := context.WithCancel(ctx)
	defer streamCancel()

	var dispatch *asyncToolDispatch
	if opts.OnToolCall != nil {
		dispatch = newAsyncToolDispatch(streamCtx, opts.OnToolCall)
		defer dispatch.abort()
	}

	var assembled ollamaapi.Message
	var content strings.Builder
	var usage llm.TokenUsage
	var onComplete func(ollamaapi.ToolCall) error
	if dispatch != nil {
		onComplete = func(tc ollamaapi.ToolCall) error {
			return dispatch.onComplete(fromOllamaToolCall(tc))
		}
	}
	accumulator := newToolCallAccumulator(onComplete)

	err := c.api.Chat(streamCtx, req, func(r ollamaapi.ChatResponse) error {
		if opts.OnStreamChunk != nil && streamChunkCountsTowardHook(r) {
			if err := opts.OnStreamChunk(); err != nil {
				return err
			}
		}

		if r.Message.Role != "" {
			assembled.Role = r.Message.Role
		}
		content.WriteString(r.Message.Content)

		if len(r.Message.ToolCalls) > 0 {
			if err := accumulator.ingest(r.Message.ToolCalls, r.Done); err != nil {
				streamCancel()
				return err
			}
		} else if r.Done {
			if err := accumulator.ingest(nil, true); err != nil {
				streamCancel()
				return err
			}
		}

		if r.Done {
			usage.PromptEvalCount = r.PromptEvalCount
			usage.EvalCount = r.EvalCount
			assembled.ToolCalls = accumulator.assembled()
		}
		return nil
	})
	if err != nil {
		if dispatch != nil {
			dispatch.abort()
			if waitErr := dispatch.wait(); waitErr != nil {
				return llm.TurnResult{}, fmt.Errorf("ollama: tool dispatch: %w", waitErr)
			}
		}
		return llm.TurnResult{}, fmt.Errorf("ollama: chat: %w", err)
	}

	if dispatch != nil {
		if waitErr := dispatch.wait(); waitErr != nil {
			return llm.TurnResult{}, fmt.Errorf("ollama: tool dispatch: %w", waitErr)
		}
	}

	assembled.Content = content.String()
	out := fromOllamaMessage(assembled)
	if !thinkingOn {
		out = llm.StripThinking(out)
	}

	return llm.TurnResult{Message: out, Usage: usage}, nil
}

func (c *Client) chatNonStream(
	ctx context.Context,
	msgs []llm.Message,
	reg *tools.Registry,
	isFinalTurn bool,
	opts llm.ChatOptions,
) (llm.TurnResult, error) {
	thinkingOn := isFinalTurn || c.opts.EnableThinkingAllTurns
	req := c.buildChatRequest(msgs, reg, isFinalTurn, false)

	var dispatch *asyncToolDispatch
	if opts.OnToolCall != nil {
		dispatch = newAsyncToolDispatch(ctx, opts.OnToolCall)
		defer func() { _ = dispatch.shutdown() }()
	}

	var assembled ollamaapi.Message
	var usage llm.TokenUsage
	var content strings.Builder

	err := c.api.Chat(ctx, req, func(r ollamaapi.ChatResponse) error {
		if r.Message.Role != "" {
			assembled.Role = r.Message.Role
		}
		content.WriteString(r.Message.Content)
		assembled.ToolCalls = append(assembled.ToolCalls, r.Message.ToolCalls...)
		if r.Done {
			usage.PromptEvalCount = r.PromptEvalCount
			usage.EvalCount = r.EvalCount
		}
		return nil
	})
	if err != nil {
		return llm.TurnResult{}, fmt.Errorf("ollama: chat (non-streaming): %w", err)
	}

	assembled.Content = content.String()

	if dispatch != nil && len(assembled.ToolCalls) > 0 {
		onComplete := func(tc ollamaapi.ToolCall) error {
			return dispatch.onComplete(fromOllamaToolCall(tc))
		}
		accumulator := newToolCallAccumulator(onComplete)
		if err := accumulator.ingest(assembled.ToolCalls, true); err != nil {
			return llm.TurnResult{}, fmt.Errorf("ollama: tool dispatch: %w", err)
		}
		if waitErr := dispatch.wait(); waitErr != nil {
			return llm.TurnResult{}, fmt.Errorf("ollama: tool dispatch: %w", waitErr)
		}
		assembled.ToolCalls = accumulator.assembled()
	}

	out := fromOllamaMessage(assembled)
	if !thinkingOn {
		out = llm.StripThinking(out)
	}

	return llm.TurnResult{Message: out, Usage: usage}, nil
}

func toOllamaMessages(msgs []llm.Message) []ollamaapi.Message {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]ollamaapi.Message, len(msgs))
	for i, m := range msgs {
		om := ollamaapi.Message{
			Role:       m.Role,
			Content:    m.Content,
			ToolCallID: m.ToolCallID,
			ToolName:   m.ToolName,
		}
		if len(m.ToolCalls) > 0 {
			om.ToolCalls = make([]ollamaapi.ToolCall, len(m.ToolCalls))
			for j, tc := range m.ToolCalls {
				args := ollamaapi.NewToolCallFunctionArguments()
				if len(tc.Arguments) > 0 {
					_ = json.Unmarshal(tc.Arguments, &args)
				}
				om.ToolCalls[j] = ollamaapi.ToolCall{
					ID: tc.ID,
					Function: ollamaapi.ToolCallFunction{
						Index:     tc.Index,
						Name:      tc.Name,
						Arguments: args,
					},
				}
			}
		}
		out[i] = om
	}
	return out
}

func fromOllamaMessage(msg ollamaapi.Message) llm.Message {
	out := llm.Message{
		Role:       msg.Role,
		Content:    msg.Content,
		ToolCallID: msg.ToolCallID,
		ToolName:   msg.ToolName,
	}
	if len(msg.ToolCalls) > 0 {
		out.ToolCalls = make([]llm.ToolCall, len(msg.ToolCalls))
		for i, tc := range msg.ToolCalls {
			out.ToolCalls[i] = fromOllamaToolCall(tc)
		}
	}
	return out
}

func fromOllamaToolCall(tc ollamaapi.ToolCall) llm.ToolCall {
	raw, _ := json.Marshal(tc.Function.Arguments)
	return llm.ToolCall{
		ID:        tc.ID,
		Index:     tc.Function.Index,
		Name:      tc.Function.Name,
		Arguments: llm.NormalizeToolArguments(raw),
	}
}

// getTools retrieves the memoized tools slice for the given registry.
func (c *Client) getTools(reg *tools.Registry) ollamaapi.Tools {
	return c.toolCache.Get(reg)
}

func buildOllamaTools(schemas []llm.ToolSchema) ollamaapi.Tools {
	if len(schemas) == 0 {
		return nil
	}
	out := make(ollamaapi.Tools, 0, len(schemas))
	for _, s := range schemas {
		var params ollamaapi.ToolFunctionParameters
		if len(s.Parameters) > 0 {
			_ = json.Unmarshal(s.Parameters, &params)
		}
		out = append(out, ollamaapi.Tool{
			Type: "function",
			Function: ollamaapi.ToolFunction{
				Name:        s.Name,
				Description: s.Description,
				Parameters:  params,
			},
		})
	}
	return out
}

func buildTools(reg *tools.Registry) ollamaapi.Tools {
	if reg == nil {
		return nil
	}
	return buildOllamaTools(llm.BuildToolSchemas(reg))
}

// streamChunkCountsTowardHook reports whether a stream chunk should invoke
// OnStreamChunk. Empty terminal done markers are excluded so consumers can
// distinguish single-chunk tool turns from multi-chunk streams.
func streamChunkCountsTowardHook(r ollamaapi.ChatResponse) bool {
	if len(r.Message.ToolCalls) > 0 || r.Message.Content != "" {
		return true
	}
	return !r.Done
}

func boolPtr(b bool) *bool { return &b }
