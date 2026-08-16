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

// Package-internal tests for unexported helpers.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestStore_LoadFromDisk_UnreadableFile(t *testing.T) {
	// NewStore must silently skip a *.json entry whose read fails.
	//
	// The read error is injected through the readFile seam rather than by
	// chmod 0o000. Two reasons: root ignores permission bits, so a chmod-based
	// version passes vacuously under uid 0 (it reads the file and loads it, then
	// asserts it was skipped — which is how this test used to fail in a root
	// container and "pass" in CI); and making the entry a directory would be
	// skipped by the JSON-decode guard instead, so it would still pass with the
	// read-error branch deleted. Forcing the error pins this branch exactly.
	dir := t.TempDir()
	id := "aaaaaaaa-bbbb-cccc-dddd-aaaaaaaaaaaa"
	path := filepath.Join(dir, id+".json")

	// A completely valid, loadable job file — the only reason to skip it is the
	// injected read failure.
	result := tools.Envelope{Outcome: tools.OutcomeOK, Summary: "unreadable"}
	jf := JobFile{
		ID:             id,
		State:          "done",
		StartedAt:      time.Now().Add(-time.Minute),
		ExpiresAt:      time.Now().Add(time.Hour),
		PollIntervalNs: int64(5 * time.Second),
		Result:         &result,
	}
	data, err := json.Marshal(jf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))

	orig := readFile
	t.Cleanup(func() { readFile = orig })
	// The fake returns the fully valid bytes *alongside* the error. Returning nil
	// data would let the JSON-decode guard skip the entry instead, so the test
	// would still pass with the read-error branch deleted — it has to be the read
	// error, and only the read error, that causes the skip.
	readFile = func(p string) ([]byte, error) {
		if p == path {
			return data, errors.New("simulated read failure")
		}
		return orig(p)
	}

	sFailing, err := NewStore(Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, err)
	t.Cleanup(func() { sFailing.Close() })
	_, loaded := sFailing.Poll(id)
	require.False(t, loaded, "an entry whose read fails must be skipped on load")

	// Control: the very same file loads when the read succeeds, proving the skip
	// above was caused by the read error rather than by anything else about the
	// fixture.
	readFile = orig
	sReadable, err := NewStore(Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, err)
	t.Cleanup(func() { sReadable.Close() })
	_, loaded = sReadable.Poll(id)
	require.True(t, loaded, "control: the same file loads once the read succeeds")
}

func TestFirstErr(t *testing.T) {
	a := errors.New("error a")
	b := errors.New("error b")

	if got := firstErr(a, b); !errors.Is(got, a) {
		t.Errorf("firstErr(a, b): expected a, got %v", got)
	}
	if got := firstErr(nil, b); !errors.Is(got, b) {
		t.Errorf("firstErr(nil, b): expected b, got %v", got)
	}
}

func TestStore_Submit_ZeroInterval(t *testing.T) {
	// A zero or negative interval must be clamped to 1 s so the agent
	// auto-poll loop cannot spin without waiting.
	dir := t.TempDir()
	s, err := NewStore(Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })

	before := time.Now()
	id, nextPoll, err := s.Submit(context.Background(), func(_ context.Context) (tools.Envelope, error) {
		return tools.Envelope{Outcome: tools.OutcomeOK}, nil
	}, 0) // zero interval must be clamped to >= 1 s
	require.NoError(t, err)
	require.NotEmpty(t, id)
	require.False(t, nextPoll.Before(before.Add(time.Second)),
		"nextPollAfter must be >= 1 s from now when interval is 0; got %v from before", nextPoll.Sub(before))
}

func TestStore_Persist_RenameRetryFails(t *testing.T) {
	// Place a non-empty directory where the job file should land.
	// os.Rename to an existing path returns EEXIST on macOS/Linux, so persist
	// enters the retry branch: it calls os.Remove(finalPath) — which silently
	// fails on a non-empty directory — then retries the rename. The retry
	// fails again (the dir is still there), covering the retry-error path.
	dir := t.TempDir()
	s, err := NewStore(Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })

	e := &entry{
		id:        "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		state:     "done",
		startedAt: time.Now(),
		expiresAt: time.Now().Add(time.Hour),
		cancel:    func() {},
	}

	// Create a NON-EMPTY directory at the final path; os.Remove cannot delete
	// a non-empty directory, so the rename retry also fails.
	finalPath := filepath.Join(dir, e.id+".json")
	require.NoError(t, os.MkdirAll(finalPath, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(finalPath, "child.txt"), []byte("x"), 0o600))

	err = s.persist(e)
	require.Error(t, err)
	require.Contains(t, err.Error(), "rename job file")
}

// TestStore_Poll_TraversalID_DoesNotDeleteOutsideDir covers the defence-in-depth
// uuid.Parse guard in Poll's eviction branch: even if an entry with a
// path-traversal id somehow reached the map, evicting it must not delete a file
// outside the store directory.
//
// This lives in the internal package and injects the entry directly because the
// state is unreachable through the public API — loadOneJob rejects non-UUID ids,
// so a fixture written to disk with id "../sentinel" is skipped at load and
// never enters memory at all. The external version of this test did exactly
// that: Poll returned false because the entry was never loaded, the sentinel
// survived because no deletion was ever attempted, and it passed whether or not
// the guard below existed.
func TestStore_Poll_TraversalID_DoesNotDeleteOutsideDir(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "jobs")
	require.NoError(t, os.MkdirAll(dir, 0o700))

	// The file the traversal would target: filepath.Join(dir, "../sentinel.json").
	sentinel := filepath.Join(parent, "sentinel.json")
	require.NoError(t, os.WriteFile(sentinel, []byte("keep me"), 0o600))

	s, err := NewStore(Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })

	// Inject an already-expired entry whose id escapes the store directory.
	const traversalID = "../sentinel"
	s.mu.Lock()
	s.entries[traversalID] = &entry{
		id:        traversalID,
		state:     "done",
		startedAt: time.Now().Add(-time.Hour),
		expiresAt: time.Now().Add(-time.Minute), // already expired
		cancel:    func() {},
	}
	s.mu.Unlock()

	// Sanity check: the entry really is in the map, so the eviction branch runs.
	s.mu.RLock()
	_, present := s.entries[traversalID]
	s.mu.RUnlock()
	require.True(t, present, "entry must be in memory for Poll to reach the eviction branch")

	_, ok := s.Poll(traversalID)
	require.False(t, ok, "expired entry should be evicted from memory")

	s.mu.RLock()
	_, stillPresent := s.entries[traversalID]
	s.mu.RUnlock()
	require.False(t, stillPresent, "eviction must remove the entry from the map")

	_, statErr := os.Stat(sentinel)
	require.NoError(t, statErr, "a file outside the store dir must not be deleted by eviction")
}
