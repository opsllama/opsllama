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

package telemetry

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockFileInfo struct {
	isRegular bool
}

func (m mockFileInfo) Name() string { return "mock" }
func (m mockFileInfo) Size() int64  { return 0 }
func (m mockFileInfo) Mode() os.FileMode {
	if m.isRegular {
		return 0
	}
	return os.ModeDir
}
func (m mockFileInfo) ModTime() time.Time { return time.Time{} }
func (m mockFileInfo) IsDir() bool        { return !m.isRegular }
func (m mockFileInfo) Sys() any           { return nil }

func TestOpenLogFileWriter_OSNewFile_Nil(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "test.log")

	oldNewFile := osNewFile
	osNewFile = func(_ uintptr, _ string) *os.File {
		return nil
	}
	defer func() { osNewFile = oldNewFile }()

	var buf bytes.Buffer
	cleanup := func() {}

	_, _, err, chmodErr := openLogFileWriter(Config{LogFile: logPath}, &buf, cleanup)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid file descriptor")
	assert.NoError(t, chmodErr)
}

func TestOpenLogFileWriter_FileStat_Error(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "test.log")

	oldFileStat := fileStat
	fileStat = func(_ *os.File) (os.FileInfo, error) {
		return nil, errors.New("forced stat error")
	}
	defer func() { fileStat = oldFileStat }()

	var buf bytes.Buffer
	cleanup := func() {}

	_, _, err, chmodErr := openLogFileWriter(Config{LogFile: logPath}, &buf, cleanup)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "forced stat error")
	assert.NoError(t, chmodErr)
}

func TestOpenLogFileWriter_NotRegular(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "test.log")

	oldFileStat := fileStat
	fileStat = func(_ *os.File) (os.FileInfo, error) {
		return mockFileInfo{isRegular: false}, nil
	}
	defer func() { fileStat = oldFileStat }()

	var buf bytes.Buffer
	cleanup := func() {}

	_, _, err, chmodErr := openLogFileWriter(Config{LogFile: logPath}, &buf, cleanup)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a regular file")
	assert.NoError(t, chmodErr)
}

func TestOpenLogFileWriter_SetNonblock_Error(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "test.log")

	oldSetNonblock := setNonblock
	setNonblock = func(_ int, _ bool) error {
		return errors.New("forced setnonblock error")
	}
	defer func() { setNonblock = oldSetNonblock }()

	var buf bytes.Buffer
	cleanup := func() {}

	_, _, err, chmodErr := openLogFileWriter(Config{LogFile: logPath}, &buf, cleanup)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "forced setnonblock error")
	assert.NoError(t, chmodErr)
}
