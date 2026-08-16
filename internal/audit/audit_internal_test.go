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

package audit

import (
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWriter_FailingWriterDroppedEvents(t *testing.T) {
	w, err := NewWriter(t.TempDir() + "/failing.jsonl")
	require.NoError(t, err)

	// Close the file descriptor directly to force a write error
	err = w.file.Close()
	require.NoError(t, err)

	w.Emit(&Event{
		Action:  "test-failure",
		Outcome: "error",
	})

	require.Equal(t, int64(1), w.DroppedEvents())

	// Close the writer (expecting error because the file was already manually closed)
	require.Error(t, w.Close())
	require.Equal(t, int64(1), w.DroppedEvents())
}

func TestWriter_MarshalFailure(t *testing.T) {
	// Temporarily swap marshalJSON with a failing function
	oldMarshal := marshalJSON
	defer func() { marshalJSON = oldMarshal }()

	var marshalCalls int
	marshalJSON = func(v any) ([]byte, error) {
		marshalCalls++
		return nil, errors.New("assert.AnError")
	}

	w, err := NewWriter(t.TempDir() + "/marshal-fail.jsonl")
	require.NoError(t, err)
	defer func() { _ = w.Close() }()

	// Emit 100 events to trigger both droppedCount == 1 and droppedCount % 100 == 0 branches
	for i := 0; i < 100; i++ {
		w.Emit(&Event{
			Action:  "test-marshal-failure",
			Outcome: "error",
		})
	}

	require.Equal(t, int64(100), w.DroppedEvents())
	require.Equal(t, 100, marshalCalls)
}

func TestWriter_RateLimitedFileWriteFailure(t *testing.T) {
	w, err := NewWriter(t.TempDir() + "/write-fail.jsonl")
	require.NoError(t, err)

	// Close the file descriptor directly to force write errors
	err = w.file.Close()
	require.NoError(t, err)

	// Emit 100 events to trigger both droppedCount == 1 and droppedCount % 100 == 0 branches
	for i := 0; i < 100; i++ {
		w.Emit(&Event{
			Action:  "test-write-failure",
			Outcome: "error",
		})
	}

	require.Equal(t, int64(100), w.DroppedEvents())
	require.Error(t, w.Close())
}

func TestSetMarshalJSONForTestAndNop(t *testing.T) {
	// Test SetMarshalJSONForTest override and reset
	original := marshalJSON
	defer func() { marshalJSON = original }()

	called := false
	SetMarshalJSONForTest(func(v any) ([]byte, error) {
		called = true
		return []byte("{}"), nil
	})
	_, _ = marshalJSON(nil)
	require.True(t, called)

	SetMarshalJSONForTest(nil)
	called = false
	_, _ = marshalJSON(nil)
	require.False(t, called)

	// Test Nop.Close coverage
	var nop Nop
	require.NoError(t, nop.Close())
}

func TestWriter_NewWriterStatError(t *testing.T) {
	oldOpen := openAuditFile
	defer func() { openAuditFile = oldOpen }()

	openAuditFile = func(path string) (*os.File, error) {
		return os.NewFile(^uintptr(0), "invalid"), nil
	}

	w, err := NewWriter("some-path")
	require.Error(t, err)
	require.Contains(t, err.Error(), "audit: stat")
	require.Nil(t, w)
}

func TestWriter_NewWriterNonRegularFile(t *testing.T) {
	w, err := NewWriter(os.DevNull)
	require.Error(t, err)
	require.Contains(t, err.Error(), "is not a regular file")
	require.Nil(t, w)
}

func TestWriter_EmitAfterClose(t *testing.T) {
	w, err := NewWriter(t.TempDir() + "/closed-emit.jsonl")
	require.NoError(t, err)

	err = w.Close()
	require.NoError(t, err)

	// Emit after close should return early and not panic or write
	w.Emit(&Event{
		Action:  "test-closed-emit",
		Outcome: "ok",
	})
}

func TestWriter_Hooks(t *testing.T) {
	var created *Writer
	OnWriterCreated = func(w *Writer) {
		created = w
	}
	defer func() { OnWriterCreated = nil }()

	w, err := NewWriter(t.TempDir() + "/hooks-test.jsonl")
	require.NoError(t, err)
	require.Equal(t, w, created)

	errTest := errors.New("assert.AnError")
	CloseErrForTest = errTest
	defer func() { CloseErrForTest = nil }()

	err = w.Close()
	require.ErrorIs(t, err, errTest)
}
