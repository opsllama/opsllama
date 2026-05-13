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

package telemetry_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/telemetry"
)

func TestSetup_NoopWhenNoEndpoint(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{})
	assert.NotNil(t, p.Logger)
	assert.NotNil(t, p.Tracer)
	assert.NotNil(t, p.Meter)
	assert.NotNil(t, p.Shutdown)
	p.Shutdown(context.Background())
}

func TestSetup_WithServiceName(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "my-svc"})
	assert.NotNil(t, p.Logger)
}

func TestSetup_WithServiceVersion(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{ServiceVersion: "v0.1.0"})
	assert.NotNil(t, p.Logger)
}

func TestSetup_TextLogFormat(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{LogFormat: "text"})
	assert.NotNil(t, p.Logger)
}

func TestSetup_JSONLogFormat(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{LogFormat: "json"})
	assert.NotNil(t, p.Logger)
}

func TestSetup_DefaultsApplied(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{})
	require.NotNil(t, p.Logger)
}

func TestSetup_LogLevelDebug(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{LogLevel: "debug"})
	assert.True(t, p.Logger.Enabled(context.Background(), slog.LevelDebug))
}

func TestSetup_LogLevelWarn(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{LogLevel: "warn"})
	assert.False(t, p.Logger.Enabled(context.Background(), slog.LevelInfo))
	assert.True(t, p.Logger.Enabled(context.Background(), slog.LevelWarn))
}

func TestSetup_LogLevelError(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{LogLevel: "error"})
	assert.False(t, p.Logger.Enabled(context.Background(), slog.LevelWarn))
	assert.True(t, p.Logger.Enabled(context.Background(), slog.LevelError))
}

func TestSetup_LogFile_TeesToFile(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "run.log")
	p := telemetry.Setup(context.Background(), telemetry.Config{LogFile: logPath})
	p.Logger.Info("hello from test")
	p.Shutdown(context.Background())

	data, err := os.ReadFile(filepath.Clean(logPath))
	require.NoError(t, err)
	assert.Contains(t, string(data), "hello from test")
}

func TestSetup_LogFile_ChmodEnforced(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "run.log")
	f, err := os.Create(filepath.Clean(logPath))
	require.NoError(t, err)
	require.NoError(t, f.Close())

	p := telemetry.Setup(context.Background(), telemetry.Config{LogFile: logPath})
	p.Shutdown(context.Background())

	info, err := os.Stat(logPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestSetup_LogFile_BadPath_DoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o000))

	p := telemetry.Setup(context.Background(), telemetry.Config{
		LogFile: filepath.Join(dir, "run.log"),
	})
	assert.NotNil(t, p.Logger)
	p.Shutdown(context.Background())
}

func TestSetup_LogFile_Symlink_DoesNotPanic(t *testing.T) {
	target := filepath.Join(t.TempDir(), "real.log")
	link := filepath.Join(t.TempDir(), "link.log")
	require.NoError(t, os.WriteFile(target, nil, 0o600))
	require.NoError(t, os.Symlink(target, link))

	p := telemetry.Setup(context.Background(), telemetry.Config{LogFile: link})
	assert.NotNil(t, p.Logger)
	p.Shutdown(context.Background())
}

func TestSetup_OTelEndpoint_GracefulDegradation(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
	})
	assert.NotNil(t, p.Logger)
	assert.NotNil(t, p.Tracer)
	assert.NotNil(t, p.Meter)
	assert.NotNil(t, p.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_OTelEndpoint_Insecure(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
		Insecure:     true,
	})
	assert.NotNil(t, p.Logger)
	assert.NotNil(t, p.Tracer)
	assert.NotNil(t, p.Meter)
	assert.NotNil(t, p.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}
