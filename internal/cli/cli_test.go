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

package cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/cli"
)

// TestRootCmd_UsesPositionalArg verifies the root command uses a positional arg
// (not a subcommand) and accepts exactly one argument.
func TestRootCmd_UsesPositionalArg(t *testing.T) {
	root := cli.NewRootCmd()

	// The command should accept exactly one positional arg; no subcommands.
	assert.Equal(t, "opsllama <task>", root.Use)
	assert.Equal(t, 0, len(root.Commands()), "root should have no subcommands")
}

// TestRootCmd_DefaultFlags verifies critical flag defaults.
func TestRootCmd_DefaultFlags(t *testing.T) {
	root := cli.NewRootCmd()
	f := root.Flags()

	rollout, err := f.GetBool("enable-rollout-restart")
	require.NoError(t, err)
	assert.False(t, rollout, "--enable-rollout-restart must default to false")

	logFmt, err := f.GetString("log-format")
	require.NoError(t, err)
	assert.Equal(t, "json", logFmt, "--log-format must default to json")
}

// TestRootCmd_HasRequiredFlags verifies the expected flags are registered.
func TestRootCmd_HasRequiredFlags(t *testing.T) {
	root := cli.NewRootCmd()
	f := root.Flags()

	expected := []string{
		"model", "ollama-host", "enable-thinking",
		"cluster", "region", "profile", "kubeconfig", "context", "namespace",
		"enable-rollout-restart",
		"json", "audit-file", "log-format", "otel-endpoint", "otel-insecure",
		"otel-protocol", "otel-headers", "otel-sample-ratio",
		"max-iterations", "max-tool-calls", "max-repeated-calls", "max-duration",
		"max-tool-bytes", "max-context-tokens",
	}
	for _, name := range expected {
		assert.NotNil(t, f.Lookup(name), "flag --%s should be registered", name)
	}
}
