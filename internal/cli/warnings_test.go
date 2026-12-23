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

package cli

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWarnSensitiveFlags(t *testing.T) {
	tests := []struct {
		name      string
		setFlags  []string
		wantWarns []string
	}{
		{
			name:      "no sensitive flags set",
			setFlags:  []string{"--model", "custom-model"},
			wantWarns: nil,
		},
		{
			name:      "sensitive flag set but empty",
			setFlags:  []string{"--datadog-headers", ""},
			wantWarns: nil,
		},
		{
			name:      "prometheus-headers set",
			setFlags:  []string{"--prometheus-headers", "Authorization=Bearer tok"},
			wantWarns: []string{"prometheus-headers"},
		},
		{
			name:      "datadog-headers set",
			setFlags:  []string{"--datadog-headers", "DD-API-KEY=xxx"},
			wantWarns: []string{"datadog-headers"},
		},
		{
			name:      "multiple sensitive flags set",
			setFlags:  []string{"--newrelic-headers", "API-Key=yyy", "--otel-headers", "x-api-key=zzz"},
			wantWarns: []string{"newrelic-headers", "otel-headers"},
		},
		{
			name:      "ollama-host without userinfo",
			setFlags:  []string{"--ollama-host", "http://localhost:11434"},
			wantWarns: nil,
		},
		{
			name:      "ollama-host with embedded userinfo",
			setFlags:  []string{"--ollama-host", "http://user:token@ollama.local:11434"},
			wantWarns: []string{"ollama-host"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := newTestCmd(t, tt.setFlags...)

			var buf bytes.Buffer
			handler := slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})
			logger := slog.New(handler)

			warnSensitiveFlags(cmd, logger)

			output := buf.String()
			if len(tt.wantWarns) == 0 {
				require.Empty(t, output)
			} else {
				for _, flag := range tt.wantWarns {
					require.Contains(t, output, flag)
					require.Contains(t, output, "sensitive flag passed directly on CLI")
				}
			}
		})
	}
}

func TestWarnIfExternalOllamaHost(t *testing.T) {
	tests := []struct {
		name      string
		host      string
		wantWarn  bool
		wantCloud string
	}{
		{name: "empty uses default local", host: "", wantWarn: false},
		{name: "localhost", host: "http://localhost:11434", wantWarn: false},
		{name: "loopback ipv4", host: "http://127.0.0.1:11434", wantWarn: false},
		{name: "loopback ipv6", host: "http://[::1]:11434", wantWarn: false},
		{name: "bare localhost port", host: "localhost:11434", wantWarn: false},
		{name: "ollama cloud root", host: "https://ollama.com", wantWarn: true, wantCloud: `"cloud":true`},
		{name: "ollama cloud api subdomain", host: "https://api.ollama.com", wantWarn: true, wantCloud: `"cloud":true`},
		{name: "remote private ollama", host: "http://10.0.0.5:11434", wantWarn: true, wantCloud: `"cloud":false`},
		{name: "bare remote host port", host: "gpu-box.internal:11434", wantWarn: true, wantCloud: `"cloud":false`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
			warnIfExternalOllamaHost(tt.host, logger)
			output := buf.String()
			if !tt.wantWarn {
				require.Empty(t, output)
				return
			}
			require.Contains(t, output, "non-local Ollama host")
			require.Contains(t, output, tt.wantCloud)
		})
	}
}

func TestWarnSensitiveFlags_LLMAPIKeyAndLLMHost(t *testing.T) {
	tests := []struct {
		name      string
		setFlags  []string
		wantWarns []string
	}{
		{
			name:      "llm-api-key set",
			setFlags:  []string{"--llm-api-key", "tok-secret"},
			wantWarns: []string{"llm-api-key"},
		},
		{
			name:      "llm-host without userinfo",
			setFlags:  []string{"--llm-host", "http://localhost:8000"},
			wantWarns: nil,
		},
		{
			name:      "llm-host malformed URL skipped",
			setFlags:  []string{"--llm-host", "http://[::1]:namedport"},
			wantWarns: nil,
		},
		{
			name:      "llm-host empty skipped",
			setFlags:  []string{"--llm-host", ""},
			wantWarns: nil,
		},
		{
			name:      "llm-host with embedded userinfo",
			setFlags:  []string{"--llm-host", "http://user:pass@vllm.local:8000"},
			wantWarns: []string{"llm-host"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := newTestCmd(t, tt.setFlags...)
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))

			warnSensitiveFlags(cmd, logger)

			output := buf.String()
			if len(tt.wantWarns) == 0 {
				require.Empty(t, output)
				return
			}
			for _, flag := range tt.wantWarns {
				require.Contains(t, output, flag)
				require.Contains(t, output, "sensitive flag passed directly on CLI")
			}
		})
	}
}
