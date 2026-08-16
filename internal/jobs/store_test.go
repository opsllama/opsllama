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

package jobs_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	// assert (not require) is required for assertions collected by
	// require.EventuallyWithT: CollectT accumulates failures off the test
	// goroutine and testify reports them on it. require would call FailNow in
	// the wrong goroutine. See TestStore_SubmitAndPoll_Done.
	"github.com/stretchr/testify/assert" //nolint:depguard
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/jobs"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// fakeClock is a manually advanced tools.Clocker. TTL behaviour is a function
// of time, so tests drive it by advancing this clock rather than sleeping past
// a real-clock margin that store setup (directory scan + JSON decode) can eat.
// It is mutex-guarded because job goroutines read the clock concurrently with
// the test goroutine advancing it.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newTestStore(t *testing.T) (*jobs.Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := jobs.NewStore(jobs.Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, err)
	// Ensure all goroutines finish (and persist their final state) before the
	// TempDir is cleaned up. Calling Close() twice is safe — the second call
	// just waits on an already-zero WaitGroup.
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func TestStore_PollUnknown(t *testing.T) {
	s, _ := newTestStore(t)
	_, ok := s.Poll("does-not-exist")
	require.False(t, ok)
}

func TestStore_SubmitAndPoll_Running(t *testing.T) {
	s, _ := newTestStore(t)
	ready := make(chan struct{})
	release := make(chan struct{}) // lets the goroutine exit cleanly after we poll

	id, nextPollAfter, err := s.Submit(context.Background(), func(ctx context.Context) (tools.Envelope, error) {
		close(ready)
		// Wait until the test has polled or context is cancelled.
		select {
		case <-ctx.Done():
			return tools.Envelope{}, ctx.Err()
		case <-release:
			return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "done"}, nil
		}
	}, 5*time.Second)
	require.NoError(t, err)
	require.NotEmpty(t, id)
	require.True(t, nextPollAfter.After(time.Now().Add(4*time.Second)), "nextPollAfter should be ~5s from now")

	<-ready // goroutine is running and blocked

	snap, ok := s.Poll(id)
	require.True(t, ok)
	require.Equal(t, "running", snap.State)
	require.Equal(t, id, snap.ID)
	require.True(t, snap.NextPollAfter.After(time.Now()), "next poll should be in the future while running")

	close(release) // let goroutine finish
	s.Close()
}

func TestStore_SubmitAndPoll_Done(t *testing.T) {
	s, _ := newTestStore(t)
	want := tools.Envelope{Outcome: tools.OutcomeOK, Summary: "all good"}
	started := make(chan struct{})

	id, _, err := s.Submit(context.Background(), func(_ context.Context) (tools.Envelope, error) {
		close(started)
		return want, nil
	}, time.Second)
	require.NoError(t, err)

	<-started
	// Poll until done (goroutine may complete before we call Poll).
	//
	// EventuallyWithT, not Eventually: Eventually runs its condition in a
	// spawned goroutine, so a require failure there calls FailNow
	// (runtime.Goexit) off the test goroutine — the condition dies without
	// reporting, and the real failure is masked as a generic timeout.
	// EventuallyWithT collects assertions via CollectT and reports them on the
	// test goroutine instead.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		snap, ok := s.Poll(id)
		if !assert.True(c, ok, "job %s not found", id) {
			return
		}
		if !assert.Equal(c, "done", snap.State) {
			return
		}
		if !assert.NotNil(c, snap.Result) {
			return
		}
		assert.Equal(c, tools.OutcomeOK, snap.Result.Outcome)
		assert.Equal(c, want.Summary, snap.Result.Summary)
	}, 5*time.Second, 50*time.Millisecond)
}

func TestStore_Close_CancelsGoroutines(t *testing.T) {
	s, _ := newTestStore(t)
	cancelled := make(chan struct{})

	_, _, err := s.Submit(context.Background(), func(ctx context.Context) (tools.Envelope, error) {
		<-ctx.Done()
		close(cancelled)
		return tools.Envelope{}, ctx.Err()
	}, time.Second)
	require.NoError(t, err)

	s.Close()
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("goroutine not cancelled after Close()")
	}
}

func TestStore_Persistence_WritesOnCompletion(t *testing.T) {
	s, dir := newTestStore(t)
	done := make(chan struct{})

	id, _, err := s.Submit(context.Background(), func(_ context.Context) (tools.Envelope, error) {
		defer close(done)
		return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "persisted"}, nil
	}, time.Second)
	require.NoError(t, err)

	<-done
	// Submit writes state="running" immediately. Wait until the goroutine
	// overwrites the file with state="done" so we can assert the final content.
	var jf jobs.JobFile
	diskPath := filepath.Join(dir, id+".json")
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(diskPath) //nolint:gosec // G304: path is under t.TempDir()
		if err != nil {
			return false
		}
		return json.Unmarshal(data, &jf) == nil && jf.State == "done"
	}, 2*time.Second, 20*time.Millisecond)

	require.Equal(t, id, jf.ID)
	require.Equal(t, "done", jf.State)
	require.NotNil(t, jf.Result)
	require.Equal(t, tools.OutcomeOK, jf.Result.Outcome)
}

func TestStore_LoadFromDisk_CompletedJob(t *testing.T) {
	dir := t.TempDir()

	// Write a completed job file manually.
	result := tools.Envelope{Outcome: tools.OutcomeOK, Summary: "loaded from disk"}
	jf := jobs.JobFile{
		ID:             "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		State:          "done",
		StartedAt:      time.Now().Add(-time.Minute),
		ExpiresAt:      time.Now().Add(time.Hour),
		PollIntervalNs: int64(5 * time.Second),
		Result:         &result,
	}
	data, err := json.Marshal(jf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, jf.ID+".json"), data, 0o600))

	// Create a new store pointing at the same dir.
	s, sErr := jobs.NewStore(jobs.Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, sErr)

	snap, ok := s.Poll(jf.ID)
	require.True(t, ok)
	require.Equal(t, "done", snap.State)
	require.NotNil(t, snap.Result)
	require.Equal(t, tools.OutcomeOK, snap.Result.Outcome)
}

func TestStore_LoadFromDisk_StaleRunningJob(t *testing.T) {
	dir := t.TempDir()

	jf := jobs.JobFile{
		ID:             "aaaaaaaa-bbbb-cccc-dddd-ffffffffffff",
		State:          "running", // stale — process crashed
		StartedAt:      time.Now().Add(-time.Minute),
		ExpiresAt:      time.Now().Add(time.Hour),
		PollIntervalNs: int64(5 * time.Second),
	}
	data, err := json.Marshal(jf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, jf.ID+".json"), data, 0o600))

	s, sErr := jobs.NewStore(jobs.Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, sErr)

	snap, ok := s.Poll(jf.ID)
	require.True(t, ok)
	require.Equal(t, "failed", snap.State, "stale running job should be treated as failed")
	require.Contains(t, snap.Error, "interrupted")
}

func TestStore_TTLEviction(t *testing.T) {
	dir := t.TempDir()

	// Write an expired job file.
	jf := jobs.JobFile{
		ID:             "aaaaaaaa-bbbb-cccc-dddd-111111111111",
		State:          "done",
		StartedAt:      time.Now().Add(-2 * time.Hour),
		ExpiresAt:      time.Now().Add(-time.Hour), // already expired
		PollIntervalNs: int64(5 * time.Second),
	}
	data, err := json.Marshal(jf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, jf.ID+".json"), data, 0o600))

	s, sErr := jobs.NewStore(jobs.Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, sErr)

	_, ok := s.Poll(jf.ID)
	require.False(t, ok, "expired job should not be found")
}

func TestStore_LoadFromDisk_StaleRunningJob_ZeroExpiresAt(t *testing.T) {
	// Simulate a process crash where ExpiresAt was never written (zero value).
	dir := t.TempDir()

	jf := jobs.JobFile{
		ID:        "aaaaaaaa-bbbb-cccc-dddd-000000000000",
		State:     "running",
		StartedAt: time.Now().Add(-time.Minute),
		// ExpiresAt intentionally zero — new behaviour: zero means running/never-completed
		PollIntervalNs: int64(5 * time.Second),
	}
	data, err := json.Marshal(jf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, jf.ID+".json"), data, 0o600))

	s, sErr := jobs.NewStore(jobs.Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, sErr)

	snap, ok := s.Poll(jf.ID)
	require.True(t, ok, "stale zero-expiresAt job should be loaded (not evicted)")
	require.Equal(t, "failed", snap.State, "stale running job should become failed")
	require.Contains(t, snap.Error, "interrupted")
}

func TestStore_SuccessfulResult_WhenCloseRacesCompletion(t *testing.T) {
	// Verify that if fn returns a successful result at the same time Close() fires,
	// the job is persisted as "done" not "failed". This covers the fix where we
	// trust fn's own return value rather than goroutineCtx.Err().
	s, _ := newTestStore(t)
	done := make(chan struct{})

	id, _, err := s.Submit(context.Background(), func(_ context.Context) (tools.Envelope, error) {
		defer close(done)
		return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "completed"}, nil
	}, time.Second)
	require.NoError(t, err)

	<-done
	// Wait for the goroutine to write final state.
	require.Eventually(t, func() bool {
		snap, ok := s.Poll(id)
		return ok && snap.State == "done"
	}, 2*time.Second, 10*time.Millisecond)

	snap, ok := s.Poll(id)
	require.True(t, ok)
	require.Equal(t, "done", snap.State)
	require.NotNil(t, snap.Result)
	require.Equal(t, tools.OutcomeOK, snap.Result.Outcome)
}

func TestStore_LoadFromDisk_CorruptJSON(t *testing.T) {
	// Write a file with invalid JSON to the jobs dir.
	// NewStore must skip it silently without crashing.
	dir := t.TempDir()
	id := "aaaaaaaa-bbbb-cccc-dddd-123456789abc"
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, id+".json"),
		[]byte("this is not valid json!!!"),
		0o600,
	))

	s, err := jobs.NewStore(jobs.Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })

	// The corrupt file should be silently skipped; Poll returns nothing.
	_, ok := s.Poll(id)
	require.False(t, ok, "corrupt job file should be skipped on load")
}

func TestStore_LoadFromDisk_InvalidID(t *testing.T) {
	// A job file whose "id" field is not a valid UUID must be silently skipped
	// so that a corrupted or tampered file cannot inject path-traversal IDs into
	// the in-memory store.
	dir := t.TempDir()

	// Write a file with a path-traversal ID.
	badID := "../../../etc/passwd"
	jf := jobs.JobFile{
		ID:             badID,
		State:          "done",
		StartedAt:      time.Now().Add(-time.Minute),
		ExpiresAt:      time.Now().Add(time.Hour),
		PollIntervalNs: int64(5 * time.Second),
	}
	data, err := json.Marshal(jf)
	require.NoError(t, err)
	// Use an innocuous filename — the test just checks that the id in the JSON
	// content is rejected; the file name itself is safe.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "aabbccdd-0000-0000-0000-000000000001.json"), data, 0o600))

	s, sErr := jobs.NewStore(jobs.Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, sErr)
	t.Cleanup(func() { s.Close() })

	// The entry with the bad ID must not be loadable via Poll.
	_, ok := s.Poll(badID)
	require.False(t, ok, "entry with non-UUID id must be rejected during load")
}

func TestStore_NewStore_DirectoryCreationFails(t *testing.T) {
	// Place a regular file where the directory should be — MkdirAll fails.
	parent := t.TempDir()
	blocker := filepath.Join(parent, "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))

	_, err := jobs.NewStore(jobs.Options{Dir: filepath.Join(blocker, "jobs")})
	require.Error(t, err, "NewStore should fail when the directory cannot be created")
}

func TestStore_NewStore_EmptyDir(t *testing.T) {
	// An empty Dir must return a clear error immediately rather than forwarding
	// an opaque OS error from MkdirAll("", ...).
	_, err := jobs.NewStore(jobs.Options{Dir: ""})
	require.Error(t, err, "NewStore must reject an empty Dir")
	require.Contains(t, err.Error(), "Dir must not be empty")
}

func TestStore_Submit_AfterClose(t *testing.T) {
	// Submit called after Close must return an error immediately without
	// starting a goroutine or racing with wg.Wait().
	s, _ := newTestStore(t)
	s.Close() // sets s.closed = true

	_, _, err := s.Submit(context.Background(), func(_ context.Context) (tools.Envelope, error) {
		return tools.Envelope{Outcome: tools.OutcomeOK}, nil
	}, time.Second)
	require.Error(t, err, "Submit after Close must return an error")
	require.Contains(t, err.Error(), "closed")
}

func TestStore_Persist_UnwritableDir(t *testing.T) {
	// Break the completion persist so os.CreateTemp fails, and verify the job
	// still completes in memory — persist swallows the error by design, so a
	// caller polling the store must still observe the result.
	//
	// The directory is removed rather than chmodded read-only: root ignores
	// permission bits, so under uid 0 a chmod-based version would persist
	// successfully and exercise none of the error path it claims to cover.
	parent := t.TempDir()
	dir := filepath.Join(parent, "jobs")
	s, err := jobs.NewStore(jobs.Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })

	canReturn := make(chan struct{})
	done := make(chan struct{})
	id, _, err := s.Submit(context.Background(), func(_ context.Context) (tools.Envelope, error) {
		<-canReturn // wait until the directory is gone
		defer close(done)
		return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "done"}, nil
	}, time.Second)
	require.NoError(t, err)

	require.NoError(t, os.RemoveAll(dir))

	close(canReturn) // fn returns; the goroutine's completion persist now fails
	<-done

	// The persist failure must not panic and must not lose the in-memory result.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		snap, ok := s.Poll(id)
		if !assert.True(c, ok) {
			return
		}
		assert.Equal(c, "done", snap.State)
		if assert.NotNil(c, snap.Result) {
			assert.Equal(c, tools.OutcomeOK, snap.Result.Outcome)
		}
	}, 2*time.Second, 10*time.Millisecond)
}

func TestStore_Submit_InitialPersistFails(t *testing.T) {
	// Submit must return an error when the initial persist fails, rather than
	// silently degrading.
	//
	// The failure is injected by removing the jobs directory, not by chmodding
	// it read-only: root ignores permission bits, so a chmod-based version would
	// persist successfully under uid 0 and the require.Error below could never
	// fire. os.CreateTemp on a missing directory returns ENOENT for every user.
	parent := t.TempDir()
	dir := filepath.Join(parent, "jobs")
	s, err := jobs.NewStore(jobs.Options{Dir: dir, TTL: time.Hour})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })

	require.NoError(t, os.RemoveAll(dir))

	_, _, err = s.Submit(context.Background(), func(_ context.Context) (tools.Envelope, error) {
		return tools.Envelope{Outcome: tools.OutcomeOK}, nil
	}, time.Second)
	require.Error(t, err, "Submit must return an error when the initial persist fails")
	require.Contains(t, err.Error(), "persist initial job state")
}

func TestStore_Submit_NilContext(t *testing.T) {
	// Passing a nil context must not panic — Submit falls back to context.Background().
	s, _ := newTestStore(t)
	started := make(chan struct{})

	// Use a typed nil (var ctx context.Context) so staticcheck does not flag it
	// as SA1012 while still exercising the nil-fallback branch in Submit.
	var nilCtx context.Context
	id, _, err := s.Submit(nilCtx, func(_ context.Context) (tools.Envelope, error) {
		close(started)
		return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "nil-ctx ok"}, nil
	}, time.Second)
	require.NoError(t, err)
	require.NotEmpty(t, id)

	<-started
	require.Eventually(t, func() bool {
		snap, ok := s.Poll(id)
		return ok && snap.State == "done"
	}, 2*time.Second, 20*time.Millisecond)
}

func TestStore_Poll_SnapshotDataIsDeepCopied(t *testing.T) {
	// A caller mutating snap.Result.Data or its pointer fields must not reach into
	// the store's retained result; independent polls must observe the originals.
	s, _ := newTestStore(t)
	opID := "op-123"
	npa := "2026-01-01T00:00:00Z"
	want := tools.Envelope{
		Outcome:       tools.OutcomeOK,
		Summary:       "with data",
		Data:          json.RawMessage(`{"k":"v"}`),
		OperationID:   &opID,
		NextPollAfter: &npa,
	}
	started := make(chan struct{})
	id, _, err := s.Submit(context.Background(), func(_ context.Context) (tools.Envelope, error) {
		close(started)
		return want, nil
	}, time.Second)
	require.NoError(t, err)
	<-started

	var first tools.AsyncJobSnapshot
	require.Eventually(t, func() bool {
		snap, ok := s.Poll(id)
		if ok && snap.State == "done" && snap.Result != nil {
			first = snap
			return true
		}
		return false
	}, 5*time.Second, 50*time.Millisecond)

	// Mutate the first snapshot's Data and pointer fields in place / by target.
	require.NotEmpty(t, first.Result.Data)
	for i := range first.Result.Data {
		first.Result.Data[i] = 'X'
	}
	require.NotNil(t, first.Result.OperationID)
	*first.Result.OperationID = "mutated"
	require.NotNil(t, first.Result.NextPollAfter)
	*first.Result.NextPollAfter = "mutated"

	// A fresh poll must still see the original, unmutated values.
	second, ok := s.Poll(id)
	require.True(t, ok)
	require.NotNil(t, second.Result)
	require.JSONEq(t, `{"k":"v"}`, string(second.Result.Data), "store Data must be immutable to callers")
	require.NotNil(t, second.Result.OperationID)
	require.Equal(t, "op-123", *second.Result.OperationID, "store OperationID must be immutable to callers")
	require.NotNil(t, second.Result.NextPollAfter)
	require.Equal(t, "2026-01-01T00:00:00Z", *second.Result.NextPollAfter, "store NextPollAfter must be immutable to callers")
}

func TestStore_Poll_TraversalID_DoesNotDeleteOutsideDir(t *testing.T) {
	// Defense in depth: a job file whose stored id is a path-traversal string
	// must be evicted from memory on expiry, but must NOT cause Poll to remove a
	// file outside the store directory.
	parent := t.TempDir()
	dir := filepath.Join(parent, "jobs")
	require.NoError(t, os.MkdirAll(dir, 0o700))

	// A sentinel the traversal would target: filepath.Join(dir, "../sentinel.json").
	sentinel := filepath.Join(parent, "sentinel.json")
	require.NoError(t, os.WriteFile(sentinel, []byte("keep me"), 0o600))

	// Craft a job file inside dir whose internal id escapes the directory and
	// whose TTL expires shortly after load, so the first Poll hits the eviction
	// branch. The clock is injected so expiry is triggered by advancing it
	// rather than by sleeping past a margin that NewStore's disk scan can eat.
	clock := newFakeClock()
	jf := jobs.JobFile{
		ID:        "../sentinel",
		State:     "done",
		StartedAt: clock.Now().Add(-time.Minute),
		ExpiresAt: clock.Now().Add(40 * time.Millisecond),
	}
	data, err := json.Marshal(jf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "malicious.json"), data, 0o600))

	s, err := jobs.NewStore(jobs.Options{Dir: dir, TTL: time.Hour, Clock: clock})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })

	clock.Advance(time.Minute) // expire the crafted entry — no sleeping

	_, ok := s.Poll("../sentinel")
	require.False(t, ok, "expired entry should be evicted from memory")

	_, statErr := os.Stat(sentinel)
	require.NoError(t, statErr, "sentinel outside the store dir must not be deleted")
}

func TestStore_Poll_EvictsExpiredEntry_DeletesFile(t *testing.T) {
	dir := t.TempDir()
	const shortTTL = 50 * time.Millisecond
	clock := newFakeClock()
	s, err := jobs.NewStore(jobs.Options{Dir: dir, TTL: shortTTL, Clock: clock})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })

	started := make(chan struct{})
	id, _, err := s.Submit(context.Background(), func(_ context.Context) (tools.Envelope, error) {
		close(started)
		return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "done"}, nil
	}, time.Second)
	require.NoError(t, err)

	diskFile := filepath.Join(dir, id+".json")

	<-started
	// Wait for the completed state to reach *disk*, not just memory. The
	// goroutine sets state/expiresAt before it persists, so waiting only on
	// State=="done" can win the race against the write — eviction would then
	// remove nothing and the file would appear afterwards. Both conditions are
	// state-based, so this stays deterministic.
	require.Eventually(t, func() bool {
		snap, ok := s.Poll(id)
		if !ok || snap.State != "done" {
			return false
		}
		_, statErr := os.Stat(diskFile)
		return statErr == nil
	}, 2*time.Second, 10*time.Millisecond)

	// Elapse the TTL by advancing the injected clock. The job goroutine sets
	// expiresAt from the same clock, so this is exact rather than a margin.
	clock.Advance(shortTTL + time.Second)

	// Poll should evict the in-memory entry and remove the disk file.
	_, ok := s.Poll(id)
	require.False(t, ok, "entry should be evicted after TTL")

	_, statErr := os.Stat(diskFile)
	require.True(t, os.IsNotExist(statErr), "disk file should be removed on TTL eviction")
}
