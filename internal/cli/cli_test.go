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
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/cli"
	"github.com/opsllama/opsllama/internal/jobs"
	"github.com/opsllama/opsllama/internal/tools"
)

func TestRootCmd_UsesPositionalArg(t *testing.T) {
	root := cli.NewRootCmd()

	require.Equal(t, "opsllama <task>", root.Use)

	var configCmd *cobra.Command
	names := make(map[string]bool)
	for _, c := range root.Commands() {
		names[c.Name()] = true
		if c.Name() == "config" {
			configCmd = c
		}
	}
	require.NotNil(t, configCmd, "root should have a config subcommand")
	require.True(t, names["poll"], "root should have a poll subcommand")

	subs := make(map[string]bool)
	for _, c := range configCmd.Commands() {
		subs[c.Name()] = true
	}
	require.True(t, subs["init"], "config should have an init subcommand")
	require.True(t, subs["show"], "config should have a show subcommand")
	require.True(t, subs["path"], "config should have a path subcommand")
}

func TestRootCmd_DefaultFlags(t *testing.T) {
	root := cli.NewRootCmd()
	f := root.Flags()

	rollout, err := f.GetBool("enable-rollout-restart")
	require.NoError(t, err)
	require.False(t, rollout, "--enable-rollout-restart must default to false")

	rolloutUndo, err := f.GetBool("enable-rollout-undo")
	require.NoError(t, err)
	require.False(t, rolloutUndo, "--enable-rollout-undo must default to false")

	keda, err := f.GetBool("enable-keda")
	require.NoError(t, err)
	require.False(t, keda, "--enable-keda must default to false")

	helmRollback, err := f.GetBool("enable-helm-rollback")
	require.NoError(t, err)
	require.False(t, helmRollback, "--enable-helm-rollback must default to false")

	logFmt, err := f.GetString("log-format")
	require.NoError(t, err)
	require.Equal(t, "json", logFmt, "--log-format must default to json")

	logLevel, err := f.GetString("log-level")
	require.NoError(t, err)
	require.Equal(t, "info", logLevel, "--log-level must default to info")

	logFile, err := f.GetString("log-file")
	require.NoError(t, err)
	require.Empty(t, logFile, "--log-file must default to empty")

	logBodies, err := f.GetBool("log-tool-bodies")
	require.NoError(t, err)
	require.False(t, logBodies, "--log-tool-bodies must default to false")
}

// ---------------------------------------------------------------------------
// poll subcommand tests
// ---------------------------------------------------------------------------

func TestPollCmd_InvalidUUID(t *testing.T) {
	root := cli.NewRootCmd()
	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetArgs([]string{"poll", "not-a-uuid"})
	err := root.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "must be a UUID")
}

func TestPollCmd_NotFound(t *testing.T) {
	// Override HOME so the test doesn't touch the real ~/.opsllama/jobs directory.
	t.Setenv("HOME", t.TempDir())
	root := cli.NewRootCmd()
	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetArgs([]string{"poll", "cccccccc-dddd-eeee-ffff-000000000000"})
	err := root.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "not found")
}

func TestPollCmd_RunningState(t *testing.T) {
	// A cross-invocation poll of a "running" job treats the job as interrupted
	// (it cannot distinguish a live job from a crashed one). Expect an error
	// and verify the file is repaired to "failed".
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	jobsDir := filepath.Join(tmp, ".opsllama", "jobs")
	require.NoError(t, os.MkdirAll(jobsDir, 0o700))

	id := "aaaaaaaa-1111-2222-3333-444444444444"
	jf := jobs.JobFile{
		ID:             id,
		State:          "running",
		StartedAt:      time.Now(),
		PollIntervalNs: int64(5 * time.Second),
	}
	data, err := json.Marshal(jf)
	require.NoError(t, err)
	jobPath := filepath.Join(jobsDir, id+".json")
	require.NoError(t, os.WriteFile(jobPath, data, 0o600))

	root := cli.NewRootCmd()
	root.SetOut(new(bytes.Buffer))
	root.SetArgs([]string{"poll", id})
	err = root.Execute()
	require.Error(t, err, "running state should be reported as interrupted")
	require.Contains(t, err.Error(), "interrupted")

	// Verify the file was repaired to "failed" so future polls return a terminal state.
	repaired, readErr := os.ReadFile(jobPath) //nolint:gosec // G304: test-only path from t.TempDir()
	require.NoError(t, readErr)
	var repairedJF jobs.JobFile
	require.NoError(t, json.Unmarshal(repaired, &repairedJF))
	require.Equal(t, "failed", repairedJF.State)
	require.False(t, repairedJF.ExpiresAt.IsZero(), "repaired file should have a TTL")
}

func TestPollCmd_DoneState(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	jobsDir := filepath.Join(tmp, ".opsllama", "jobs")
	require.NoError(t, os.MkdirAll(jobsDir, 0o700))

	result := tools.Envelope{Outcome: tools.OutcomeOK, Summary: "all done"}
	jf := jobs.JobFile{
		ID:             "bbbbbbbb-1111-2222-3333-444444444444",
		State:          "done",
		StartedAt:      time.Now().Add(-time.Minute),
		ExpiresAt:      time.Now().Add(time.Hour),
		PollIntervalNs: int64(5 * time.Second),
		Result:         &result,
	}
	data, err := json.Marshal(jf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(jobsDir, jf.ID+".json"), data, 0o600))

	root := cli.NewRootCmd()
	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetArgs([]string{"poll", jf.ID})
	require.NoError(t, root.Execute())

	var got jobs.JobFile
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	require.Equal(t, "done", got.State)
	require.NotNil(t, got.Result)
	require.Equal(t, tools.OutcomeOK, got.Result.Outcome)
}

func TestPollCmd_CorruptFile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	jobsDir := filepath.Join(tmp, ".opsllama", "jobs")
	require.NoError(t, os.MkdirAll(jobsDir, 0o700))

	id := "cccccccc-1111-2222-3333-444444444444"
	require.NoError(t, os.WriteFile(
		filepath.Join(jobsDir, id+".json"),
		[]byte("not valid json!!!"),
		0o600,
	))

	root := cli.NewRootCmd()
	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetArgs([]string{"poll", id})
	err := root.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "corrupt")
}

func TestPollCmd_UnreadableFile(t *testing.T) {
	// Write a valid job file, chmod it unreadable, then poll. The ReadFile
	// error is not ErrNotExist so runPoll should return it directly (not a
	// "not found" message).
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	jobsDir := filepath.Join(tmp, ".opsllama", "jobs")
	require.NoError(t, os.MkdirAll(jobsDir, 0o700))

	id := "dddddddd-1111-2222-3333-444444444444"
	path := filepath.Join(jobsDir, id+".json")
	require.NoError(t, os.WriteFile(path, []byte(`{"id":"x"}`), 0o600))
	require.NoError(t, os.Chmod(path, 0o000)) //nolint:gosec // G302: test-only chmod
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })

	root := cli.NewRootCmd()
	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetArgs([]string{"poll", id})
	err := root.Execute()
	require.Error(t, err, "unreadable file should produce an error")
	// The error should not be a "not found" message — it's a permission error.
	require.NotContains(t, err.Error(), "not found")
}

func TestPollCmd_IDMismatch(t *testing.T) {
	// A job file whose stored ID does not match the requested UUID must be rejected.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	jobsDir := filepath.Join(tmp, ".opsllama", "jobs")
	require.NoError(t, os.MkdirAll(jobsDir, 0o700))

	requestedID := "eeeeeeee-1111-2222-3333-444444444444"
	jf := jobs.JobFile{
		ID:        "ffffffff-1111-2222-3333-444444444444", // different from requested
		State:     "done",
		StartedAt: time.Now().Add(-time.Minute),
		ExpiresAt: time.Now().Add(time.Hour),
	}
	data, err := json.Marshal(jf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(jobsDir, requestedID+".json"), data, 0o600))

	root := cli.NewRootCmd()
	root.SetOut(new(bytes.Buffer))
	root.SetArgs([]string{"poll", requestedID})
	err = root.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "mismatch")
}

func TestPollCmd_Expired(t *testing.T) {
	// A job file whose ExpiresAt is in the past must be reported as expired.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	jobsDir := filepath.Join(tmp, ".opsllama", "jobs")
	require.NoError(t, os.MkdirAll(jobsDir, 0o700))

	id := "11111111-2222-3333-4444-555555555555"
	jf := jobs.JobFile{
		ID:        id,
		State:     "done",
		StartedAt: time.Now().Add(-2 * time.Hour),
		ExpiresAt: time.Now().Add(-time.Hour), // already expired
	}
	data, err := json.Marshal(jf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(jobsDir, id+".json"), data, 0o600))

	root := cli.NewRootCmd()
	root.SetOut(new(bytes.Buffer))
	root.SetArgs([]string{"poll", id})
	err = root.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "expired")
}

func TestRootCmd_HasRequiredFlags(t *testing.T) {
	root := cli.NewRootCmd()
	f := root.Flags()

	expected := []string{
		"backend", "llm-host", "llm-api-key",
		"model", "ollama-host", "enable-thinking",
		"num-ctx", "num-predict", "temperature", "top-k", "top-p", "repeat-penalty", "seed",
		"cluster", "region", "profile", "kubeconfig", "context", "namespace",
		"enable-rollout-restart", "enable-rollout-undo", "enable-argocd", "enable-flux", "enable-keda", "enable-helm-rollback", "enable-helm-rollback-delete-stale",
		"enable-prometheus", "prometheus-url", "prometheus-headers",
		"enable-mcp", "mcp-config", "mcp-allow-mutating",
		"instructions", "skills-dir",
		"json", "audit-file", "log-format", "log-level", "log-file", "log-tool-bodies",
		"otel-endpoint", "otel-insecure", "otel-protocol", "otel-headers", "otel-sample-ratio", "proxy",
		"max-iterations", "max-tool-calls", "max-repeated-calls", "max-duration",
		"max-tool-bytes", "max-context-tokens",
		"context-summarization-threshold", "no-context-summarization",
	}
	for _, name := range expected {
		require.NotNil(t, f.Lookup(name), "flag --%s should be registered", name)
	}
}

func TestRootCmd_ArgsChecking(t *testing.T) {
	t.Run("TooManyArgs", func(t *testing.T) {
		root := cli.NewRootCmd()
		root.SetOut(new(bytes.Buffer))
		root.SetArgs([]string{"task1", "task2"})
		err := root.Execute()
		require.Error(t, err)
		require.Contains(t, err.Error(), "accepts at most 1 task argument")
	})

	t.Run("ZeroArgsHelp", func(t *testing.T) {
		root := cli.NewRootCmd()
		buf := new(bytes.Buffer)
		root.SetOut(buf)
		root.SetArgs([]string{})
		require.NoError(t, root.Execute())
		require.Contains(t, buf.String(), "opsllama <task>")
	})
}

func TestRootCmd_InstructionsErrors(t *testing.T) {
	t.Run("LoadError", func(t *testing.T) {
		root := cli.NewRootCmd()
		root.SetOut(new(bytes.Buffer))
		root.SetArgs([]string{"do something", "--instructions", "/nonexistent/path/here"})
		err := root.Execute()
		require.Error(t, err)
		require.Contains(t, err.Error(), "instructions:")
	})

	t.Run("FrontMatterError", func(t *testing.T) {
		tmpDir := t.TempDir()
		instrPath := filepath.Join(tmpDir, "OLLAMA.md")
		require.NoError(t, os.WriteFile(instrPath, []byte(`---
max-iterations: "not-an-int"
---
Task description`), 0o600))

		root := cli.NewRootCmd()
		root.SetOut(new(bytes.Buffer))
		root.SetArgs([]string{"do something", "--instructions", instrPath})
		err := root.Execute()
		require.Error(t, err)
		require.Contains(t, err.Error(), "instructions")
	})
}
