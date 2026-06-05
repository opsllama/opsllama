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
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/cli"
	"github.com/devops-thiago/opsllama/internal/config"
)

// runCmd executes the root command with the given args and returns stdout.
func runCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := cli.NewRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

// failWriter always fails, used to exercise output error paths.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("write boom") }

// runCmdOut runs the root command writing to the given output writer.
func runCmdOut(t *testing.T, out io.Writer, args ...string) error {
	t.Helper()
	root := cli.NewRootCmd()
	root.SetOut(out)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	return root.Execute()
}

func TestConfigInit_WritesValidRoundTrippableJSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	out, err := runCmd(t, "config", "init")
	require.NoError(t, err)
	assert.Contains(t, out, "Wrote default config")

	path := config.UserConfigPath(home)
	require.FileExists(t, path)

	// File must be valid JSON.
	raw, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m), "scaffold must be valid JSON")

	// Round-trip through MergeFiles: defaults must come back, including duration.
	v := viper.New()
	require.NoError(t, config.MergeFiles(v, config.DiscoverFiles(home, t.TempDir())))
	assert.Equal(t, config.DefaultModel, v.GetString("model"))
	assert.Equal(t, 15*time.Minute, v.GetDuration("max-duration"))
}

func TestConfigInit_ErrorsWhenExistsWithoutForce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	_, err := runCmd(t, "config", "init")
	require.NoError(t, err)

	_, err = runCmd(t, "config", "init")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--force")
}

func TestConfigInit_OverwritesWithForce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	path := config.UserConfigPath(home)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	// Pre-existing world-readable file: --force must tighten it to 0600.
	// The broad mode is computed (not a literal) so gosec G302 does not flag
	// this deliberately-insecure test fixture.
	require.NoError(t, os.WriteFile(path, []byte(`{"model":"stale"}`), 0o600))
	broadMode := os.FileMode(0o600) | os.FileMode(0o044)
	require.NoError(t, os.Chmod(path, broadMode))

	_, err := runCmd(t, "config", "init", "--force")
	require.NoError(t, err)

	raw, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	assert.Contains(t, string(raw), config.DefaultModel)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "overwritten config must be 0600")
}

func TestConfigCmd_NoSubcommandShowsHelp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	out, err := runCmd(t, "config")
	require.NoError(t, err)
	assert.Contains(t, out, "Manage the opsllama configuration file.")
	assert.Contains(t, out, "Available Commands:")
}

func TestConfigCmd_UnknownSubcommandErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// A mistyped subcommand must error, not silently show parent help.
	_, err := runCmd(t, "config", "shwo")
	require.Error(t, err)
}

func TestConfigCmds_ErrorWhenHomeUnresolvable(t *testing.T) {
	// Empty HOME makes os.UserHomeDir fail; init/show/path must surface it.
	t.Setenv("HOME", "")

	for _, args := range [][]string{
		{"config", "init"},
		{"config", "show"},
		{"config", "path"},
	} {
		_, err := runCmd(t, args...)
		require.Error(t, err, "args=%v", args)
		assert.Contains(t, err.Error(), "home directory", "args=%v", args)
	}
}

func TestConfigInit_TightensDirPermissions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// Pre-existing broad ~/.opsllama directory: init must tighten it to 0700.
	dir := filepath.Dir(config.UserConfigPath(home))
	require.NoError(t, os.MkdirAll(dir, 0o700))
	broadMode := os.FileMode(0o700) | os.FileMode(0o055)
	require.NoError(t, os.Chmod(dir, broadMode))

	_, err := runCmd(t, "config", "init")
	require.NoError(t, err)

	info, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "config dir must be 0700")
}

func TestConfigCmds_OutputWriteErrorsPropagate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// init first so show/path have content to render to the failing writer.
	require.NoError(t, runCmdOut(t, io.Discard, "config", "init"))

	for _, args := range [][]string{
		{"config", "init", "--force"}, // success message Fprintf fails
		{"config", "show"},            // table writer fails
		{"config", "path"},            // table writer fails
	} {
		err := runCmdOut(t, failWriter{}, args...)
		require.Error(t, err, "args=%v", args)
	}
}

func TestConfigInit_ErrorsWhenDirPathIsFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// Create a regular file where the ~/.opsllama directory should be so
	// MkdirAll fails.
	require.NoError(t, os.WriteFile(filepath.Join(home, ".opsllama"), []byte("x"), 0o600))

	_, err := runCmd(t, "config", "init")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "config directory")
}

func TestConfigInit_ErrorsWhenConfigPathIsDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// Make the config.json path a directory so os.WriteFile fails.
	require.NoError(t, os.MkdirAll(config.UserConfigPath(home), 0o700))

	_, err := runCmd(t, "config", "init", "--force")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot write config")
}

func TestConfigShow_AnnotatesSources(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	out, err := runCmd(t, "config", "show")
	require.NoError(t, err)
	assert.Contains(t, out, "model")
	assert.Contains(t, out, "[default]")
}

func TestConfigShow_JSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	out, err := runCmd(t, "config", "show", "--json")
	require.NoError(t, err)

	var resolved []config.Resolved
	require.NoError(t, json.Unmarshal([]byte(out), &resolved))
	assert.NotEmpty(t, resolved)
}

func TestConfigShow_RedactsSecretHeaders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := config.UserConfigPath(home)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(`{"datadog-headers":"DD-API-KEY=topsecret"}`), 0o600))

	out, err := runCmd(t, "config", "show")
	require.NoError(t, err)
	assert.Contains(t, out, "[REDACTED]")
	assert.NotContains(t, out, "topsecret")
}

func TestConfigShow_MalformedConfigErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := config.UserConfigPath(home)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(`{not valid json`), 0o600))

	_, err := runCmd(t, "config", "show")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "config")
}

func TestRun_MalformedConfigSurfacesOnTaskPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := config.UserConfigPath(home)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(`{not valid json`), 0o600))

	// Running a task with a malformed config must fail loudly rather than
	// silently running with defaults.
	_, err := runCmd(t, "some diagnostic task")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "config")
}

func TestConfigPath_MarksExistingFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// No file yet: everything not found.
	out, err := runCmd(t, "config", "path")
	require.NoError(t, err)
	assert.Contains(t, out, "not found")

	_, err = runCmd(t, "config", "init")
	require.NoError(t, err)

	out, err = runCmd(t, "config", "path")
	require.NoError(t, err)
	assert.Contains(t, out, "found")
	assert.Contains(t, out, config.UserConfigPath(home))
}

func TestConfigPath_JSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	_, err := runCmd(t, "config", "init")
	require.NoError(t, err)

	out, err := runCmd(t, "config", "path", "--json")
	require.NoError(t, err)

	var entries []struct {
		Path   string `json:"path"`
		Format string `json:"format"`
		Scope  string `json:"scope"`
		Legacy bool   `json:"legacy"`
		Exists bool   `json:"exists"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &entries))
	require.Len(t, entries, 4, "all four candidate files reported")

	// The user JSON config we just created must be reported as existing.
	var found bool
	for _, e := range entries {
		if e.Path == config.UserConfigPath(home) {
			found = true
			assert.True(t, e.Exists)
			assert.Equal(t, "json", e.Format)
			assert.Equal(t, "user", e.Scope)
		}
	}
	assert.True(t, found, "user config path present in output")
}

func TestConfigShow_SecretsFileError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := config.UserConfigPath(home)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))

	// Create config specifying secrets-file with invalid permissions
	secretsFile := filepath.Join(home, "secrets.env")
	require.NoError(t, os.WriteFile(secretsFile, []byte("DATADOG_HEADERS=123"), 0o644)) //nolint:gosec // invalid permission

	// For Windows, standard POSIX chmod won't fail permissions checks, so we only run if not Windows.
	if runtime.GOOS != "windows" {
		configJSON := `{"secrets-file": "` + filepath.ToSlash(secretsFile) + `"}`
		require.NoError(t, os.WriteFile(path, []byte(configJSON), 0o600))

		_, err := runCmd(t, "config", "show")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must have 0600 permissions")
	}
}
