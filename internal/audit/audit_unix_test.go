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

//go:build !windows

package audit_test

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/audit"
)

func TestWriter_RejectsNamedPipe(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "audit.fifo")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	_, err := audit.NewWriter(fifo)
	require.Error(t, err)
}

func TestWriter_ErrorIncludesPath(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "audit.fifo")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	_, err := audit.NewWriter(fifo)
	require.Error(t, err)
	assert.Contains(t, err.Error(), fifo)
}
