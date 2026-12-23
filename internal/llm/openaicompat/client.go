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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/opsllama/opsllama/internal/errwrap"
	"github.com/opsllama/opsllama/internal/httpproxy"
	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/sanitize"
	"github.com/opsllama/opsllama/internal/tools"
)

const (
	maxErrorBodyBytes     = 4096
	maxNonStreamBodyBytes = 16 * 1024 * 1024
	redactedToken         = "[REDACTED]"
)

var _ llm.Client = (*Client)(nil)

// Config configures an OpenAI-compatible LLM client.
type Config struct {
	Profile    Profile
	BaseURL    string
	Model      string
	APIKey     string
	ProxyURL   string
	HTTPClient *http.Client
	Options    llm.Options
}

// Client implements llm.Client for OpenAI-compatible self-hosted servers.
type Client struct {
	profile       Profile
	baseURL       string
	model         string
	apiKey        string
	httpClient    *http.Client
	ownsTransport bool
	opts          llm.Options
	toolCache     *llm.SchemaCache[[]wireTool]
}

// New constructs a Client after validating configuration and host policy.
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.Profile.Name) == "" {
		return nil, errors.New("openaicompat: profile name must not be empty")
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return nil, errors.New("openaicompat: model must not be empty")
	}
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = cfg.Profile.DefaultHost
	}
	if err := ValidateHostPolicy(baseURL); err != nil {
		return nil, err
	}

	httpClient, ownsTransport, err := buildHTTPClient(cfg.HTTPClient, cfg.ProxyURL)
	if err != nil {
		return nil, err
	}

	return &Client{
		profile:       cfg.Profile,
		baseURL:       normalizeBaseURL(baseURL),
		model:         model,
		apiKey:        strings.TrimSpace(cfg.APIKey),
		httpClient:    httpClient,
		ownsTransport: ownsTransport,
		opts:          cfg.Options,
		toolCache:     llm.NewSchemaCache(buildOpenAITools),
	}, nil
}

func buildHTTPClient(injected *http.Client, proxyURL string) (*http.Client, bool, error) {
	if injected != nil {
		return injected, false, nil
	}
	if strings.TrimSpace(proxyURL) != "" {
		client, err := httpproxy.NewClient(proxyURL)
		if err != nil {
			return nil, false, fmt.Errorf("openaicompat: proxy client: %w", err)
		}
		return client, true, nil
	}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		return &http.Client{Transport: base.Clone()}, true, nil
	}
	return &http.Client{Transport: http.DefaultTransport}, false, nil
}

func normalizeBaseURL(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	s = strings.TrimSuffix(s, "/v1")
	return strings.TrimRight(s, "/")
}

// Backend returns the canonical lowercase backend identifier.
func (c *Client) Backend() string { return c.profile.Name }

// Model returns the configured model identifier.
func (c *Client) Model() string { return c.model }

// NumCtx returns the requested context window size in tokens.
func (c *Client) NumCtx() int { return c.opts.NumCtx }

// Close releases idle connections held exclusively by this client.
func (c *Client) Close() {
	if c == nil || c.httpClient == nil || !c.ownsTransport {
		return
	}
	c.httpClient.CloseIdleConnections()
}

func (c *Client) scrub(s string) string {
	if c.apiKey != "" {
		s = strings.ReplaceAll(s, c.apiKey, redactedToken)
	}
	return sanitize.ScrubRedact(s)
}

func (c *Client) scrubErr(err error) error {
	if err == nil {
		return nil
	}
	var statusErr *httpStatusError
	if errors.As(err, &statusErr) {
		return &httpStatusError{
			statusCode: statusErr.statusCode,
			body:       c.scrub(statusErr.body),
		}
	}
	return errors.New(c.scrub(err.Error()))
}

func (c *Client) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, c.scrubErr(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	return req, nil
}

func (c *Client) readErrorBody(r io.Reader) string {
	data, _ := io.ReadAll(io.LimitReader(r, maxErrorBodyBytes))
	return c.scrub(strings.TrimSpace(string(data)))
}

func (c *Client) doGet(ctx context.Context, path string) ([]byte, int, error) {
	req, err := c.newRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, c.scrubErr(err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, sseMaxLineSize))
	if err != nil {
		return nil, resp.StatusCode, c.scrubErr(err)
	}
	return body, resp.StatusCode, nil
}

// Ping verifies the backend server is reachable.
func (c *Client) Ping(ctx context.Context) error {
	if c.profile.Name == ProfileLlamaCpp.Name {
		_, status, err := c.doGet(ctx, "/health")
		if err != nil {
			return errwrap.WithSentinel(llm.ErrUnreachable, fmt.Errorf("%s: server unreachable: %w", c.profile.Name, err))
		}
		if status >= http.StatusOK && status < http.StatusMultipleChoices {
			return nil
		}
		if status != http.StatusNotFound {
			return errwrap.WithSentinel(llm.ErrUnreachable, fmt.Errorf("%s: /health returned HTTP %d", c.profile.Name, status))
		}
	}

	_, status, err := c.doGet(ctx, "/v1/models")
	if err != nil {
		return errwrap.WithSentinel(llm.ErrUnreachable, fmt.Errorf("%s: server unreachable: %w", c.profile.Name, err))
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return errwrap.WithSentinel(llm.ErrUnreachable, fmt.Errorf("%s: /v1/models returned HTTP %d", c.profile.Name, status))
	}
	return nil
}

// Version queries the backend server version string, falling back to "unknown"
// when the metadata endpoint is unavailable but the server is reachable.
func (c *Client) Version(ctx context.Context) (string, error) {
	if c.profile.Name == ProfileLlamaCpp.Name {
		props, ok, err := c.fetchLlamaCppProps(ctx)
		if err == nil && ok && strings.TrimSpace(props.BuildInfo) != "" {
			return strings.TrimSpace(props.BuildInfo), nil
		}
		return c.versionFallback(ctx)
	}

	body, status, err := c.doGet(ctx, "/version")
	if err == nil && status == http.StatusOK {
		var resp struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(body, &resp) == nil && strings.TrimSpace(resp.Version) != "" {
			return strings.TrimSpace(resp.Version), nil
		}
	}
	return c.versionFallback(ctx)
}

func (c *Client) versionFallback(ctx context.Context) (string, error) {
	if err := c.Ping(ctx); err != nil {
		return "", err
	}
	return "unknown", nil
}

type modelsResponse struct {
	Data []modelEntry `json:"data"`
}

type modelEntry struct {
	ID          string `json:"id"`
	MaxModelLen int    `json:"max_model_len"`
	Meta        *struct {
		NCtxTrain int `json:"n_ctx_train"`
	} `json:"meta,omitempty"`
}

type llamaPropsResponse struct {
	DefaultGenerationSettings struct {
		NCtx int `json:"n_ctx"`
	} `json:"default_generation_settings"`
	ChatTemplateCaps *struct {
		SupportsTools *bool `json:"supports_tools"`
	} `json:"chat_template_caps"`
	ModelAlias string `json:"model_alias"`
	BuildInfo  string `json:"build_info"`
}

func (c *Client) fetchModels(ctx context.Context) (modelsResponse, error) {
	body, status, err := c.doGet(ctx, "/v1/models")
	if err != nil {
		return modelsResponse{}, errwrap.WithSentinel(llm.ErrUnreachable, fmt.Errorf("%s: /v1/models failed: %w", c.profile.Name, err))
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return modelsResponse{}, errwrap.WithSentinel(llm.ErrUnreachable, fmt.Errorf("%s: /v1/models returned HTTP %d", c.profile.Name, status))
	}
	var out modelsResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return modelsResponse{}, fmt.Errorf("%s: decode /v1/models: %w", c.profile.Name, c.scrubErr(err))
	}
	return out, nil
}

func (c *Client) fetchLlamaCppProps(ctx context.Context) (llamaPropsResponse, bool, error) {
	body, status, err := c.doGet(ctx, "/props")
	if err != nil {
		return llamaPropsResponse{}, false, err
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		return llamaPropsResponse{}, false, nil
	}
	if status != http.StatusOK {
		return llamaPropsResponse{}, false, fmt.Errorf("%s: /props returned HTTP %d", c.profile.Name, status)
	}
	var props llamaPropsResponse
	if err := json.Unmarshal(body, &props); err != nil {
		return llamaPropsResponse{}, false, fmt.Errorf("%s: decode /props: %w", c.profile.Name, c.scrubErr(err))
	}
	return props, true, nil
}

// InspectModel returns non-generative metadata about the configured model.
func (c *Client) InspectModel(ctx context.Context) (llm.ModelInfo, error) {
	if c.profile.Name == ProfileLlamaCpp.Name {
		return c.inspectLlamaCppModel(ctx)
	}
	return c.inspectVLLMModel(ctx)
}

func (c *Client) inspectVLLMModel(ctx context.Context) (llm.ModelInfo, error) {
	models, err := c.fetchModels(ctx)
	if err != nil {
		return llm.ModelInfo{}, err
	}
	entry, found := findModel(models.Data, c.model)
	if !found {
		return llm.ModelInfo{}, errwrap.WithSentinel(
			llm.ErrModelNotFound,
			fmt.Errorf("%s: model %q not found in /v1/models", c.profile.Name, c.model),
		)
	}
	return llm.ModelInfo{
		ToolSupport:          llm.ToolSupportUnknown,
		ServingContextLength: entry.MaxModelLen,
	}, nil
}

func (c *Client) inspectLlamaCppModel(ctx context.Context) (llm.ModelInfo, error) {
	info := llm.ModelInfo{ToolSupport: llm.ToolSupportUnknown}
	props, hasProps, propsErr := c.fetchLlamaCppProps(ctx)
	if propsErr == nil && hasProps {
		info.ServingContextLength = props.DefaultGenerationSettings.NCtx
		info.ToolSupport = parseLlamaCppToolSupport(props)
	}

	models, err := c.fetchModels(ctx)
	if err != nil {
		if hasProps {
			return info, nil
		}
		return llm.ModelInfo{}, err
	}
	if len(models.Data) > 0 {
		entry, found := findModel(models.Data, c.model)
		if !found {
			return llm.ModelInfo{}, errwrap.WithSentinel(
				llm.ErrModelNotFound,
				fmt.Errorf("%s: model %q not found in /v1/models", c.profile.Name, c.model),
			)
		}
		if entry.Meta != nil && entry.Meta.NCtxTrain > 0 {
			info.ModelContextLength = entry.Meta.NCtxTrain
		}
	}
	return info, nil
}

func parseLlamaCppToolSupport(props llamaPropsResponse) llm.ToolSupport {
	if props.ChatTemplateCaps == nil || props.ChatTemplateCaps.SupportsTools == nil {
		return llm.ToolSupportUnknown
	}
	if *props.ChatTemplateCaps.SupportsTools {
		return llm.ToolSupportYes
	}
	return llm.ToolSupportNo
}

func findModel(data []modelEntry, id string) (modelEntry, bool) {
	for _, entry := range data {
		if entry.ID == id {
			return entry, true
		}
	}
	return modelEntry{}, false
}

// CheckToolCapability verifies the configured model supports tool calling.
func (c *Client) CheckToolCapability(ctx context.Context) error {
	info, err := c.InspectModel(ctx)
	if err != nil {
		return err
	}
	if info.ToolSupport == llm.ToolSupportNo {
		return errwrap.WithSentinel(
			llm.ErrNoToolSupport,
			fmt.Errorf("%s: model %q does not support tool calling (%s)", c.profile.Name, c.model, c.profile.ToolSupportHint),
		)
	}
	return nil
}

type chatRequest struct {
	Model              string         `json:"model"`
	Messages           []wireMessage  `json:"messages"`
	Tools              []wireTool     `json:"tools,omitempty"`
	Stream             bool           `json:"stream"`
	StreamOptions      *streamOptions `json:"stream_options,omitempty"`
	MaxTokens          *int           `json:"max_tokens,omitempty"`
	Temperature        *float64       `json:"temperature,omitempty"`
	TopP               *float64       `json:"top_p,omitempty"`
	TopK               *int           `json:"top_k,omitempty"`
	RepeatPenalty      *float64       `json:"repeat_penalty,omitempty"`
	Seed               *int           `json:"seed,omitempty"`
	ChatTemplateKwargs map[string]any `json:"chat_template_kwargs,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    *string        `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	Name       string         `json:"name,omitempty"`
}

type wireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireToolCallFunc `json:"function"`
}

type wireToolCallFunc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireTool struct {
	Type     string           `json:"type"`
	Function wireToolFunction `json:"function"`
}

type wireToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Role      string         `json:"role"`
			Content   string         `json:"content"`
			ToolCalls []wireToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage *wireUsage `json:"usage,omitempty"`
}

func buildOpenAITools(schemas []llm.ToolSchema) []wireTool {
	if len(schemas) == 0 {
		return nil
	}
	out := make([]wireTool, 0, len(schemas))
	for _, s := range schemas {
		out = append(out, wireTool{
			Type: "function",
			Function: wireToolFunction{
				Name:        s.Name,
				Description: s.Description,
				Parameters:  s.Parameters,
			},
		})
	}
	return out
}

func toWireMessages(msgs []llm.Message) []wireMessage {
	out := make([]wireMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, toWireMessage(m))
	}
	return out
}

func toWireMessage(m llm.Message) wireMessage {
	wm := wireMessage{Role: m.Role}
	switch m.Role {
	case "assistant":
		if m.Content != "" || len(m.ToolCalls) == 0 {
			content := m.Content
			wm.Content = &content
		}
		for _, tc := range m.ToolCalls {
			wm.ToolCalls = append(wm.ToolCalls, wireToolCall{
				ID:   tc.ID,
				Type: "function",
				Function: wireToolCallFunc{
					Name:      tc.Name,
					Arguments: string(llm.NormalizeToolArguments(tc.Arguments)),
				},
			})
		}
	case "tool":
		content := m.Content
		wm.Content = &content
		wm.ToolCallID = m.ToolCallID
		wm.Name = m.ToolName
	default:
		content := m.Content
		wm.Content = &content
	}
	return wm
}

func (c *Client) buildChatRequest(msgs []llm.Message, reg *tools.Registry, thinkingOn, stream bool) chatRequest {
	req := chatRequest{
		Model:    c.model,
		Messages: toWireMessages(msgs),
		Tools:    c.toolCache.Get(reg),
		Stream:   stream,
	}
	if stream {
		req.StreamOptions = &streamOptions{IncludeUsage: true}
	}
	if !thinkingOn && c.profile.ThinkMode == ThinkModeChatTemplateKwargs {
		req.ChatTemplateKwargs = map[string]any{"enable_thinking": false}
	}
	c.applySamplingOptions(&req)
	return req
}

func (c *Client) applySamplingOptions(req *chatRequest) {
	if c.opts.NumPredict > 0 {
		v := c.opts.NumPredict
		req.MaxTokens = &v
	}
	if c.opts.Temperature != nil {
		req.Temperature = c.opts.Temperature
	}
	if c.opts.TopP != nil {
		req.TopP = c.opts.TopP
	}
	if c.profile.SupportsTopK && c.opts.TopK != nil && *c.opts.TopK > 0 {
		req.TopK = c.opts.TopK
	}
	if c.profile.SupportsRepeatPenalty && c.opts.RepeatPenalty != nil && *c.opts.RepeatPenalty > 0 {
		req.RepeatPenalty = c.opts.RepeatPenalty
	}
	if c.opts.Seed != 0 {
		v := c.opts.Seed
		req.Seed = &v
	}
}

// Chat sends a chat request with default ChatOptions.
func (c *Client) Chat(ctx context.Context, msgs []llm.Message, reg *tools.Registry, isFinalTurn bool) (llm.TurnResult, error) {
	return c.ChatWithOptions(ctx, msgs, reg, isFinalTurn, llm.ChatOptions{})
}

// ChatWithOptions sends a chat request using SSE streaming, falling back to
// non-streaming only when opts.OnToolCall is nil and the error is retryable.
func (c *Client) ChatWithOptions(
	ctx context.Context,
	msgs []llm.Message,
	reg *tools.Registry,
	isFinalTurn bool,
	opts llm.ChatOptions,
) (llm.TurnResult, error) {
	thinkingOn := isFinalTurn || c.opts.EnableThinkingAllTurns
	res, err := c.chatStream(ctx, msgs, reg, thinkingOn, opts)
	if err == nil {
		return res, nil
	}
	if opts.OnToolCall == nil && shouldNonStreamFallback(err) {
		return c.chatNonStream(ctx, msgs, reg, thinkingOn)
	}
	return llm.TurnResult{}, c.scrubErr(err)
}

func (c *Client) postChat(ctx context.Context, payload chatRequest) (*http.Response, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, c.scrubErr(err)
	}
	req, err := c.newRequest(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, c.scrubErr(err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		errBody := c.readErrorBody(resp.Body)
		_ = resp.Body.Close()
		return nil, &httpStatusError{statusCode: resp.StatusCode, body: errBody}
	}
	return resp, nil
}

func (c *Client) chatStream(
	ctx context.Context,
	msgs []llm.Message,
	reg *tools.Registry,
	thinkingOn bool,
	opts llm.ChatOptions,
) (llm.TurnResult, error) {
	payload := c.buildChatRequest(msgs, reg, thinkingOn, true)
	resp, err := c.postChat(ctx, payload)
	if err != nil {
		return llm.TurnResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	return consumeSSEStream(ctx, resp.Body, thinkingOn, opts)
}

func (c *Client) chatNonStream(
	ctx context.Context,
	msgs []llm.Message,
	reg *tools.Registry,
	thinkingOn bool,
) (llm.TurnResult, error) {
	payload := c.buildChatRequest(msgs, reg, thinkingOn, false)
	resp, err := c.postChat(ctx, payload)
	if err != nil {
		return llm.TurnResult{}, c.scrubErr(err)
	}
	defer func() { _ = resp.Body.Close() }()

	var parsed chatResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxNonStreamBodyBytes)).Decode(&parsed); err != nil {
		return llm.TurnResult{}, fmt.Errorf("openaicompat: decode chat response: %w", c.scrubErr(err))
	}
	res, err := mapChatResponse(parsed, thinkingOn)
	if err != nil {
		return llm.TurnResult{}, c.scrubErr(err)
	}
	return res, nil
}

func mapChatResponse(parsed chatResponse, thinkingOn bool) (llm.TurnResult, error) {
	if len(parsed.Choices) == 0 {
		return llm.TurnResult{}, errors.New("openaicompat: empty choices in chat response")
	}
	m := parsed.Choices[0].Message
	role := m.Role
	if role == "" {
		role = "assistant"
	}
	calls, err := mapWireToolCalls(m.ToolCalls)
	if err != nil {
		return llm.TurnResult{}, err
	}
	msg := llm.Message{Role: role, Content: m.Content, ToolCalls: calls}
	if !thinkingOn {
		msg = llm.StripThinking(msg)
	}
	var usage llm.TokenUsage
	if parsed.Usage != nil {
		usage.PromptEvalCount = parsed.Usage.PromptTokens
		usage.EvalCount = parsed.Usage.CompletionTokens
	}
	return llm.TurnResult{Message: msg, Usage: usage}, nil
}

func mapWireToolCalls(wireCalls []wireToolCall) ([]llm.ToolCall, error) {
	if len(wireCalls) == 0 {
		return nil, nil
	}
	out := make([]llm.ToolCall, 0, len(wireCalls))
	for i, tc := range wireCalls {
		name := strings.TrimSpace(tc.Function.Name)
		if name == "" {
			return nil, fmt.Errorf("openaicompat: tool call at index %d has missing function name", i)
		}
		args := normalizedArgs(tc.Function.Arguments)
		if !json.Valid(args) {
			return nil, fmt.Errorf("openaicompat: tool call %q (index %d) has invalid JSON arguments", name, i)
		}
		out = append(out, llm.ToolCall{
			ID:        normalizedCallID(tc.ID, i),
			Index:     i,
			Name:      name,
			Arguments: args,
		})
	}
	return out, nil
}
