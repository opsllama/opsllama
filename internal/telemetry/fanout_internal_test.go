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

package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"
)

// stubHandler is a minimal slog.Handler whose Handle always returns handleErr
// and that records whether it was invoked.
type stubHandler struct {
	handleErr error
	called    *bool
}

func (s stubHandler) Enabled(context.Context, slog.Level) bool { return true }

func (s stubHandler) Handle(context.Context, slog.Record) error {
	if s.called != nil {
		*s.called = true
	}
	return s.handleErr
}

func (s stubHandler) WithAttrs([]slog.Attr) slog.Handler { return s }
func (s stubHandler) WithGroup(string) slog.Handler      { return s }

func newRecord() slog.Record {
	return slog.NewRecord(time.Time{}, slog.LevelInfo, "msg", 0)
}

// TestFanoutHandler_BestEffortErrorSwallowed asserts that a failing best-effort
// (downstream OTLP) handler does not cause Handle to return an error when the
// primary handler succeeds — preventing per-record stderr noise.
func TestFanoutHandler_BestEffortErrorSwallowed(t *testing.T) {
	var primaryCalled, bestEffortCalled bool
	f := fanoutHandler{
		primary:    []slog.Handler{stubHandler{handleErr: nil, called: &primaryCalled}},
		bestEffort: []slog.Handler{stubHandler{handleErr: errors.New("exporter down"), called: &bestEffortCalled}},
	}

	if err := f.Handle(context.Background(), newRecord()); err != nil {
		t.Fatalf("expected nil error when primary succeeds, got %v", err)
	}
	if !primaryCalled {
		t.Error("primary handler was not invoked")
	}
	if !bestEffortCalled {
		t.Error("best-effort handler was not invoked")
	}
}

// TestFanoutHandler_PrimaryErrorSurfaced asserts that a failure of the primary
// local handler is still returned to the caller.
func TestFanoutHandler_PrimaryErrorSurfaced(t *testing.T) {
	wantErr := errors.New("disk full")
	f := fanoutHandler{
		primary:    []slog.Handler{stubHandler{handleErr: wantErr}},
		bestEffort: []slog.Handler{stubHandler{handleErr: errors.New("exporter down")}},
	}

	if err := f.Handle(context.Background(), newRecord()); !errors.Is(err, wantErr) {
		t.Fatalf("expected primary error %v, got %v", wantErr, err)
	}
}
