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

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/cli"
)

func TestRootCmd_UsesPositionalArg(t *testing.T) {
	root := cli.NewRootCmd()

	assert.Equal(t, "opsllama <task>", root.Use)

	var configCmd *cobra.Command
	names := make(map[string]bool)
	for _, c := range root.Commands() {
		names[c.Name()] = true
		if c.Name() == "config" {
			configCmd = c
		}
	}
	require.NotNil(t, configCmd, "root should have a config subcommand")
	assert.True(t, names["poll"], "root should have a poll subcommand")

	subs := make(map[string]bool)
	for _, c := range configCmd.Commands() {
		subs[c.Name()] = true
	}
	assert.True(t, subs["init"], "config should have an init subcommand")
	assert.True(t, subs["show"], "config should have a show subcommand")
	assert.True(t, subs["path"], "config should have a path subcommand")
}

func TestRootCmd_DefaultFlags(t *testing.T) {
	root := cli.NewRootCmd()
	f := root.Flags()

	rollout, err := f.GetBool("enable-rollout-restart")
	require.NoError(t, err)
	assert.False(t, rollout, "--enable-rollout-restart must default to false")

	rolloutUndo, err := f.GetBool("enable-rollout-undo")
	require.NoError(t, err)
	assert.False(t, rolloutUndo, "--enable-rollout-undo must default to false")

	keda, err := f.GetBool("enable-keda")
	require.NoError(t, err)
	assert.False(t, keda, "--enable-keda must default to false")

	helmRollback, err := f.GetBool("enable-helm-rollback")
	require.NoError(t, err)
	assert.False(t, helmRollback, "--enable-helm-rollback must default to false")

	logFmt, err := f.GetString("log-format")
	require.NoError(t, err)
	assert.Equal(t, "json", logFmt, "--log-format must default to json")

	logLevel, err := f.GetString("log-level")
	require.NoError(t, err)
	assert.Equal(t, "info", logLevel, "--log-level must default to info")

	logFile, err := f.GetString("log-file")
	require.NoError(t, err)
	assert.Equal(t, "", logFile, "--log-file must default to empty")

	logBodies, err := f.GetBool("log-tool-bodies")
	require.NoError(t, err)
	assert.False(t, logBodies, "--log-tool-bodies must default to false")
}

func TestRootCmd_HasRequiredFlags(t *testing.T) {
	root := cli.NewRootCmd()
	f := root.Flags()

	expected := []string{
		"model", "ollama-host", "enable-thinking",
		"num-ctx", "temperature", "top-k", "top-p", "repeat-penalty", "seed",
		"cluster", "region", "profile", "kubeconfig", "context", "namespace",
		"enable-rollout-restart", "enable-rollout-undo", "enable-argocd", "enable-flux", "enable-keda", "enable-helm-rollback",
		"instructions",
		"json", "audit-file", "log-format", "log-level", "log-file", "log-tool-bodies",
		"otel-endpoint", "otel-insecure", "otel-protocol", "otel-headers", "otel-sample-ratio",
		"max-iterations", "max-tool-calls", "max-repeated-calls", "max-duration",
		"max-tool-bytes", "max-context-tokens",
	}
	for _, name := range expected {
		assert.NotNil(t, f.Lookup(name), "flag --%s should be registered", name)
	}
}
