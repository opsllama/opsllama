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

package tools_test

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

type hintTool struct {
	hint int
}

func (hintTool) Name() string                                    { return "hint_tool" }
func (hintTool) Description() string                             { return "hint_tool" }
func (hintTool) Schema() json.RawMessage                         { return json.RawMessage(`{}`) }
func (hintTool) Validate(json.RawMessage) (any, *tools.Envelope) { return struct{}{}, nil }
func (hintTool) Execute(context.Context, any, tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{}, nil
}
func (t hintTool) MaxOutputHint() int { return t.hint }

type plainTool struct{}

func (plainTool) Name() string                                    { return "plain" }
func (plainTool) Description() string                             { return "plain" }
func (plainTool) Schema() json.RawMessage                         { return json.RawMessage(`{}`) }
func (plainTool) Validate(json.RawMessage) (any, *tools.Envelope) { return struct{}{}, nil }
func (plainTool) Execute(context.Context, any, tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{}, nil
}

func logHint(maxLogBytes int) int {
	b := maxLogBytes
	if b <= 0 {
		b = 256 * 1024
	}
	// Admission bound: the raw cap the log tool enforces, plus envelope
	// overhead. Deliberately not the compounded scrub/JSON worst case — see
	// logOutputHintBytes and #461.
	return b + 4096
}

func TestMaxOutputHint(t *testing.T) {
	require.Equal(t, 0, tools.MaxOutputHint(plainTool{}))
	require.Equal(t, 64*1024, tools.MaxOutputHint(hintTool{hint: 64 * 1024}))
}

func TestEffectiveMaxOutputHint(t *testing.T) {
	t.Run("returns zero when tool does not implement MaxOutputHinter", func(t *testing.T) {
		require.Equal(t, 0, tools.EffectiveMaxOutputHint(plainTool{}, tools.Deps{}))
	})

	t.Run("raises truncated hint using MaxToolBytes", func(t *testing.T) {
		deps := tools.Deps{Limits: tools.Limits{MaxToolBytes: 200 * 1024}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryTruncated}, deps)
		require.Equal(t, 200*1024+4096, got)
	})

	t.Run("log hint uses default MaxLogBytes when unset", func(t *testing.T) {
		got := tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryLog}, tools.Deps{})
		require.Equal(t, logHint(0), got)
	})

	t.Run("raises log hint using MaxLogBytes", func(t *testing.T) {
		deps := tools.Deps{Limits: tools.Limits{MaxLogBytes: 400 * 1024}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryLog}, deps)
		require.Equal(t, logHint(400*1024), got)
	})

	t.Run("log hint stays admissible against the default tool budget", func(t *testing.T) {
		// Regression guard for #461. The hint is reserved up front by
		// Budget.TryReserveToolBytes, so pre-paying for the compounded
		// scrub-expansion and JSON-escaping worst cases (~13.7x the raw cap)
		// pushed it past the entire 512 KiB budget and the tool could never run.
		// Scrub/escape overflow is caught after execution by Budget.AddToolBytes.
		deps := tools.Deps{Limits: tools.Limits{MaxLogBytes: 256 * 1024}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryLog}, deps)
		require.Equal(t, 256*1024+4096, got)
		require.LessOrEqual(t, got, 512*1024, "must fit guard.DefaultBudget().MaxToolBytes")
	})

	t.Run("log hint ignores MaxToolBytes", func(t *testing.T) {
		deps := tools.Deps{Limits: tools.Limits{MaxLogBytes: 256 * 1024, MaxToolBytes: 64 * 1024}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryLog}, deps)
		require.Equal(t, logHint(256*1024), got)
	})

	t.Run("lowers truncated hint when MaxToolBytes is below static default", func(t *testing.T) {
		deps := tools.Deps{Limits: tools.Limits{MaxToolBytes: 32 * 1024, MaxLogBytes: 64 * 1024}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryTruncated}, deps)
		require.Equal(t, 32*1024+4096, got)
	})

	t.Run("returns zero for truncated hint when MaxToolBytes is unset", func(t *testing.T) {
		require.Equal(t, 0, tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryTruncated}, tools.Deps{}))
		deps := tools.Deps{Limits: tools.Limits{MaxLogBytes: 256 * 1024}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryTruncated}, deps)
		require.Equal(t, 0, got)
	})

	t.Run("keeps static log hint when MaxLogBytes matches default cap", func(t *testing.T) {
		deps := tools.Deps{Limits: tools.Limits{MaxLogBytes: 256 * 1024}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryLog}, deps)
		require.Equal(t, logHint(256*1024), got)
	})

	t.Run("lowers log hint when MaxLogBytes is below static default", func(t *testing.T) {
		deps := tools.Deps{Limits: tools.Limits{MaxLogBytes: 128 * 1024}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryLog}, deps)
		require.Equal(t, logHint(128*1024), got)
	})

	t.Run("truncated hint clamps overflow to MaxInt", func(t *testing.T) {
		deps := tools.Deps{Limits: tools.Limits{MaxToolBytes: math.MaxInt}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryTruncated}, deps)
		require.Equal(t, math.MaxInt, got)
	})

	t.Run("truncated hint clamps tiny MaxToolBytes to TruncateForModel minimum", func(t *testing.T) {
		deps := tools.Deps{Limits: tools.Limits{MaxToolBytes: 2}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: tools.OutputHintCategoryTruncated}, deps)
		require.Equal(t, 4+4096, got)
	})

	t.Run("numeric hint is not inflated by runtime limits", func(t *testing.T) {
		deps := tools.Deps{Limits: tools.Limits{MaxToolBytes: 200 * 1024, MaxLogBytes: 400 * 1024}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: 50 * 1024}, deps)
		require.Equal(t, 50*1024, got)
	})

	t.Run("unknown negative hint treated as unset", func(t *testing.T) {
		require.Equal(t, 0, tools.EffectiveMaxOutputHint(hintTool{hint: -99}, tools.Deps{}))
	})

	t.Run("numeric hint equal to old truncated marker is not remapped", func(t *testing.T) {
		const legacyMarker = 96 * 1024
		deps := tools.Deps{Limits: tools.Limits{MaxToolBytes: 32 * 1024}}
		got := tools.EffectiveMaxOutputHint(hintTool{hint: legacyMarker}, deps)
		require.Equal(t, legacyMarker, got)
	})
}
