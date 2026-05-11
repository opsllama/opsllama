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
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime/debug"

	ollamaapi "github.com/ollama/ollama/api"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/ollama"
	"github.com/devops-thiago/opsllama/internal/tools"
	"github.com/devops-thiago/opsllama/internal/tools/preflight"
)

const finalReportTool = "final_report"
const targetPreflightTool = "target_preflight"

// RunConfig configures a single agent run.
type RunConfig struct {
	Task           string
	SystemPrompt   string
	Budget         guard.BudgetConfig
	JSONOutput     bool
	Out            io.Writer // human output; defaults to os.Stdout
	EnableThinking bool
	RunID          string
	Logger         *slog.Logger
}

// runState holds the mutable per-loop bookkeeping for a single Run() call.
// Bundled into a struct so the iteration helpers can be method-receivers
// without long parameter lists.
type runState struct {
	msgs  []ollamaapi.Message
	scope Scope

	// Two independent retry budgets for the two distinct final_report
	// failure modes, so a model that hits one still gets a retry on the other.
	finalNotAloneRetried bool // final_report was not the only call in the turn
	finalSchemaRetried   bool // final_report had a schema-invalid payload

	// needsFinalTurn signals that the NEXT model call should have
	// isFinalTurn=true so thinking is enabled for the synthesis turn.
	needsFinalTurn bool
}

// Run executes the bounded SRE agent loop and returns the final report.
// It returns a context.Canceled error directly if the user cancelled.
func Run(
	ctx context.Context,
	cfg RunConfig,
	client *ollama.Client,
	reg *tools.Registry,
	deps tools.Deps,
) (FinalReport, error) {
	if cfg.Out == nil {
		cfg.Out = os.Stdout
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
		if cfg.RunID != "" {
			logger = logger.With("run_id", cfg.RunID)
		}
	}

	budget := guard.NewBudget(cfg.Budget)

	state := &runState{
		msgs: []ollamaapi.Message{
			{Role: "system", Content: cfg.SystemPrompt},
			{Role: "user", Content: cfg.Task},
		},
	}

	for {
		report, done, err := state.iterate(ctx, cfg, client, reg, deps, budget, logger)
		if done {
			return report, err
		}
	}
}

// iterate runs one cycle of the agent loop.
//
// Return semantics:
//   - (report, true,  nil) → terminate the run with this report
//   - (zero,   true,  err) → terminate the run with this error (caller-visible)
//   - (zero,   false, nil) → continue the loop (state has been updated)
func (s *runState) iterate(
	ctx context.Context,
	cfg RunConfig,
	client *ollama.Client,
	reg *tools.Registry,
	deps tools.Deps,
	budget *guard.Budget,
	logger *slog.Logger,
) (FinalReport, bool, error) {
	if r, exhausted := s.checkPreCallBudget(budget); exhausted {
		return r, true, nil
	}

	turn, terminal, err := s.callModel(ctx, client, reg, budget, logger)
	if err != nil {
		return FinalReport{}, true, err
	}
	if terminal != nil {
		return *terminal, true, nil
	}

	if len(turn.Message.ToolCalls) == 0 {
		if r, done := s.appendNudgeForFinalReport(ctx, turn, budget, logger); done {
			return r, true, nil
		}
		return FinalReport{}, false, nil
	}

	if hasFinalReportCall(turn.Message.ToolCalls) {
		report, done := s.handleFinalReport(ctx, turn, budget, logger)
		if done {
			return report, true, nil
		}
		return FinalReport{}, false, nil
	}

	r, done, err := s.executeToolBatch(ctx, turn, cfg, reg, deps, budget, logger)
	if done || err != nil {
		return r, true, err
	}
	return FinalReport{}, false, nil
}

// checkPreCallBudget enforces wall-clock and iteration limits before each
// model call. Returns (forceReport, true) when the budget is exhausted.
func (s *runState) checkPreCallBudget(budget *guard.Budget) (FinalReport, bool) {
	if err := budget.CheckWallClock(); err != nil {
		return forceReport(StatusBudgetExhausted, err.Error(), s.scope), true
	}
	if err := budget.CheckIteration(); err != nil {
		return forceReport(StatusBudgetExhausted, err.Error(), s.scope), true
	}
	return FinalReport{}, false
}

// callModel issues one chat turn and accounts for tokens.
//
// Return semantics:
//   - (turn, nil,         nil) → continue normally
//   - (zero, *report,     nil) → terminal report (e.g. blocked / budget exhausted)
//   - (zero, nil,         err) → propagate ctx error to caller
func (s *runState) callModel(
	ctx context.Context,
	client *ollama.Client,
	reg *tools.Registry,
	budget *guard.Budget,
	logger *slog.Logger,
) (ollama.TurnResult, *FinalReport, error) {
	isFinalTurn := s.needsFinalTurn
	s.needsFinalTurn = false

	turn, err := client.Chat(ctx, s.msgs, reg, isFinalTurn)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ollama.TurnResult{}, nil, err
		}
		logger.ErrorContext(ctx, "ollama chat error", "error", err, "iteration", budget.Iterations)
		r := forceReport(StatusBlocked,
			fmt.Sprintf("Ollama returned an error: %v", err), s.scope)
		return ollama.TurnResult{}, &r, nil
	}
	if err := budget.AddTokens(turn.Usage.PromptEvalCount, turn.Usage.EvalCount); err != nil {
		r := forceReport(StatusBudgetExhausted, err.Error(), s.scope)
		return ollama.TurnResult{}, &r, nil
	}

	logger.InfoContext(ctx, "agent turn",
		"iteration", budget.Iterations,
		"tool_calls", len(turn.Message.ToolCalls),
		"prompt_tokens", turn.Usage.PromptEvalCount,
		"eval_tokens", turn.Usage.EvalCount,
	)
	return turn, nil, nil
}

// appendNudgeForFinalReport handles the case where the model returned a
// plain text answer instead of calling any tool.
// If no iterations remain after this turn (i.e. this is the last one), it
// synthesises a forced report immediately rather than wasting the turn on a
// nudge that can never be honoured.
func (s *runState) appendNudgeForFinalReport(
	ctx context.Context, turn ollama.TurnResult, budget *guard.Budget, logger *slog.Logger,
) (FinalReport, bool) {
	if budget.IterationsRemaining() <= 0 {
		logger.WarnContext(ctx, "budget exhausted with no tool calls; synthesising forced report",
			"iteration", budget.Iterations)
		summary := tools.ScrubRedact(turn.Message.Content)
		if summary == "" {
			summary = "Budget exhausted before final_report was called."
		}
		r := forceReport(StatusBudgetExhausted, summary, s.scope)
		s.mergeScopeIntoReport(&r)
		return r, true
	}
	logger.WarnContext(ctx, "model produced no tool calls; nudging to use final_report",
		"iteration", budget.Iterations)
	s.msgs = append(s.msgs, turn.Message, ollamaapi.Message{
		Role:    "user",
		Content: "Please call the final_report tool to complete the session.",
	})
	s.needsFinalTurn = true
	return FinalReport{}, false
}

// hasFinalReportCall reports whether any tool call in the turn is final_report.
func hasFinalReportCall(calls []ollamaapi.ToolCall) bool {
	for _, tc := range calls {
		if tc.Function.Name == finalReportTool {
			return true
		}
	}
	return false
}

// handleFinalReport validates the model's final_report call, applying the two
// retry budgets (must-be-alone, schema-valid) and merging loop-scope into the
// returned report.
//
// Return semantics:
//   - (report, true)  → terminal report to return from Run()
//   - (zero,   false) → retry: state has been updated, continue the loop
func (s *runState) handleFinalReport(
	ctx context.Context, turn ollama.TurnResult, budget *guard.Budget, logger *slog.Logger,
) (FinalReport, bool) {
	if len(turn.Message.ToolCalls) != 1 {
		if r, force := s.retryFinalNotAlone(ctx, turn, budget, logger); force {
			return r, true
		}
		return FinalReport{}, false
	}

	rawArgs := rawArgsFor(turn.Message.ToolCalls[0])
	report, vErr := validateFinalReport(rawArgs)
	if vErr != nil {
		if r, force := s.retryFinalSchema(ctx, turn, vErr, budget, logger); force {
			return r, true
		}
		return FinalReport{}, false
	}

	s.mergeScopeIntoReport(&report)
	logger.InfoContext(ctx, "final_report accepted", "status", report.Status)
	return report, true
}

// retryFinalNotAlone handles the "final_report was sent with sibling tool
// calls" failure mode. Returns (report, true) to force-close on the second
// occurrence; otherwise queues a retry message and returns (zero, false).
func (s *runState) retryFinalNotAlone(
	ctx context.Context, turn ollama.TurnResult, budget *guard.Budget, logger *slog.Logger,
) (FinalReport, bool) {
	if s.finalNotAloneRetried {
		logger.WarnContext(ctx, "model repeatedly sent final_report with other tool calls; force-closing",
			"iteration", budget.Iterations)
		return forceReport(StatusInconclusive,
			"Model repeatedly sent final_report with other tool calls.", s.scope), true
	}
	s.finalNotAloneRetried = true
	logger.WarnContext(ctx, "final_report must be alone; retrying", "iteration", budget.Iterations)
	s.msgs = append(s.msgs, turn.Message, ollamaapi.Message{
		Role:    "user",
		Content: "final_report must be the only tool call in the turn. Please retry with only final_report.",
	})
	s.needsFinalTurn = true
	return FinalReport{}, false
}

// retryFinalSchema handles the "final_report payload didn't validate" failure
// mode. Returns (report, true) to force-close on the second occurrence;
// otherwise queues a retry message and returns (zero, false).
func (s *runState) retryFinalSchema(
	ctx context.Context, turn ollama.TurnResult, vErr error, budget *guard.Budget, logger *slog.Logger,
) (FinalReport, bool) {
	if s.finalSchemaRetried {
		logger.WarnContext(ctx, "final_report schema invalid after retry; force-closing",
			"error", vErr, "iteration", budget.Iterations)
		return forceReport(StatusInconclusive,
			fmt.Sprintf("final_report schema invalid after retry: %v", vErr), s.scope), true
	}
	s.finalSchemaRetried = true
	logger.WarnContext(ctx, "final_report schema validation failed; retrying",
		"error", vErr, "iteration", budget.Iterations)
	s.msgs = append(s.msgs, turn.Message, ollamaapi.Message{
		Role:    "user",
		Content: fmt.Sprintf("final_report schema validation failed: %v. Please fix and retry.", vErr),
	})
	s.needsFinalTurn = true
	return FinalReport{}, false
}

// mergeScopeIntoReport fills empty scope fields in the model's report from the
// loop's preflight-derived scope. Boolean availability fields are upgraded
// (loop=true overrides report=false) but never downgraded.
func (s *runState) mergeScopeIntoReport(report *FinalReport) {
	if report.Scope.Cluster == "" {
		report.Scope.Cluster = s.scope.Cluster
	}
	if report.Scope.Region == "" {
		report.Scope.Region = s.scope.Region
	}
	if report.Scope.Namespace == "" {
		report.Scope.Namespace = s.scope.Namespace
	}
	if !report.Scope.MetricsAvailable && s.scope.MetricsAvailable {
		report.Scope.MetricsAvailable = true
	}
	if !report.Scope.LogsAvailable && s.scope.LogsAvailable {
		report.Scope.LogsAvailable = true
	}
}

// executeToolBatch runs every tool call in the turn sequentially, applying
// the per-call breaker, byte accounting, scope updates, and audit logging.
//
// Return semantics:
//   - (report, true,  nil) → terminal (budget exhausted, etc.)
//   - (zero,   true,  err) → propagate ctx error
//   - (zero,   false, nil) → continue the loop (state mutated)
func (s *runState) executeToolBatch(
	ctx context.Context,
	turn ollama.TurnResult,
	cfg RunConfig,
	reg *tools.Registry,
	deps tools.Deps,
	budget *guard.Budget,
	logger *slog.Logger,
) (FinalReport, bool, error) {
	var toolResults []ollama.ToolResult
	for _, tc := range turn.Message.ToolCalls {
		env, terminal, err := s.runOneToolCall(ctx, tc, cfg, reg, deps, budget, logger)
		if err != nil {
			return FinalReport{}, true, err
		}
		if terminal != nil {
			return *terminal, true, nil
		}
		toolResults = append(toolResults, ollama.ToolResult{Envelope: env})
	}
	s.msgs = ollama.AppendAssistantAndToolResults(s.msgs, turn.Message, toolResults, false, cfg.EnableThinking)
	return FinalReport{}, false, nil
}

// runOneToolCall dispatches and post-processes a single tool call.
//
// Return semantics:
//   - (env, nil,      nil) → success, append to toolResults
//   - (zero, *report, nil) → terminal (budget exhausted)
//   - (zero, nil,     err) → propagate ctx error
func (s *runState) runOneToolCall(
	ctx context.Context,
	tc ollamaapi.ToolCall,
	cfg RunConfig,
	reg *tools.Registry,
	deps tools.Deps,
	budget *guard.Budget,
	logger *slog.Logger,
) (tools.Envelope, *FinalReport, error) {
	if err := budget.CheckToolCall(); err != nil {
		r := forceReport(StatusBudgetExhausted, err.Error(), s.scope)
		return tools.Envelope{}, &r, nil
	}

	rawArgs := rawArgsFor(tc)
	env, execErr := executeTool(ctx, tc.Function.Name, rawArgs, reg, deps)
	if execErr != nil {
		return tools.Envelope{}, nil, execErr
	}

	env = applyRepeatedCallBreaker(env, tc, rawArgs, cfg, deps, budget)

	envBytes, _ := json.Marshal(env)
	if err := budget.AddToolBytes(len(envBytes)); err != nil {
		r := forceReport(StatusBudgetExhausted, err.Error(), s.scope)
		return tools.Envelope{}, &r, nil
	}

	s.updateScopeFromTool(tc, env)

	logger.InfoContext(ctx, "tool executed",
		"tool_name", tc.Function.Name,
		"outcome", env.Outcome,
		"summary", tools.ScrubRedact(runeHead(env.Summary, 512)),
		"retryable", env.Retryable,
		"truncated", env.Truncated,
		"iteration", budget.Iterations,
	)
	return env, nil, nil
}

// applyRepeatedCallBreaker swaps the envelope for a synthetic
// OutcomeBreakerOpen one when the same call+outcome has been seen too often.
// Pure function so the breaker logic is independently testable.
func applyRepeatedCallBreaker(
	env tools.Envelope, tc ollamaapi.ToolCall, rawArgs json.RawMessage,
	cfg RunConfig, deps tools.Deps, budget *guard.Budget,
) tools.Envelope {
	errClass := string(env.Outcome)
	if env.Outcome == tools.OutcomeOK {
		errClass = ""
	}
	key := tools.EquivalentCallKey(tc.Function.Name, rawArgs, deps.Target, errClass)
	if !budget.RecordCallKey(key) {
		return env
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeBreakerOpen,
		Summary:   fmt.Sprintf("Repeated-action breaker opened for %q — same call+outcome seen more than %d times.", tc.Function.Name, cfg.Budget.MaxRepeatedKey),
		Retryable: false,
	}
}

// updateScopeFromTool mutates s.scope based on the most-recent tool result:
// target_preflight populates the canonical scope, and any successful log tool
// flips LogsAvailable=true.
func (s *runState) updateScopeFromTool(tc ollamaapi.ToolCall, env tools.Envelope) {
	if tc.Function.Name == targetPreflightTool && env.Outcome == tools.OutcomeOK && env.Data != nil {
		var pr preflight.Result
		if json.Unmarshal(env.Data, &pr) == nil {
			s.scope = Scope{
				Cluster:          pr.Cluster,
				Region:           pr.Region,
				Namespace:        pr.Namespace,
				MetricsAvailable: pr.MetricsAvailable,
			}
		}
	}
	if env.Outcome == tools.OutcomeOK && !s.scope.LogsAvailable {
		switch tc.Function.Name {
		case "k8s_get_pod_logs", "k8s_get_pod_restart_evidence":
			s.scope.LogsAvailable = true
		}
	}
}

// executeTool dispatches a single tool call and returns its Envelope.
// Validate errors and unknown tool names become Envelope results so the
// model can self-correct rather than crashing the loop.
// context.Canceled is returned as an error so the loop can bail immediately.
// Panics inside t.Validate and t.Execute are caught and converted to OutcomeError
// envelopes; panics in harness code (registry lookup, nil checks) propagate normally.
func executeTool(ctx context.Context, name string, raw json.RawMessage, reg *tools.Registry, deps tools.Deps) (tools.Envelope, error) {
	t, ok := reg.Lookup(name)
	if !ok {
		return tools.Envelope{
			Outcome:   tools.OutcomeInvalidArgs,
			Summary:   fmt.Sprintf("unknown tool %q", name),
			Error:     fmt.Sprintf("no tool named %q is registered", name),
			Retryable: false,
		}, nil
	}

	var (
		parsed    any
		failEnv   *tools.Envelope
		vEnv      tools.Envelope
		vErr      error
		vPanicked bool
	)
	func() {
		defer func() {
			if r := recover(); r != nil {
				vEnv, vErr = handlePanic(ctx, name, deps, r)
				vPanicked = true
			}
		}()
		parsed, failEnv = t.Validate(raw)
	}()
	if vPanicked {
		return vEnv, vErr
	}

	if failEnv != nil {
		return *failEnv, nil
	}
	// programming error: Validate returned (nil, nil)
	if parsed == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("tool %q Validate returned (nil, nil) — this is a bug", name),
			Retryable: false,
		}, nil
	}

	var env tools.Envelope
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				env, err = handlePanic(ctx, name, deps, r)
			}
		}()
		env, err = t.Execute(ctx, parsed, deps)
	}()
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return tools.Envelope{}, err
		}
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error(), Retryable: true}, nil
	}
	return env, nil
}

// handlePanic converts a recovered panic value into an (Envelope, error) pair.
// Context errors are re-propagated so the loop can bail; other panics become
// OutcomeError envelopes. The model-facing message includes only the type of
// the recovered value; formatted content (which may contain addresses or other
// internal state) is kept out of the model context and logged instead.
func handlePanic(ctx context.Context, name string, deps tools.Deps, r any) (tools.Envelope, error) {
	if rerr, ok := r.(error); ok && (errors.Is(rerr, context.Canceled) || errors.Is(rerr, context.DeadlineExceeded)) {
		return tools.Envelope{}, rerr
	}
	// Also bail if the context was already canceled when the panic fired, regardless
	// of what the panic value was (it may be a non-error string, integer, etc.).
	if err := ctx.Err(); err != nil {
		return tools.Envelope{}, err
	}
	panicVal := tools.ScrubRedact(runeHead(safeFormat(r), 512))
	lg := deps.Logger
	if lg == nil {
		lg = slog.Default()
	}
	lg.ErrorContext(ctx, "tool panicked", "tool_name", name, "panic", panicVal, "stack", string(debug.Stack()))
	msg := fmt.Sprintf("tool %q panicked (type: %T)", name, r)
	return tools.Envelope{
		Outcome:   tools.OutcomeError,
		Summary:   msg,
		Error:     msg,
		Retryable: false,
	}, nil
}

// runeHead returns s truncated to at most n runes, appending "…" if cut.
// It scans only up to n runes so it avoids allocating a full []rune slice.
func runeHead(s string, n int) string {
	count := 0
	for i := range s {
		if count == n {
			return s[:i] + "…"
		}
		count++
	}
	return s
}

// safeFormat converts a recovered panic value to a string without itself panicking.
// If the value's String()/Error() method panics, it falls back to the type name.
func safeFormat(r any) (s string) {
	defer func() {
		if rec := recover(); rec != nil {
			s = fmt.Sprintf("<%T>", r)
		}
	}()
	return fmt.Sprintf("%v", r)
}

// rawArgsFor extracts the raw JSON arguments from a tool call.
func rawArgsFor(tc ollamaapi.ToolCall) json.RawMessage {
	b, _ := json.Marshal(tc.Function.Arguments)
	return json.RawMessage(b)
}
