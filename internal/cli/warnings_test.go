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
			name:      "datadog-headers set",
			setFlags:  []string{"--datadog-headers", "DD-API-KEY=xxx"},
			wantWarns: []string{"datadog-headers"},
		},
		{
			name:      "multiple sensitive flags set",
			setFlags:  []string{"--newrelic-headers", "API-Key=yyy", "--otel-headers", "x-api-key=zzz"},
			wantWarns: []string{"newrelic-headers", "otel-headers"},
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
