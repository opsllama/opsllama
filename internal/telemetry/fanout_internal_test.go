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
// and that records whether it was invoked. When disabled is true, Enabled
// reports false so Handle is skipped by the fan-out.
type stubHandler struct {
	handleErr error
	called    *bool
	disabled  bool
}

func (s stubHandler) Enabled(context.Context, slog.Level) bool { return !s.disabled }

func (s stubHandler) Handle(context.Context, slog.Record) error {
	if s.called != nil {
		*s.called = true
	}
	return s.handleErr
}

func (s stubHandler) WithAttrs([]slog.Attr) slog.Handler { return s }
func (s stubHandler) WithGroup(string) slog.Handler      { return s }

// recordingHandler captures the attrs and group propagated to it via WithAttrs
// and WithGroup, so tests can assert that fan-out reaches a given handler set.
type recordingHandler struct {
	attrs []slog.Attr
	group string
}

func (r recordingHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (r recordingHandler) Handle(context.Context, slog.Record) error { return nil }

func (r recordingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	merged := append(append([]slog.Attr{}, r.attrs...), attrs...)
	return recordingHandler{attrs: merged, group: r.group}
}

func (r recordingHandler) WithGroup(name string) slog.Handler {
	return recordingHandler{attrs: r.attrs, group: name}
}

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

// TestFanoutHandler_Enabled reports true when any handler in either set is
// enabled, and false only when every handler is disabled.
func TestFanoutHandler_Enabled(t *testing.T) {
	tests := []struct {
		name       string
		primary    bool
		bestEffort bool
		want       bool
	}{
		{"primary enabled", true, false, true},
		{"only best-effort enabled", false, true, true},
		{"none enabled", false, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := fanoutHandler{
				primary:    []slog.Handler{stubHandler{disabled: !tc.primary}},
				bestEffort: []slog.Handler{stubHandler{disabled: !tc.bestEffort}},
			}
			if got := f.Enabled(context.Background(), slog.LevelInfo); got != tc.want {
				t.Errorf("Enabled = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestFanoutHandler_SkipsDisabledHandlers asserts that Handle does not invoke a
// handler whose Enabled reports false, in either set.
func TestFanoutHandler_SkipsDisabledHandlers(t *testing.T) {
	var primaryCalled, bestEffortCalled bool
	f := fanoutHandler{
		primary:    []slog.Handler{stubHandler{disabled: true, called: &primaryCalled}},
		bestEffort: []slog.Handler{stubHandler{disabled: true, called: &bestEffortCalled}},
	}

	if err := f.Handle(context.Background(), newRecord()); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if primaryCalled {
		t.Error("disabled primary handler should not be invoked")
	}
	if bestEffortCalled {
		t.Error("disabled best-effort handler should not be invoked")
	}
}

// TestFanoutHandler_WithAttrs_AppliesToBothSets asserts that WithAttrs fans out
// to both the primary and best-effort handler sets, so OTLP log records keep
// logger-scoped attributes. A regression applying attrs to only one set fails.
func TestFanoutHandler_WithAttrs_AppliesToBothSets(t *testing.T) {
	f := fanoutHandler{
		primary:    []slog.Handler{recordingHandler{}},
		bestEffort: []slog.Handler{recordingHandler{}},
	}

	attrs := []slog.Attr{slog.String("service", "opsllama")}
	got, ok := f.WithAttrs(attrs).(fanoutHandler)
	if !ok {
		t.Fatalf("WithAttrs did not return a fanoutHandler")
	}

	assertAttr := func(set string, hs []slog.Handler) {
		if len(hs) != 1 {
			t.Fatalf("%s: expected 1 handler, got %d", set, len(hs))
		}
		rh, ok := hs[0].(recordingHandler)
		if !ok {
			t.Fatalf("%s: handler is not a recordingHandler", set)
		}
		if len(rh.attrs) != 1 || rh.attrs[0].Key != "service" {
			t.Errorf("%s: expected attr 'service' to be applied, got %v", set, rh.attrs)
		}
	}
	assertAttr("primary", got.primary)
	assertAttr("bestEffort", got.bestEffort)
}

// TestFanoutHandler_WithGroup_AppliesToBothSets asserts that WithGroup fans out
// to both the primary and best-effort handler sets, so OTLP logger groups are
// preserved. A regression applying the group to only one set fails.
func TestFanoutHandler_WithGroup_AppliesToBothSets(t *testing.T) {
	f := fanoutHandler{
		primary:    []slog.Handler{recordingHandler{}},
		bestEffort: []slog.Handler{recordingHandler{}},
	}

	got, ok := f.WithGroup("req").(fanoutHandler)
	if !ok {
		t.Fatalf("WithGroup did not return a fanoutHandler")
	}

	assertGroup := func(set string, hs []slog.Handler) {
		if len(hs) != 1 {
			t.Fatalf("%s: expected 1 handler, got %d", set, len(hs))
		}
		rh, ok := hs[0].(recordingHandler)
		if !ok {
			t.Fatalf("%s: handler is not a recordingHandler", set)
		}
		if rh.group != "req" {
			t.Errorf("%s: expected group 'req' to be applied, got %q", set, rh.group)
		}
	}
	assertGroup("primary", got.primary)
	assertGroup("bestEffort", got.bestEffort)
}
