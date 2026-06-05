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

//go:build unix

package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/config"
)

func TestLoadSecretsFile_UnixErrorPaths(t *testing.T) {
	tmpDir := t.TempDir()
	secretsPath := filepath.Join(tmpDir, "secrets.env")
	require.NoError(t, os.WriteFile(secretsPath, []byte("DATADOG_HEADERS=xxx"), 0o600))

	t.Run("osNewFile returns nil", func(t *testing.T) {
		restore := config.ExportMockSecretsUnix(
			func(_ uintptr, _ string) *os.File { return nil },
			func(f *os.File) (os.FileInfo, error) { return f.Stat() },
			func(_ int, _ bool) error { return nil },
		)
		defer restore()

		_, err := config.ExportLoadSecretsFile(secretsPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid file descriptor")
	})

	t.Run("fileStat returns error", func(t *testing.T) {
		restore := config.ExportMockSecretsUnix(
			os.NewFile,
			func(_ *os.File) (os.FileInfo, error) { return nil, errors.New("stat error") },
			func(_ int, _ bool) error { return nil },
		)
		defer restore()

		_, err := config.ExportLoadSecretsFile(secretsPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "stat error")
	})

	t.Run("setNonblock returns error", func(t *testing.T) {
		restore := config.ExportMockSecretsUnix(
			os.NewFile,
			func(f *os.File) (os.FileInfo, error) { return f.Stat() },
			func(_ int, _ bool) error { return errors.New("nonblock error") },
		)
		defer restore()

		_, err := config.ExportLoadSecretsFile(secretsPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "nonblock error")
	})
}
