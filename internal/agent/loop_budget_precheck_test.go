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

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

type budgetPrecheckStub struct {
	name     string
	hint     int
	validate func(json.RawMessage) (any, *tools.Envelope)
	execute  func(context.Context, any, tools.Deps) (tools.Envelope, error)
}

func (s budgetPrecheckStub) Name() string            { return s.name }
func (s budgetPrecheckStub) Description() string     { return s.name }
func (s budgetPrecheckStub) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (s budgetPrecheckStub) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	if s.validate != nil {
		return s.validate(raw)
	}
	return raw, nil
}
func (s budgetPrecheckStub) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if s.execute == nil {
		return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "done"}, nil
	}
	return s.execute(ctx, args, deps)
}
func (s budgetPrecheckStub) MaxOutputHint() int { return s.hint }

type budgetPrecheckNoHintStub struct {
	name     string
	validate func(json.RawMessage) (any, *tools.Envelope)
	execute  func(context.Context, any, tools.Deps) (tools.Envelope, error)
}

func (s budgetPrecheckNoHintStub) Name() string            { return s.name }
func (s budgetPrecheckNoHintStub) Description() string     { return s.name }
func (s budgetPrecheckNoHintStub) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (s budgetPrecheckNoHintStub) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	if s.validate != nil {
		return s.validate(raw)
	}
	return raw, nil
}
func (s budgetPrecheckNoHintStub) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if s.execute == nil {
		return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "done"}, nil
	}
	return s.execute(ctx, args, deps)
}

func TestExecuteTool_PreExecutionBudgetCheck(t *testing.T) {
	ctx := context.Background()

	t.Run("skips expensive tool when budget insufficient", func(t *testing.T) {
		reg := tools.NewRegistry()
		executed := false
		reg.Register(budgetPrecheckStub{
			name: "expensive_tool",
			hint: 50,
			execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				executed = true
				return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "should not run"}, nil
			},
		})
		budget := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 100})
		require.NoError(t, budget.AddToolBytes(60))

		env, _, err := executeTool(ctx, "expensive_tool", json.RawMessage(`{}`), reg, tools.Deps{}, budget)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeBudgetExhausted, env.Outcome)
		assert.Contains(t, env.Summary, "skipped")
		assert.False(t, executed)
	})

	t.Run("executes when budget is sufficient", func(t *testing.T) {
		reg := tools.NewRegistry()
		executed := false
		reg.Register(budgetPrecheckStub{
			name: "affordable_tool",
			hint: 20,
			execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				executed = true
				return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "ran"}, nil
			},
		})
		budget := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 100})
		require.NoError(t, budget.AddToolBytes(60))

		env, _, err := executeTool(ctx, "affordable_tool", json.RawMessage(`{}`), reg, tools.Deps{}, budget)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeOK, env.Outcome)
		assert.True(t, executed)
	})

	t.Run("reservation prevents a second hinted tool from over-committing the budget", func(t *testing.T) {
		reg := tools.NewRegistry()
		reg.Register(budgetPrecheckStub{
			name: "hinted_tool",
			hint: 60,
			execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "ran"}, nil
			},
		})
		budget := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 100})

		// First call reserves 60 bytes and is not released (simulating an in-flight
		// tool within a parallel batch whose finalize has not run yet).
		env1, reserved1, err := executeTool(ctx, "hinted_tool", json.RawMessage(`{}`), reg, tools.Deps{}, budget)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeOK, env1.Outcome)
		assert.Equal(t, 60, reserved1)

		// Second call sees only 40 bytes remaining (100-60 reserved) < 60 hint, so
		// it is skipped rather than over-committing.
		env2, reserved2, err := executeTool(ctx, "hinted_tool", json.RawMessage(`{}`), reg, tools.Deps{}, budget)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeBudgetExhausted, env2.Outcome)
		assert.Equal(t, 0, reserved2)

		// Releasing the first reservation frees the budget for a later call.
		budget.ReleaseToolBytes(reserved1)
		env3, _, err := executeTool(ctx, "hinted_tool", json.RawMessage(`{}`), reg, tools.Deps{}, budget)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeOK, env3.Outcome)
	})

	t.Run("budget nil skips precheck even for hinted tools", func(t *testing.T) {
		reg := tools.NewRegistry()
		executed := false
		reg.Register(budgetPrecheckStub{
			name: "hinted_tool",
			hint: 1000,
			execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				executed = true
				return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "ran"}, nil
			},
		})
		budget := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 10})
		require.NoError(t, budget.AddToolBytes(9))

		env, _, err := executeTool(ctx, "hinted_tool", json.RawMessage(`{}`), reg, tools.Deps{}, nil)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeOK, env.Outcome)
		assert.True(t, executed)
	})

	t.Run("tools without MaxOutputHinter are unaffected", func(t *testing.T) {
		reg := tools.NewRegistry()
		executed := false
		reg.Register(budgetPrecheckNoHintStub{
			name: "plain_tool",
			execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				executed = true
				return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "ran"}, nil
			},
		})
		budget := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 10})
		require.NoError(t, budget.AddToolBytes(9))

		env, _, err := executeTool(ctx, "plain_tool", json.RawMessage(`{}`), reg, tools.Deps{}, budget)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeOK, env.Outcome)
		assert.True(t, executed)
	})

	t.Run("default budget allows log tool when hint fits", func(t *testing.T) {
		reg := tools.NewRegistry()
		executed := false
		reg.Register(budgetPrecheckStub{
			name: "log_tool",
			hint: tools.OutputHintCategoryLog,
			execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				executed = true
				return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "ran"}, nil
			},
		})
		const maxLogBytes = 16 * 1024
		budget := guard.NewBudget(guard.DefaultBudget())
		deps := tools.Deps{Limits: tools.Limits{MaxLogBytes: maxLogBytes, MaxToolBytes: 64 * 1024}}
		hint := tools.EffectiveMaxOutputHint(budgetPrecheckStub{name: "log_tool", hint: tools.OutputHintCategoryLog}, deps)
		require.LessOrEqual(t, hint, budget.ToolBytesRemaining())

		env, _, err := executeTool(ctx, "log_tool", json.RawMessage(`{}`), reg, deps, budget)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeOK, env.Outcome)
		assert.True(t, executed)
	})

	t.Run("executes when remaining budget covers log hint", func(t *testing.T) {
		reg := tools.NewRegistry()
		executed := false
		reg.Register(budgetPrecheckStub{
			name: "oversized_hint_tool",
			hint: tools.OutputHintCategoryLog,
			execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				executed = true
				return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "ran"}, nil
			},
		})
		deps := tools.Deps{Limits: tools.Limits{MaxLogBytes: 256 * 1024, MaxToolBytes: 64 * 1024}}
		hint := tools.EffectiveMaxOutputHint(budgetPrecheckStub{name: "oversized_hint_tool", hint: tools.OutputHintCategoryLog}, deps)
		budget := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: hint + 1024})

		env, _, err := executeTool(ctx, "oversized_hint_tool", json.RawMessage(`{}`), reg, deps, budget)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeOK, env.Outcome)
		assert.True(t, executed)
	})

	t.Run("executes log tool after partial budget use when remaining exceeds hint", func(t *testing.T) {
		reg := tools.NewRegistry()
		executed := false
		reg.Register(budgetPrecheckStub{
			name: "log_tool",
			hint: tools.OutputHintCategoryLog,
			execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				executed = true
				return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "ran"}, nil
			},
		})
		budget := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 1024 * 1024})
		deps := tools.Deps{Limits: tools.Limits{MaxLogBytes: 16 * 1024}}
		require.NoError(t, budget.AddToolBytes(100*1024))

		env, _, err := executeTool(ctx, "log_tool", json.RawMessage(`{}`), reg, deps, budget)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeOK, env.Outcome)
		assert.True(t, executed)
	})

	t.Run("skips log tool when remaining budget is below per-tool hint", func(t *testing.T) {
		reg := tools.NewRegistry()
		executed := false
		reg.Register(budgetPrecheckStub{
			name: "log_tool",
			hint: tools.OutputHintCategoryLog,
			execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				executed = true
				return tools.Envelope{Outcome: tools.OutcomeOK, Summary: "should not run"}, nil
			},
		})
		budget := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 1024 * 1024})
		deps := tools.Deps{Limits: tools.Limits{MaxLogBytes: 16 * 1024}}
		hint := tools.EffectiveMaxOutputHint(budgetPrecheckStub{name: "log_tool", hint: tools.OutputHintCategoryLog}, deps)
		require.NoError(t, budget.AddToolBytes(1024*1024-hint+1024))

		env, _, err := executeTool(ctx, "log_tool", json.RawMessage(`{}`), reg, deps, budget)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeBudgetExhausted, env.Outcome)
		assert.False(t, executed)
	})

	t.Run("validation errors still run before budget check", func(t *testing.T) {
		reg := tools.NewRegistry()
		executed := false
		reg.Register(budgetPrecheckStub{
			name: "invalid_tool",
			hint: 1000,
			validate: func(_ json.RawMessage) (any, *tools.Envelope) {
				return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "bad args"}
			},
			execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
				executed = true
				return tools.Envelope{}, errors.New("should not run")
			},
		})
		budget := guard.NewBudget(guard.BudgetConfig{MaxToolBytes: 10})

		env, _, err := executeTool(ctx, "invalid_tool", json.RawMessage(`{}`), reg, tools.Deps{}, budget)
		require.NoError(t, err)
		assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
		assert.False(t, executed)
	})
}
