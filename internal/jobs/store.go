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

package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// JobFile is the on-disk representation of a job. It is exported so the CLI
// poll subcommand can deserialise it without importing the full Store type.
type JobFile struct {
	ID             string          `json:"id"`
	State          string          `json:"state"` // "running", "done", "failed"
	StartedAt      time.Time       `json:"started_at"`
	ExpiresAt      time.Time       `json:"expires_at"`
	PollIntervalNs int64           `json:"poll_interval_ns"`
	Result         *tools.Envelope `json:"result,omitempty"`
	Error          string          `json:"error,omitempty"`
}

type entry struct {
	mu           sync.Mutex
	id           string
	state        string
	startedAt    time.Time
	expiresAt    time.Time // zero while running; set to now+ttl when the job completes
	pollInterval time.Duration
	result       *tools.Envelope
	errStr       string
	cancel       context.CancelFunc
}

func (e *entry) snapshot() tools.AsyncJobSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	snap := tools.AsyncJobSnapshot{
		ID:    e.id,
		State: e.state,
		Error: e.errStr,
	}
	if e.result != nil {
		cp := *e.result
		snap.Result = &cp
	}
	if e.state == "running" {
		snap.NextPollAfter = time.Now().Add(e.pollInterval)
	}
	return snap
}

// Options configures a Store.
type Options struct {
	// Dir is where job JSON files are persisted. Created if absent.
	Dir string
	// TTL is how long completed jobs are kept before eviction. Default: 1 hour.
	TTL time.Duration
}

// Store is a thread-safe in-process async job store.
// It implements tools.AsyncJobStore.
type Store struct {
	mu      sync.RWMutex
	closed  bool           // set true by Close(); guarded by mu
	wg      sync.WaitGroup // tracks running job goroutines; waited on in Close
	entries map[string]*entry
	dir     string
	ttl     time.Duration
}

// NewStore creates a Store, ensures dir exists, and loads non-expired completed
// jobs from disk. Any job persisted with state "running" (i.e. from a crashed
// invocation) is treated as failed on reload.
func NewStore(opts Options) (*Store, error) {
	if opts.Dir == "" {
		return nil, fmt.Errorf("jobs: Dir must not be empty")
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	if err := os.MkdirAll(opts.Dir, 0o700); err != nil {
		return nil, err
	}

	s := &Store{
		entries: make(map[string]*entry),
		dir:     opts.Dir,
		ttl:     ttl,
	}
	s.loadFromDisk()
	return s, nil
}

// loadFromDisk reads *.json files from s.dir, skipping expired entries.
// Running entries from crashed runs are rewritten as failed with a fresh TTL.
func (s *Store) loadFromDisk() {
	matches, err := filepath.Glob(filepath.Join(s.dir, "*.json"))
	if err != nil {
		return
	}
	now := time.Now()
	for _, path := range matches {
		data, err := os.ReadFile(path) //nolint:gosec // path is from Glob under controlled dir
		if err != nil {
			continue
		}
		var jf JobFile
		if err := json.Unmarshal(data, &jf); err != nil {
			continue
		}
		// Evict completed jobs whose TTL has elapsed.
		// A zero ExpiresAt means the job was running when the process died; keep it
		// so we can rewrite it as failed below.
		if !jf.ExpiresAt.IsZero() && now.After(jf.ExpiresAt) {
			_ = os.Remove(path)
			continue
		}
		state := jf.State
		errStr := jf.Error
		if state == "running" {
			// Stale running job from a crashed process — mark as failed and
			// assign a fresh TTL so callers can still retrieve the error.
			state = "failed"
			errStr = "job interrupted by process restart"
			jf.State = state
			jf.Error = errStr
			jf.ExpiresAt = now.Add(s.ttl)
			if b, merr := json.Marshal(jf); merr == nil {
				_ = os.WriteFile(path, b, 0o600)
			}
		}
		e := &entry{
			id:           jf.ID,
			state:        state,
			startedAt:    jf.StartedAt,
			expiresAt:    jf.ExpiresAt,
			pollInterval: time.Duration(jf.PollIntervalNs),
			errStr:       errStr,
			result:       jf.Result,
			cancel:       func() { /* no-op: loaded entries are already complete; nothing to cancel */ },
		}
		s.entries[jf.ID] = e
	}
}

// Submit starts fn in a background goroutine and returns immediately.
// The returned id is an opaque UUID. nextPollAfter is time.Now()+interval.
// ExpiresAt is intentionally zero while the job is running; it is set to
// now+TTL when the goroutine finishes so the TTL only applies to completed jobs.
// The goroutine's context is derived from ctx so run-level cancellation
// propagates; Close() additionally cancels all per-job contexts.
func (s *Store) Submit(
	ctx context.Context,
	fn func(context.Context) (tools.Envelope, error),
	interval time.Duration,
) (id string, nextPollAfter time.Time, err error) {
	id = uuid.New().String()
	now := time.Now()

	// Derive the goroutine context from the caller's context so run-level
	// cancellation (timeout, SIGINT) propagates to background jobs. The
	// per-job cancel stored in e.cancel lets Close() stop individual jobs.
	if ctx == nil {
		ctx = context.Background()
	}
	goroutineCtx, cancel := context.WithCancel(ctx) //nolint:gosec // G118: cancel is stored in e.cancel and called by Close()

	e := &entry{
		id:        id,
		state:     "running",
		startedAt: now,
		// expiresAt is zero while running (TTL starts when the job completes)
		pollInterval: interval,
		cancel:       cancel,
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		return "", time.Time{}, fmt.Errorf("job store is closed")
	}
	s.entries[id] = e
	// Add before releasing the lock so Close()/wg.Wait() cannot return between
	// our Unlock and the goroutine launch — that would make Add race with Wait.
	s.wg.Add(1)
	s.mu.Unlock()

	// Persist initial state. If this fails the job cannot be recovered across
	// process restarts, so remove the in-memory entry and surface the error.
	if persistErr := s.persist(e); persistErr != nil {
		s.mu.Lock()
		delete(s.entries, id)
		s.mu.Unlock()
		cancel()
		s.wg.Done() // paired with the Add(1) above; goroutine will never run
		return "", time.Time{}, fmt.Errorf("persist initial job state: %w", persistErr)
	}

	go func() {
		defer s.wg.Done()

		result, fnErr := fn(goroutineCtx)

		e.mu.Lock()
		// Use fn's own return value as the source of truth. Context cancellation
		// can race with successful completion (Close() fires just as fn returns);
		// if fn returned nil error the result is valid regardless of ctx state.
		if fnErr != nil {
			e.state = "failed"
			e.errStr = fnErr.Error()
		} else {
			e.state = "done"
			e.result = &result
		}
		// Set the TTL now that the job is complete.
		e.expiresAt = time.Now().Add(s.ttl)
		e.mu.Unlock()

		_ = s.persist(e) // best-effort: job already ran in memory; log-loss is acceptable
	}()

	return id, now.Add(interval), nil
}

// Poll returns the current snapshot for id. ok is false when id is unknown or expired.
// Expired completed jobs are also removed from disk.
func (s *Store) Poll(id string) (tools.AsyncJobSnapshot, bool) {
	s.mu.RLock()
	e, ok := s.entries[id]
	s.mu.RUnlock()
	if !ok {
		return tools.AsyncJobSnapshot{}, false
	}
	e.mu.Lock()
	// Running jobs have a zero ExpiresAt and are never evicted by TTL here;
	// completed jobs are evicted once their TTL elapses.
	expired := !e.expiresAt.IsZero() && time.Now().After(e.expiresAt)
	e.mu.Unlock()
	if expired {
		s.mu.Lock()
		delete(s.entries, id)
		s.mu.Unlock()
		_ = os.Remove(filepath.Join(s.dir, id+".json"))
		return tools.AsyncJobSnapshot{}, false
	}
	return e.snapshot(), true
}

// Close cancels all running jobs and waits for their goroutines to exit.
// This ensures all goroutines have persisted their final state before the
// process continues. After Close returns, Submit will return an error.
func (s *Store) Close() {
	s.mu.Lock()
	s.closed = true // prevent new Submit calls from registering goroutines
	cancels := make([]context.CancelFunc, 0, len(s.entries))
	for _, e := range s.entries {
		e.mu.Lock()
		if e.state == "running" {
			cancels = append(cancels, e.cancel)
		}
		e.mu.Unlock()
	}
	s.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	s.wg.Wait() // wait for all goroutines to persist their final state
}

// persist writes e's current state to <dir>/<id>.json atomically via a
// temp-file rename, so a partial write (crash, disk full) cannot corrupt an
// existing file. It returns any I/O error so callers can decide whether to
// propagate or swallow it.
func (s *Store) persist(e *entry) error {
	e.mu.Lock()
	jf := JobFile{
		ID:             e.id,
		State:          e.state,
		StartedAt:      e.startedAt,
		ExpiresAt:      e.expiresAt,
		PollIntervalNs: int64(e.pollInterval),
		Result:         e.result,
		Error:          e.errStr,
	}
	e.mu.Unlock()

	data, err := json.Marshal(jf)
	if err != nil {
		return err
	}

	// Write to a temp file in the same directory, then rename atomically.
	tmp, err := os.CreateTemp(s.dir, "job-*.json.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write temp file: %w", firstErr(werr, cerr))
	}
	finalPath := filepath.Join(s.dir, e.id+".json")
	if renameErr := os.Rename(tmpPath, finalPath); renameErr != nil {
		// On Windows, os.Rename fails when the destination already exists
		// (typically EEXIST or ERROR_ACCESS_DENIED / os.IsPermission). Only
		// apply the remove+retry workaround for those cases; all other errors
		// are returned immediately.
		if !os.IsExist(renameErr) && !os.IsPermission(renameErr) {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("rename job file: %w", renameErr)
		}
		_ = os.Remove(finalPath)
		if retryErr := os.Rename(tmpPath, finalPath); retryErr != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf("rename job file: %w", retryErr)
		}
	}
	return nil
}

// firstErr returns the first non-nil error from a and b.
func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}
