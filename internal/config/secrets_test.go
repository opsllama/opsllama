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

package config_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/config"
)

func TestParseSecrets(t *testing.T) {
	input := `
# This is a comment
DATADOG_HEADERS = DD-API-KEY=xxx,DD-APPLICATION-KEY=yyy
NEWRELIC_HEADERS = "API-Key=zzz"
OTEL_HEADERS = 'x-api-key=abc'
invalidline
# Another comment
datadog-headers = lower-case-test
`
	r := strings.NewReader(input)
	res, err := config.ExportParseSecrets(r)
	require.NoError(t, err)

	require.Equal(t, "DD-API-KEY=xxx,DD-APPLICATION-KEY=yyy", res["DATADOG_HEADERS"])
	require.Equal(t, "API-Key=zzz", res["NEWRELIC_HEADERS"])
	require.Equal(t, "x-api-key=abc", res["OTEL_HEADERS"])
	require.Equal(t, "lower-case-test", res["datadog-headers"])
	require.NotContains(t, res, "invalidline")
}

func TestLoadSecretsFile_Permissions(t *testing.T) {
	tmpDir := t.TempDir()
	secretsPath := filepath.Join(tmpDir, "secrets.env")

	err := os.WriteFile(secretsPath, []byte("DATADOG_HEADERS=xxx"), 0o644) //nolint:gosec
	require.NoError(t, err)

	// Windows doesn't enforce standard POSIX permission bits on files in the same way,
	// but on Unix, 0644 should fail the 0600 check.
	// In Go, os.Chmod on Windows doesn't support the full permission bit sets,
	// so if we are on unix we check that 0644 fails.
	if runtime.GOOS != "windows" {
		err = os.Chmod(secretsPath, 0o644) //nolint:gosec
		require.NoError(t, err)

		_, err = config.ExportLoadSecretsFile(secretsPath)
		require.Error(t, err)
		require.Contains(t, err.Error(), "must have 0600 permissions")
	}

	// Make file 0600 and check success
	err = os.Chmod(secretsPath, 0o600)
	require.NoError(t, err)

	res, err := config.ExportLoadSecretsFile(secretsPath)
	require.NoError(t, err)
	require.Equal(t, "xxx", res["DATADOG_HEADERS"])
}

func TestLoadSecretsFile_Symlink(t *testing.T) {
	tmpDir := t.TempDir()
	target := filepath.Join(tmpDir, "real.env")
	link := filepath.Join(tmpDir, "link.env")

	require.NoError(t, os.WriteFile(target, []byte("DATADOG_HEADERS=xxx"), 0o600))
	err := os.Symlink(target, link)
	if err != nil {
		t.Skip("skipping test; symlink creation is not permitted or supported on this platform:", err)
	}

	_, err = config.ExportLoadSecretsFile(link)
	require.Error(t, err)
	require.Contains(t, err.Error(), "is a symlink")
}

func TestLoadSecretsFile_NotRegular(t *testing.T) {
	tmpDir := t.TempDir()

	_, err := config.ExportLoadSecretsFile(tmpDir)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not a regular file")
}

func TestApplySecrets_Overrides(t *testing.T) {
	config.ExportResetOverriddenSecrets()
	t.Cleanup(config.ExportResetOverriddenSecrets)
	tmpDir := t.TempDir()
	secretsPath := filepath.Join(tmpDir, "secrets.env")

	content := `
DATADOG_HEADERS = DD-API-KEY=secret-dd
NEWRELIC_HEADERS = API-Key=secret-nr
OTEL_HEADERS = x-api-key=secret-otel
`
	require.NoError(t, os.WriteFile(secretsPath, []byte(content), 0o600))

	v := viper.New()
	v.Set("secrets-file", secretsPath)
	v.Set("datadog-headers", "original-dd")
	v.Set("newrelic-headers", "original-nr")

	// Apply secrets
	err := config.ApplySecrets(v)
	require.NoError(t, err)

	require.Equal(t, "DD-API-KEY=secret-dd", v.GetString("datadog-headers"))
	require.Equal(t, "API-Key=secret-nr", v.GetString("newrelic-headers"))
	require.Equal(t, "x-api-key=secret-otel", v.GetString("otel-headers"))
}

func TestApplySecrets_EmptyFile(t *testing.T) {
	v := viper.New()
	v.Set("secrets-file", "")
	err := config.ApplySecrets(v)
	require.NoError(t, err)
}

func TestApplySecrets_KebabCaseOverride(t *testing.T) {
	config.ExportResetOverriddenSecrets()
	t.Cleanup(config.ExportResetOverriddenSecrets)
	tmpDir := t.TempDir()
	secretsPath := filepath.Join(tmpDir, "secrets.env")

	// Specify kebab-case key
	content := "datadog-headers = kebab-dd-secret\n"
	require.NoError(t, os.WriteFile(secretsPath, []byte(content), 0o600))

	v := viper.New()
	v.Set("secrets-file", secretsPath)
	v.Set("datadog-headers", "original-dd")

	err := config.ApplySecrets(v)
	require.NoError(t, err)

	require.Equal(t, "kebab-dd-secret", v.GetString("datadog-headers"))
	require.True(t, config.OverriddenSecrets["datadog-headers"])
}

func TestApplySecrets_EnvKeyTakesPrecedenceOverKebabKey(t *testing.T) {
	config.ExportResetOverriddenSecrets()
	t.Cleanup(config.ExportResetOverriddenSecrets)
	tmpDir := t.TempDir()
	secretsPath := filepath.Join(tmpDir, "secrets.env")

	content := "datadog-headers = kebab-dd-secret\nDATADOG_HEADERS = env-dd-secret\n"
	require.NoError(t, os.WriteFile(secretsPath, []byte(content), 0o600))

	v := viper.New()
	v.Set("secrets-file", secretsPath)
	v.Set("datadog-headers", "original-dd")

	err := config.ApplySecrets(v)
	require.NoError(t, err)

	require.Equal(t, "env-dd-secret", v.GetString("datadog-headers"))
	require.True(t, config.OverriddenSecrets["datadog-headers"])
}
