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

package mcp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	mcpclient "github.com/opsllama/opsllama/internal/clients/mcp"
)

type echoIn struct {
	Message string `json:"message" jsonschema:"Message to echo"`
}

type echoOut struct {
	Reply string `json:"reply"`
}

func newTestMCPServer() *mcpsdk.Server {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{
		Name:    "test-mcp",
		Version: "1.0.0",
	}, nil)

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "ping_echo",
		Description: "Echo a message back",
		Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcpsdk.CallToolRequest, in echoIn) (*mcpsdk.CallToolResult, echoOut, error) {
		return &mcpsdk.CallToolResult{
			Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "echo:" + in.Message}},
		}, echoOut{Reply: "echo:" + in.Message}, nil
	})

	destructive := true
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "delete_widget",
		Description: "Destructive test tool",
		Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &destructive},
	}, func(_ context.Context, _ *mcpsdk.CallToolRequest, in echoIn) (*mcpsdk.CallToolResult, echoOut, error) {
		return nil, echoOut{Reply: "deleted:" + in.Message}, nil
	})

	// No annotations: MCP defaults treat it as possibly writing and destructive.
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "create_note",
		Description: "Unannotated test tool",
	}, func(_ context.Context, _ *mcpsdk.CallToolRequest, in echoIn) (*mcpsdk.CallToolResult, echoOut, error) {
		return nil, echoOut{Reply: "created:" + in.Message}, nil
	})

	// Additive write: not read-only, explicitly not destructive.
	notDestructive := false
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        "append_log",
		Description: "Non-destructive write test tool",
		Annotations: &mcpsdk.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &notDestructive},
	}, func(_ context.Context, _ *mcpsdk.CallToolRequest, in echoIn) (*mcpsdk.CallToolResult, echoOut, error) {
		return nil, echoOut{Reply: "appended:" + in.Message}, nil
	})

	return srv
}

// TestHelperMCPStdioServer acts as an in-binary stdio MCP server when invoked
// via go test -test.run=TestHelperMCPStdioServer with OPSLLAMA_MCP_HELPER=1.
func TestHelperMCPStdioServer(t *testing.T) {
	if os.Getenv("OPSLLAMA_MCP_HELPER") != "1" {
		return
	}
	srv := newTestMCPServer()
	if err := srv.Run(context.Background(), &mcpsdk.StdioTransport{}); err != nil {
		t.Fatalf("stdio mcp server: %v", err)
	}
}

func TestLoadConfig_JSONYAMLAndValidation(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "mcp.json")
	require.NoError(t, os.WriteFile(jsonPath, []byte(`{
		"mcpServers": {
			"grafana": {"url": "http://127.0.0.1:8080/mcp", "headers": {"Authorization": "Bearer abc"}},
			"k8s-helper": {"command": "/usr/bin/env", "args": ["true"], "allowMutating": true}
		}
	}`), 0o600))

	servers, err := mcpclient.LoadConfig(jsonPath)
	require.NoError(t, err)
	require.Len(t, servers, 2)
	require.Equal(t, "grafana", servers[0].Name)
	require.Equal(t, "http://127.0.0.1:8080/mcp", servers[0].URL)
	require.Equal(t, "k8s-helper", servers[1].Name)
	require.True(t, servers[1].AllowMutating)

	yamlPath := filepath.Join(dir, "mcp.yaml")
	require.NoError(t, os.WriteFile(yamlPath, []byte("mcpServers:\n  local:\n    url: https://mcp.example.internal/mcp\n"), 0o600))
	yServers, err := mcpclient.LoadConfig(yamlPath)
	require.NoError(t, err)
	require.Len(t, yServers, 1)
	require.Equal(t, "local", yServers[0].Name)

	badPath := filepath.Join(dir, "bad.json")
	require.NoError(t, os.WriteFile(badPath, []byte(`{"mcpServers":{"bad":{"url":"http://x","command":"echo"}}}`), 0o600))
	_, err = mcpclient.LoadConfig(badPath)
	require.ErrorContains(t, err, "not both")
}

func TestLoadConfig_ExpandsEnvVarsAndErrorsOnUnset(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GRAFANA_TEST_TOKEN", "tok-abc")
	t.Setenv("STDIO_FLAG", "--read-only")

	path := filepath.Join(dir, "mcp.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"mcpServers": {
			"grafana": {
				"url": "http://127.0.0.1:8080/mcp",
				"headers": {"Authorization": "Bearer ${GRAFANA_TEST_TOKEN}", "X-Literal": "plain"}
			},
			"helper": {
				"command": "/usr/bin/env",
				"args": ["${STDIO_FLAG}", "static"],
				"env": {"TOKEN": "${GRAFANA_TEST_TOKEN}"}
			}
		}
	}`), 0o600))

	servers, err := mcpclient.LoadConfig(path)
	require.NoError(t, err)
	require.Len(t, servers, 2)
	require.Equal(t, "Bearer tok-abc", servers[0].Headers["Authorization"])
	require.Equal(t, "plain", servers[0].Headers["X-Literal"])
	require.Equal(t, []string{"--read-only", "static"}, servers[1].Args)
	require.Equal(t, "tok-abc", servers[1].Env["TOKEN"])

	missingPath := filepath.Join(dir, "missing.json")
	require.NoError(t, os.WriteFile(missingPath, []byte(`{
		"mcpServers": {
			"grafana": {
				"url": "http://127.0.0.1:8080/mcp",
				"headers": {"Authorization": "Bearer ${OPSLLAMA_DEFINITELY_UNSET_VAR}"}
			}
		}
	}`), 0o600))
	_, err = mcpclient.LoadConfig(missingPath)
	require.Error(t, err)
	require.ErrorContains(t, err, `mcp server "grafana"`)
	require.ErrorContains(t, err, "OPSLLAMA_DEFINITELY_UNSET_VAR")
}

func TestConnectAndCall_StreamableHTTP(t *testing.T) {
	var seenAuth string
	mcpSrv := newTestMCPServer()
	handler := mcpsdk.NewStreamableHTTPHandler(func(_ *http.Request) *mcpsdk.Server {
		return mcpSrv
	}, &mcpsdk.StreamableHTTPOptions{Stateless: true})

	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("X-API-Key")
		handler.ServeHTTP(w, r)
	}))
	defer httpSrv.Close()

	mgr, err := mcpclient.Connect(context.Background(), []mcpclient.ServerConfig{
		{
			Name:    "demo",
			URL:     httpSrv.URL,
			Headers: map[string]string{"X-API-Key": "secret-123"},
		},
	}, "", nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, mgr.Close()) }()

	descs := mgr.Tools()
	require.Len(t, descs, 4)

	// Only the explicitly read-only tool is non-mutating; unannotated and
	// non-destructive write tools must still require opt-in.
	mutating := map[string]bool{}
	for _, d := range descs {
		mutating[d.RegisteredName] = d.Mutating
	}
	require.Equal(t, map[string]bool{
		"mcp_demo_ping_echo":     false,
		"mcp_demo_delete_widget": true,
		"mcp_demo_create_note":   true,
		"mcp_demo_append_log":    true,
	}, mutating)

	out, isErr, err := mgr.CallTool(context.Background(), "demo", "ping_echo", map[string]any{"message": "hello"})
	require.NoError(t, err)
	require.False(t, isErr)
	require.Equal(t, "echo:hello", out)
	require.Equal(t, "secret-123", seenAuth)
}

func TestConnectAndCall_Stdio(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)

	mgr, err := mcpclient.Connect(context.Background(), []mcpclient.ServerConfig{
		{
			Name:    "localstdio",
			Command: exe,
			Args:    []string{"-test.run=^TestHelperMCPStdioServer$"},
			Env:     map[string]string{"OPSLLAMA_MCP_HELPER": "1"},
		},
	}, "", nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, mgr.Close()) }()

	out, isErr, err := mgr.CallTool(context.Background(), "localstdio", "ping_echo", map[string]any{"message": "stdio-ok"})
	require.NoError(t, err)
	require.False(t, isErr)
	require.Equal(t, "echo:stdio-ok", out)
}
