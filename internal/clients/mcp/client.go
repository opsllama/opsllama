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

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/opsllama/opsllama/internal/build"
	"github.com/opsllama/opsllama/internal/httpproxy"
)

const connectTimeout = 15 * time.Second

var nonToolIdentRE = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// ToolDescriptor describes one tool discovered from an MCP server.
type ToolDescriptor struct {
	Server         string
	RemoteName     string
	RegisteredName string
	Description    string
	InputSchema    json.RawMessage
	Mutating       bool
	AllowMutating  bool
}

// Manager holds active MCP server sessions and discovered tools for one run.
type Manager struct {
	mu       sync.RWMutex
	sessions map[string]*mcpsdk.ClientSession
	tools    []ToolDescriptor
}

// Connect establishes sessions with all configured MCP servers and discovers
// their tools. If any server fails to connect, already-opened sessions are
// closed before returning the error.
func Connect(
	ctx context.Context,
	servers []ServerConfig,
	proxyURL string,
	logger *slog.Logger,
) (*Manager, error) {
	mgr := &Manager{
		sessions: make(map[string]*mcpsdk.ClientSession, len(servers)),
	}
	client := mcpsdk.NewClient(&mcpsdk.Implementation{
		Name:    "opsllama",
		Version: build.Version,
	}, nil)

	seenNames := make(map[string]struct{})
	for _, srv := range servers {
		connectCtx, cancel := context.WithTimeout(ctx, connectTimeout)
		session, err := connectServer(connectCtx, client, srv, proxyURL)
		if err != nil {
			cancel()
			_ = mgr.Close()
			return nil, fmt.Errorf("mcp connect %q: %w", srv.Name, err)
		}
		mgr.sessions[srv.Name] = session

		listRes, err := session.ListTools(connectCtx, nil)
		cancel()
		if err != nil {
			_ = mgr.Close()
			return nil, fmt.Errorf("mcp list tools %q: %w", srv.Name, err)
		}

		for _, t := range listRes.Tools {
			desc, ok := buildDescriptor(srv, t, seenNames)
			if !ok {
				continue
			}
			mgr.tools = append(mgr.tools, desc)
		}
		if logger != nil {
			logger.Info("mcp server connected", "server", srv.Name, "tools", len(listRes.Tools))
		}
	}
	return mgr, nil
}

func connectServer(
	ctx context.Context,
	client *mcpsdk.Client,
	srv ServerConfig,
	proxyURL string,
) (*mcpsdk.ClientSession, error) {
	if srv.URL != "" {
		httpClient, err := buildHTTPClient(proxyURL, srv.Headers)
		if err != nil {
			return nil, err
		}
		transport := &mcpsdk.StreamableClientTransport{
			Endpoint:   srv.URL,
			HTTPClient: httpClient,
		}
		return client.Connect(ctx, transport, nil)
	}

	cmd := exec.Command(srv.Command, srv.Args...) //nolint:gosec // G204: operator-configured MCP stdio command from --mcp-config
	if len(srv.Env) > 0 {
		env := os.Environ()
		for k, v := range srv.Env {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
	}
	transport := &mcpsdk.CommandTransport{Command: cmd}
	return client.Connect(ctx, transport, nil)
}

func buildHTTPClient(proxyURL string, headers map[string]string) (*http.Client, error) {
	var base *http.Client
	if strings.TrimSpace(proxyURL) != "" {
		c, err := httpproxy.NewClient(proxyURL)
		if err != nil {
			return nil, fmt.Errorf("proxy client: %w", err)
		}
		base = c
	} else {
		base = &http.Client{}
	}
	if len(headers) == 0 {
		return base, nil
	}
	rt := base.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	copied := make(map[string]string, len(headers))
	for k, v := range headers {
		copied[k] = v
	}
	base.Transport = &headerTransport{base: rt, headers: copied}
	return base, nil
}

type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cloned := req.Clone(req.Context())
	for k, v := range h.headers {
		cloned.Header.Set(k, v)
	}
	return h.base.RoundTrip(cloned)
}

func buildDescriptor(srv ServerConfig, t *mcpsdk.Tool, seen map[string]struct{}) (ToolDescriptor, bool) {
	if t == nil || strings.TrimSpace(t.Name) == "" {
		return ToolDescriptor{}, false
	}
	safeTool := strings.Trim(nonToolIdentRE.ReplaceAllString(t.Name, "_"), "_")
	if safeTool == "" {
		return ToolDescriptor{}, false
	}
	regName := "mcp_" + srv.Name + "_" + safeTool
	if _, dup := seen[regName]; dup {
		return ToolDescriptor{}, false
	}
	seen[regName] = struct{}{}

	schemaRaw := json.RawMessage(`{"type":"object","properties":{}}`)
	if t.InputSchema != nil {
		if marshaled, err := json.Marshal(t.InputSchema); err == nil && json.Valid(marshaled) {
			schemaRaw = marshaled
		}
	}

	// Only a tool that explicitly declares readOnlyHint=true counts as read-only.
	// MCP's defaults for an unannotated tool are readOnlyHint=false and
	// destructiveHint=true, and a non-destructive write (destructiveHint=false)
	// still changes state, so both need --mcp-allow-mutating or allowMutating.
	mutating := t.Annotations == nil || !t.Annotations.ReadOnlyHint

	return ToolDescriptor{
		Server:         srv.Name,
		RemoteName:     t.Name,
		RegisteredName: regName,
		Description:    t.Description,
		InputSchema:    schemaRaw,
		Mutating:       mutating,
		AllowMutating:  srv.AllowMutating,
	}, true
}

// Tools returns a copy of all discovered tool descriptors.
func (m *Manager) Tools() []ToolDescriptor {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ToolDescriptor, len(m.tools))
	copy(out, m.tools)
	return out
}

// CallTool invokes a tool on the named MCP server and returns extracted text
// output, whether the server reported isError=true, and any transport error.
func (m *Manager) CallTool(ctx context.Context, server, tool string, args map[string]any) (string, bool, error) {
	if m == nil {
		return "", false, errors.New("mcp manager is nil")
	}
	m.mu.RLock()
	sess, ok := m.sessions[server]
	m.mu.RUnlock()
	if !ok || sess == nil {
		return "", false, fmt.Errorf("mcp server %q not connected", server)
	}

	res, err := sess.CallTool(ctx, &mcpsdk.CallToolParams{
		Name:      tool,
		Arguments: args,
	})
	if err != nil {
		return "", false, err
	}
	if res == nil {
		return "", false, nil
	}
	return extractContent(res), res.IsError, nil
}

func extractContent(res *mcpsdk.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		switch v := c.(type) {
		case *mcpsdk.TextContent:
			if v != nil && v.Text != "" {
				parts = append(parts, v.Text)
			}
		default:
			if b, err := json.Marshal(v); err == nil && len(b) > 0 {
				parts = append(parts, string(b))
			}
		}
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			parts = append(parts, string(b))
		}
	}
	return strings.Join(parts, "\n")
}

// Close closes every open MCP client session.
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var errs []error
	for name, sess := range m.sessions {
		if sess != nil {
			if err := sess.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close mcp %q: %w", name, err))
			}
		}
	}
	m.sessions = nil
	return errors.Join(errs...)
}
