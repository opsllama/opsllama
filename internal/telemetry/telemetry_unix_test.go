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

package telemetry_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/devops-thiago/opsllama/internal/telemetry"
)

func TestSetup_LogFile_Symlink_Rejected(t *testing.T) {
	target := filepath.Join(t.TempDir(), "real.log")
	link := filepath.Join(t.TempDir(), "link.log")
	require.NoError(t, os.WriteFile(target, nil, 0o600))
	err := os.Symlink(target, link)
	if err != nil {
		t.Skip("skipping test; symlink creation is not permitted or supported on this platform:", err)
	}

	var buf bytes.Buffer
	p := telemetry.Setup(context.Background(), telemetry.Config{
		LogFile: link,
		Writer:  &buf,
	})
	assert.NotNil(t, p.Logger)
	p.Shutdown(context.Background())

	out := buf.String()
	assert.Contains(t, out, "log-file: failed to open")
	assert.Contains(t, out, "is a symlink")
}

func TestSetup_LogFile_FIFO_Rejected(t *testing.T) {
	fifoPath := filepath.Join(t.TempDir(), "test.fifo")
	err := unix.Mkfifo(fifoPath, 0o600)
	if err != nil {
		t.Skip("skipping test; mkfifo is not supported on this platform:", err)
	}

	var buf bytes.Buffer
	p := telemetry.Setup(context.Background(), telemetry.Config{
		LogFile: fifoPath,
		Writer:  &buf,
	})
	assert.NotNil(t, p.Logger)
	p.Shutdown(context.Background())

	out := buf.String()
	assert.Contains(t, out, "log-file: failed to open")
	// On macOS/BSD, O_WRONLY|O_NONBLOCK on a FIFO returns ENXIO ("device not configured") during Open.
	// On Linux, O_WRONLY|O_NONBLOCK on a FIFO returns ENXIO ("no such device or address") during Open.
	// We also assert "not a regular file" and "enxio" for comprehensive and bulletproof platform safety.
	assert.True(t, strings.Contains(out, "not a regular file") ||
		strings.Contains(out, "device not configured") ||
		strings.Contains(out, "no such device or address") ||
		strings.Contains(out, "enxio"))
}
