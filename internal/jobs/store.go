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
	"errors"
	"fmt"
	"io"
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

func (e *entry) snapshot(now time.Time) tools.AsyncJobSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	snap := tools.AsyncJobSnapshot{
		ID:    e.id,
		State: e.state,
		Error: e.errStr,
	}
	if e.result != nil {
		// Deep-copy every reference-typed field so a caller mutating the snapshot
		// cannot reach into the store's retained result (and so concurrent pollers
		// never share mutable state). cp := *e.result only copies the slice header
		// and pointer values, so Data, OperationID, and NextPollAfter are cloned.
		cp := *e.result
		if e.result.Data != nil {
			cp.Data = append(json.RawMessage(nil), e.result.Data...)
		}
		if e.result.OperationID != nil {
			v := *e.result.OperationID
			cp.OperationID = &v
		}
		if e.result.NextPollAfter != nil {
			v := *e.result.NextPollAfter
			cp.NextPollAfter = &v
		}
		snap.Result = &cp
	}
	if e.state == "running" {
		snap.NextPollAfter = now.Add(e.pollInterval)
	}
	return snap
}

// Options configures a Store.
type Options struct {
	// Dir is where job JSON files are persisted. Created if absent.
	Dir string
	// TTL is how long completed jobs are kept before eviction. Default: 1 hour.
	TTL time.Duration
	// Clock supplies the current time for TTL expiry and poll scheduling.
	// Defaults to tools.RealClocker{}. Injecting a clock lets tests drive TTL
	// behaviour deterministically instead of sleeping past real-clock margins.
	Clock tools.Clocker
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
	clock   tools.Clocker
}

// now returns the current time from the injected clock.
func (s *Store) now() time.Time { return s.clock.Now() }

// readFile reads a persisted job file. It is a package variable so tests can
// force a read failure for any user: the natural way to make a file unreadable
// is chmod 0o000, which uid 0 ignores, so a permission-based test silently
// stops testing anything when the suite runs as root.
var readFile = os.ReadFile

var _ tools.AsyncJobStore = (*Store)(nil)

// NewStore creates a Store, ensures dir exists, and loads non-expired completed
// jobs from disk. Any job persisted with state "running" (i.e. from a crashed
// invocation) is treated as failed on reload.
func NewStore(opts Options) (*Store, error) {
	if opts.Dir == "" {
		return nil, errors.New("jobs: Dir must not be empty")
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	if err := os.MkdirAll(opts.Dir, 0o700); err != nil {
		return nil, err
	}

	clock := opts.Clock
	if clock == nil {
		clock = tools.RealClocker{}
	}

	s := &Store{
		entries: make(map[string]*entry),
		dir:     opts.Dir,
		ttl:     ttl,
		clock:   clock,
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
	now := s.now()
	for _, path := range matches {
		if e := s.loadOneJob(path, now); e != nil {
			s.entries[e.id] = e
		}
	}
}

// loadOneJob reads, validates, and optionally repairs a single persisted job
// file. It returns nil if the file should be skipped (parse error, expired TTL,
// or invalid ID). Running entries from a crashed process are rewritten as failed
// before the entry is returned.
func (s *Store) loadOneJob(path string, now time.Time) *entry {
	data, err := readFile(path) //nolint:gosec // path is from Glob under controlled dir
	if err != nil {
		return nil
	}
	var jf JobFile
	if err := json.Unmarshal(data, &jf); err != nil {
		return nil
	}
	// Reject entries whose ID is not a valid UUID. Operation IDs are always
	// generated by uuid.New(), so a non-UUID ID indicates a corrupted or
	// tampered file that could otherwise trigger path traversal when its ID
	// is used to build file-system paths (e.g., in Poll's TTL eviction).
	if _, uuidErr := uuid.Parse(jf.ID); uuidErr != nil {
		return nil
	}
	// Evict completed jobs whose TTL has elapsed.
	// A zero ExpiresAt means the job was running when the process died; keep it
	// so we can rewrite it as failed below.
	if !jf.ExpiresAt.IsZero() && now.After(jf.ExpiresAt) {
		_ = os.Remove(path)
		return nil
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
	return &entry{
		id:           jf.ID,
		state:        state,
		startedAt:    jf.StartedAt,
		expiresAt:    jf.ExpiresAt,
		pollInterval: time.Duration(jf.PollIntervalNs),
		errStr:       errStr,
		result:       jf.Result,
		cancel:       func() { /* no-op: loaded entries are already complete; nothing to cancel */ },
	}
}

// Submit starts fn in a background goroutine and returns immediately.
// The returned id is an opaque UUID. nextPollAfter is now+interval.
// ExpiresAt is intentionally zero while the job is running; it is set to
// now+TTL when the goroutine finishes so the TTL only applies to completed jobs.
// The goroutine's context is derived from ctx so run-level cancellation
// propagates; Close() additionally cancels all per-job contexts.
func (s *Store) Submit(
	ctx context.Context,
	fn func(context.Context) (tools.Envelope, error),
	interval time.Duration,
) (id string, nextPollAfter time.Time, err error) {
	// Prevent zero/negative intervals from causing the agent auto-poll loop to
	// spin without waiting until the tool-call budget is exhausted.
	if interval <= 0 {
		interval = time.Second
	}
	id = uuid.New().String()
	now := s.now()

	// Derive the goroutine context from the caller's context so run-level
	// cancellation (timeout, SIGINT) propagates to background jobs. The
	// per-job cancel stored in e.cancel lets Close() stop individual jobs.
	if ctx == nil {
		ctx = context.Background()
	}
	goroutineCtx, cancel := context.WithCancel(ctx) //nolint:gosec // G118: cancel is deferred in the job goroutine and also stored in e.cancel for Close()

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
		return "", time.Time{}, errors.New("job store is closed")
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
		// Always release the per-job context when the goroutine exits, including
		// normal completion. Close() may cancel earlier via e.cancel; a second
		// cancel is a safe no-op.
		defer cancel()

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
		e.expiresAt = s.now().Add(s.ttl)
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
	expired := !e.expiresAt.IsZero() && s.now().After(e.expiresAt)
	e.mu.Unlock()
	if expired {
		s.mu.Lock()
		delete(s.entries, id)
		s.mu.Unlock()
		// Defense in depth: only touch the filesystem for a well-formed UUID id so
		// a crafted/non-UUID entry key (e.g. loaded from a malicious job file)
		// cannot escape s.dir via path traversal such as "../".
		if _, err := uuid.Parse(id); err == nil {
			_ = os.Remove(filepath.Join(s.dir, id+".json"))
		}
		return tools.AsyncJobSnapshot{}, false
	}
	return e.snapshot(s.now()), true
}

// Close cancels all running jobs and waits for their goroutines to exit.
// Each goroutine attempts to persist its final state before exiting, but that
// persist is best-effort and may fail (e.g. a read-only directory), so durable
// final state is not guaranteed. After Close returns, Submit will return an error.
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
	s.wg.Wait() // wait for all goroutines to exit (their final persist is best-effort)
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
	n, werr := tmp.Write(data)
	if werr == nil && n != len(data) {
		werr = io.ErrShortWrite
	}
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
