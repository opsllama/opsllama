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
	"testing"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/config"
)

func TestEnvVar(t *testing.T) {
	require.Equal(t, "OPSLLAMA_OLLAMA_HOST", config.EnvVar("ollama-host"))
	require.Equal(t, "OPSLLAMA_MODEL", config.EnvVar("model"))
}

func resolvedByKey(rs []config.Resolved, key string) config.Resolved {
	for _, r := range rs {
		if r.Key == key {
			return r
		}
	}
	return config.Resolved{}
}

func TestResolveAll_Default(t *testing.T) {
	t.Setenv("OPSLLAMA_MODEL", "") // hermetic: ignore any ambient OPSLLAMA_MODEL
	v := newViper()
	rs := config.ResolveAll(v, nil, nil)
	require.Equal(t, config.SourceDefault, resolvedByKey(rs, "model").Source)
}

func TestResolveAll_Env(t *testing.T) {
	t.Setenv("OPSLLAMA_MODEL", "env-model")
	v := newViper()
	rs := config.ResolveAll(v, nil, nil)
	require.Equal(t, config.SourceEnv, resolvedByKey(rs, "model").Source)
}

func TestResolveAll_File(t *testing.T) {
	t.Setenv("OPSLLAMA_MODEL", "") // hermetic: env is checked before file in source()
	fv := viper.New()
	fv.Set("model", "file-model")

	v := newViper()
	rs := config.ResolveAll(v, nil, fv)
	require.Equal(t, config.SourceFile, resolvedByKey(rs, "model").Source)
}

func TestResolveAll_EmptyEnvIsNotASource(t *testing.T) {
	// Matches Viper's default precedence: an empty env var is treated as unset
	// and must not override a file value or be reported as the source.
	t.Setenv("OPSLLAMA_MODEL", "")
	fv := viper.New()
	fv.Set("model", "file-model")

	v := newViper()
	v.Set("model", "file-model")
	rs := config.ResolveAll(v, nil, fv)

	resolved := resolvedByKey(rs, "model")
	require.Equal(t, "file-model", resolved.Value, "empty env var must not override the file value")
	require.Equal(t, config.SourceFile, resolved.Source)
	require.NotEqual(t, config.SourceEnv, resolved.Source, "empty env var must not be reported as source")
}

func TestResolveAll_RedactsSecretHeaders(t *testing.T) {
	config.ExportResetOverriddenSecrets()
	// hermetic: ignore any ambient header env vars so source stays "file".
	t.Setenv("OPSLLAMA_DATADOG_HEADERS", "")
	t.Setenv("OPSLLAMA_NEWRELIC_HEADERS", "")
	fv := viper.New()
	fv.Set("datadog-headers", "DD-API-KEY=supersecret")

	v := newViper()
	v.Set("datadog-headers", "DD-API-KEY=supersecret")
	rs := config.ResolveAll(v, nil, fv)

	dd := resolvedByKey(rs, "datadog-headers")
	require.Equal(t, "[REDACTED]", dd.Value)
	require.NotContains(t, dd.Value, "supersecret")
	require.Equal(t, config.SourceFile, dd.Source)

	// An unset secret key stays empty (not redacted), so users can tell it is
	// not configured.
	require.Empty(t, resolvedByKey(rs, "newrelic-headers").Value)
}

func TestIsSecret(t *testing.T) {
	require.True(t, config.IsSecret("datadog-headers"))
	require.True(t, config.IsSecret("newrelic-headers"))
	require.True(t, config.IsSecret("otel-headers"))
	require.True(t, config.IsSecret("proxy"))
	require.False(t, config.IsSecret("model"))
}

func TestResolveAll_Flag(t *testing.T) {
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("model", "", "")
	require.NoError(t, flags.Set("model", "flag-model"))

	v := newViper()
	rs := config.ResolveAll(v, flags, nil)
	require.Equal(t, config.SourceFlag, resolvedByKey(rs, "model").Source)
}

func TestResolveAll_FlagBeatsEnvBeatsFile(t *testing.T) {
	t.Setenv("OPSLLAMA_MODEL", "env-model")
	fv := viper.New()
	fv.Set("model", "file-model")
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("model", "", "")
	require.NoError(t, flags.Set("model", "flag-model"))

	v := newViper()
	rs := config.ResolveAll(v, flags, fv)
	require.Equal(t, config.SourceFlag, resolvedByKey(rs, "model").Source)
}

func TestResolveAll_SecretsFile(t *testing.T) {
	config.ExportResetOverriddenSecrets()
	t.Cleanup(config.ExportResetOverriddenSecrets)

	tmpDir := t.TempDir()
	secretsPath := filepath.Join(tmpDir, "secrets.env")
	err := os.WriteFile(secretsPath, []byte("DATADOG_HEADERS=xxx"), 0o600)
	require.NoError(t, err)

	v := newViper()
	v.Set("secrets-file", secretsPath)

	err = config.ApplySecrets(v)
	require.NoError(t, err)

	rs := config.ResolveAll(v, nil, nil)
	dd := resolvedByKey(rs, "datadog-headers")
	require.Equal(t, "[REDACTED]", dd.Value)
	require.Equal(t, "secrets-file", dd.Source)
}
