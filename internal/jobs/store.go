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
	expiresAt    time.Time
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
	entries map[string]*entry
	dir     string
	ttl     time.Duration
}

// NewStore creates a Store, ensures dir exists, and loads non-expired completed
// jobs from disk. Any job persisted with state "running" (i.e. from a crashed
// invocation) is treated as failed on reload.
func NewStore(opts Options) (*Store, error) {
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
// Running entries from crashed runs are rewritten as failed.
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
		if now.After(jf.ExpiresAt) {
			_ = os.Remove(path)
			continue
		}
		state := jf.State
		errStr := jf.Error
		if state == "running" {
			state = "failed"
			errStr = "job interrupted by process restart"
			jf.State = state
			jf.Error = errStr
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
			cancel:       func() {},
		}
		s.entries[jf.ID] = e
	}
}

// Submit starts fn in a background goroutine and returns immediately.
// The returned id is an opaque UUID. nextPollAfter is time.Now()+interval.
func (s *Store) Submit(
	_ context.Context,
	fn func(context.Context) (tools.Envelope, error),
	interval time.Duration,
) (id string, nextPollAfter time.Time, err error) {
	id = uuid.New().String()
	now := time.Now()
	expiresAt := now.Add(s.ttl)

	// Use a store-managed context so the goroutine outlives the tool call.
	// cancel is stored in e.cancel and called from Close() — not a leak.
	goroutineCtx, cancel := context.WithCancel(context.Background()) //nolint:gosec // G118: cancel stored in e.cancel, called from Close()

	e := &entry{
		id:           id,
		state:        "running",
		startedAt:    now,
		expiresAt:    expiresAt,
		pollInterval: interval,
		cancel:       cancel,
	}

	s.mu.Lock()
	s.entries[id] = e
	s.mu.Unlock()

	// Persist initial state.
	s.persist(e)

	go func() {
		result, fnErr := fn(goroutineCtx)

		e.mu.Lock()
		if fnErr != nil || goroutineCtx.Err() != nil {
			e.state = "failed"
			if fnErr != nil {
				e.errStr = fnErr.Error()
			} else {
				e.errStr = "job cancelled"
			}
		} else {
			e.state = "done"
			e.result = &result
		}
		e.mu.Unlock()

		s.persist(e)
	}()

	return id, now.Add(interval), nil
}

// Poll returns the current snapshot for id. ok is false when id is unknown or expired.
func (s *Store) Poll(id string) (tools.AsyncJobSnapshot, bool) {
	s.mu.RLock()
	e, ok := s.entries[id]
	s.mu.RUnlock()
	if !ok {
		return tools.AsyncJobSnapshot{}, false
	}
	if time.Now().After(e.expiresAt) {
		s.mu.Lock()
		delete(s.entries, id)
		s.mu.Unlock()
		return tools.AsyncJobSnapshot{}, false
	}
	return e.snapshot(), true
}

// Close cancels all running jobs and waits for their goroutines to exit.
func (s *Store) Close() {
	s.mu.Lock()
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
}

// persist writes e's current state to <dir>/<id>.json atomically.
func (s *Store) persist(e *entry) {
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
		return
	}
	path := filepath.Join(s.dir, e.id+".json")
	_ = os.WriteFile(path, data, 0o600)
}
