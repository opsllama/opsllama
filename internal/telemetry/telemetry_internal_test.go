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

package telemetry

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenLogFileWriterFallback_Empty(t *testing.T) {
	var buf bytes.Buffer
	cleanupCalled := false
	cleanup := func() { cleanupCalled = true }

	w, newCleanup, err1, err2 := openLogFileWriterFallback(Config{}, &buf, cleanup)
	assert.NoError(t, err1)
	assert.NoError(t, err2)
	assert.Equal(t, &buf, w)

	newCleanup()
	assert.True(t, cleanupCalled)
}

func TestOpenLogFileWriterFallback_RegularFile(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "fallback.log")

	var buf bytes.Buffer
	cleanupCalled := false
	cleanup := func() { cleanupCalled = true }

	cfg := Config{LogFile: logPath}
	w, newCleanup, err1, err2 := openLogFileWriterFallback(cfg, &buf, cleanup)
	require.NoError(t, err1)
	require.NoError(t, err2)

	_, err := io.WriteString(w, "fallback write")
	require.NoError(t, err)

	newCleanup()
	assert.True(t, cleanupCalled)

	content, err := os.ReadFile(filepath.Clean(logPath))
	require.NoError(t, err)
	assert.Equal(t, "fallback write", string(content))
}

func TestOpenLogFileWriterFallback_Symlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Symlinks require administrator privileges on Windows or are not supported natively in all configurations")
	}

	tmpDir := t.TempDir()
	targetPath := filepath.Join(tmpDir, "target.log")
	linkPath := filepath.Join(tmpDir, "link.log")

	require.NoError(t, os.WriteFile(targetPath, []byte("target"), 0o600))
	require.NoError(t, os.Symlink(targetPath, linkPath))

	var buf bytes.Buffer
	cleanup := func() {}

	cfg := Config{LogFile: linkPath}
	_, _, err1, err2 := openLogFileWriterFallback(cfg, &buf, cleanup)
	require.Error(t, err1)
	assert.Contains(t, err1.Error(), "is a symlink")
	assert.NoError(t, err2)
}

func TestOpenLogFileWriterFallback_NonRegular(t *testing.T) {
	tmpDir := t.TempDir()

	var buf bytes.Buffer
	cleanup := func() {}

	cfg := Config{LogFile: tmpDir}
	_, _, err1, err2 := openLogFileWriterFallback(cfg, &buf, cleanup)
	require.Error(t, err1)
	assert.Contains(t, err1.Error(), "is not a regular file")
	assert.NoError(t, err2)
}

func TestOpenLogFileWriterFallback_OpenError(t *testing.T) {
	tmpDir := t.TempDir()
	badPath := filepath.Join(tmpDir, "nonexistent-dir", "file.log")

	var buf bytes.Buffer
	cleanup := func() {}

	cfg := Config{LogFile: badPath}
	_, _, err1, err2 := openLogFileWriterFallback(cfg, &buf, cleanup)
	require.Error(t, err1)
	assert.NoError(t, err2)
}

func TestOpenLogFileWriterFallback_ChmodError(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "fallback.log")

	oldChmod := chmodFile
	chmodFile = func(*os.File, os.FileMode) error {
		return errors.New("forced chmod error")
	}
	defer func() { chmodFile = oldChmod }()

	var buf bytes.Buffer
	cleanup := func() {}

	cfg := Config{LogFile: logPath}
	_, _, err1, err2 := openLogFileWriterFallback(cfg, &buf, cleanup)
	require.NoError(t, err1)
	require.Error(t, err2)
	assert.Contains(t, err2.Error(), "forced chmod error")
}
