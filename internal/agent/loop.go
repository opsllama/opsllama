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
	"time"

	ollamaapi "github.com/ollama/ollama/api"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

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
	Out            io.Writer
	EnableThinking bool
	LogToolBodies  bool
	RunID          string
	Logger         *slog.Logger
}

type runState struct {
	msgs  []ollamaapi.Message
	scope Scope
	am    *agentMetrics

	finalNotAloneRetried bool
	finalSchemaRetried   bool
	needsFinalTurn       bool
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

	var runSpan trace.Span
	if deps.Tracer != nil {
		ctx, runSpan = deps.Tracer.Start(ctx, "agent_run")
		defer runSpan.End()
	}

	budget := guard.NewBudget(cfg.Budget)

	am, err := newAgentMetrics(deps.Meter, client.Model())
	if err != nil {
		logger.WarnContext(ctx, "failed to initialise agent metrics; proceeding without instrumentation", "error", err)
		am, _ = newAgentMetrics(nil, client.Model())
	}
	defer func() {
		if closeErr := am.Close(); closeErr != nil {
			logger.WarnContext(ctx, "failed to unregister metrics callback", "error", closeErr)
		}
	}()
	am.setGauges(ctx, budget)

	state := &runState{
		msgs: []ollamaapi.Message{
			{Role: "system", Content: cfg.SystemPrompt},
			{Role: "user", Content: cfg.Task},
		},
		am: am,
	}

	for {
		report, done, err := state.iterate(ctx, cfg, client, reg, deps, budget, logger)
		if done {
			return report, err
		}
	}
}

func (s *runState) iterate(
	ctx context.Context,
	cfg RunConfig,
	client *ollama.Client,
	reg *tools.Registry,
	deps tools.Deps,
	budget *guard.Budget,
	logger *slog.Logger,
) (FinalReport, bool, error) {
	if r, exhausted := s.checkPreCallBudget(ctx, budget); exhausted {
		return r, true, nil
	}

	iterNum := budget.Iterations - 1
	var iterSpan trace.Span
	if deps.Tracer != nil {
		ctx, iterSpan = deps.Tracer.Start(ctx, fmt.Sprintf("iteration.%d", iterNum))
		defer iterSpan.End()
	}

	turn, terminal, err := s.callModel(ctx, client, reg, deps, budget, logger)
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

func (s *runState) checkPreCallBudget(ctx context.Context, budget *guard.Budget) (FinalReport, bool) {
	if err := budget.CheckWallClock(); err != nil {
		s.am.addBudgetExhausted(ctx, "wall_clock")
		return forceReport(StatusBudgetExhausted, err.Error(), s.scope), true
	}
	if err := budget.CheckIteration(); err != nil {
		s.am.addBudgetExhausted(ctx, "iterations")
		return forceReport(StatusBudgetExhausted, err.Error(), s.scope), true
	}
	s.am.addIteration(ctx)
	s.am.setGauges(ctx, budget)
	return FinalReport{}, false
}

func (s *runState) callModel(
	ctx context.Context,
	client *ollama.Client,
	reg *tools.Registry,
	deps tools.Deps,
	budget *guard.Budget,
	logger *slog.Logger,
) (ollama.TurnResult, *FinalReport, error) {
	isFinalTurn := s.needsFinalTurn
	s.needsFinalTurn = false

	var span trace.Span
	if deps.Tracer != nil {
		ctx, span = deps.Tracer.Start(ctx, "llm_call")
		defer span.End()
		span.SetAttributes(
			attribute.String("gen_ai.system", "ollama"),
			attribute.String("gen_ai.request.model", client.Model()),
		)
	}

	llmStart := time.Now()
	turn, err := client.Chat(ctx, s.msgs, reg, isFinalTurn)
	llmDur := time.Since(llmStart)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ollama.TurnResult{}, nil, err
		}
		s.am.recordLLMCall(ctx, llmDur, "error", 0)
		logger.ErrorContext(ctx, "ollama chat error", "error", err, "iteration", budget.Iterations)
		r := forceReport(StatusBlocked,
			fmt.Sprintf("Ollama returned an error: %v", err), s.scope)
		return ollama.TurnResult{}, &r, nil
	}
	s.am.recordLLMCall(ctx, llmDur, "success", turn.Usage.EvalCount)

	if span != nil {
		span.SetAttributes(
			attribute.Int("gen_ai.usage.input_tokens", turn.Usage.PromptEvalCount),
			attribute.Int("gen_ai.usage.output_tokens", turn.Usage.EvalCount),
		)
	}

	tokenErr := budget.AddTokens(turn.Usage.PromptEvalCount, turn.Usage.EvalCount)
	s.am.setGauges(ctx, budget)
	if tokenErr != nil {
		s.am.addBudgetExhausted(ctx, "context_tokens")
		r := forceReport(StatusBudgetExhausted, tokenErr.Error(), s.scope)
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

func (s *runState) appendNudgeForFinalReport(
	ctx context.Context, turn ollama.TurnResult, budget *guard.Budget, logger *slog.Logger,
) (FinalReport, bool) {
	if budget.IterationsRemaining() <= 0 {
		logger.WarnContext(ctx, "budget exhausted with no tool calls; synthesising forced report",
			"iteration", budget.Iterations)
		summary := runeHead(tools.ScrubRedact(turn.Message.Content), 512)
		if summary == "" {
			summary = "Budget exhausted before final_report was called."
		}
		return forceReport(StatusBudgetExhausted, summary, s.scope), true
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

func hasFinalReportCall(calls []ollamaapi.ToolCall) bool {
	for _, tc := range calls {
		if tc.Function.Name == finalReportTool {
			return true
		}
	}
	return false
}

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

const (
	attrToolOutcome    = "tool.outcome"
	attrToolDurationMs = "tool.duration_ms"
)

func setToolSpanAttrs(span trace.Span, outcome string, durMs int64) {
	if span != nil {
		span.SetAttributes(
			attribute.String(attrToolOutcome, outcome),
			attribute.Int64(attrToolDurationMs, durMs),
		)
	}
}

func (s *runState) runOneToolCall(
	ctx context.Context,
	tc ollamaapi.ToolCall,
	cfg RunConfig,
	reg *tools.Registry,
	deps tools.Deps,
	budget *guard.Budget,
	logger *slog.Logger,
) (tools.Envelope, *FinalReport, error) {
	toolLabel := tc.Function.Name
	rawName := runeHead(toolLabel, 128)
	if _, ok := reg.Lookup(toolLabel); !ok {
		toolLabel = "__unknown__"
	}

	var span trace.Span
	if deps.Tracer != nil {
		ctx, span = deps.Tracer.Start(ctx, "tool_call."+toolLabel)
		defer span.End()
		span.SetAttributes(
			attribute.String("tool.name", toolLabel),
			attribute.String("tool.raw_name", tools.ScrubRedact(rawName)),
		)
	}

	if err := budget.CheckToolCall(); err != nil {
		s.am.addBudgetExhausted(ctx, "tool_calls")
		r := forceReport(StatusBudgetExhausted, err.Error(), s.scope)
		setToolSpanAttrs(span, "budget_exhausted", 0)
		return tools.Envelope{}, &r, nil
	}

	rawArgs := rawArgsFor(tc)
	if cfg.LogToolBodies && logger.Enabled(ctx, slog.LevelDebug) {
		logger.DebugContext(ctx, "tool input",
			"tool_name", tc.Function.Name,
			"args", truncateLogBody(tools.ScrubRedact(string(rawArgs))),
		)
	}
	toolStart := time.Now()
	env, execErr := executeTool(ctx, tc.Function.Name, rawArgs, reg, deps)
	toolDur := time.Since(toolStart)
	if execErr != nil {
		setToolSpanAttrs(span, string(tools.OutcomeError), toolDur.Milliseconds())
		return tools.Envelope{}, nil, execErr
	}

	// Auto-poll: resolve async pending results when both OperationID and a
	// valid NextPollAfter are present. On malformed timestamps or missing
	// fields the pending envelope is returned unchanged (best-effort).
	//
	// origEnv is the tool's own output (OutcomePending for async tools). The
	// k8s_poll_operation calls — including the final resolving one — are recorded
	// and byte-counted inside resolvePending, so when polled is true we account
	// only origEnv here to avoid double-counting and misattributing the original
	// tool call as the post-poll result.
	origEnv := env
	var pollReport *FinalReport
	var polled bool
	env, pollReport, polled, execErr = s.resolvePending(ctx, env, reg, deps, budget)
	if execErr != nil {
		return tools.Envelope{}, nil, execErr
	}
	if pollReport != nil {
		// Auto-poll hit a terminal budget condition. The polls that ran were
		// already recorded/counted by resolvePending; record the original tool
		// execution (its own pending output) so it is not lost, then surface the
		// report. The byte error is ignored: the report already supersedes it.
		origBytes, _ := json.Marshal(origEnv)
		_ = budget.AddToolBytes(len(origBytes))
		setToolSpanAttrs(span, string(origEnv.Outcome), toolDur.Milliseconds())
		s.am.recordToolCall(ctx, toolLabel, string(origEnv.Outcome), toolDur, len(origBytes))
		s.am.setGauges(ctx, budget)
		return tools.Envelope{}, pollReport, nil
	}

	if cfg.LogToolBodies && logger.Enabled(ctx, slog.LevelDebug) {
		logger.DebugContext(ctx, "tool output",
			"tool_name", tc.Function.Name,
			"outcome", env.Outcome,
			"summary", tools.ScrubRedact(env.Summary),
			"data", truncateLogBody(tools.ScrubRedact(string(env.Data))),
		)
	}

	// The repeated-call breaker keys on the model-visible (final) outcome.
	preBreakerOutcome := env.Outcome
	env = applyRepeatedCallBreaker(env, tc, rawArgs, cfg, deps, budget)
	setToolSpanAttrs(span, string(env.Outcome), toolDur.Milliseconds())

	if env.Outcome == tools.OutcomeBreakerOpen {
		kind := "repeated-call"
		if preBreakerOutcome == tools.OutcomeBreakerOpen {
			kind = "dependency" // gobreaker opened inside the tool
		}
		s.am.addBreakerTrip(ctx, kind)
	}

	// Account the model's tool call once. When polling occurred, the poll calls
	// (including the final result now in env) were already recorded and counted
	// by resolvePending, so record origEnv's pending output and do not re-count
	// the final bytes. Without polling, origEnv == env and this is the normal
	// single tool-call accounting.
	recEnv := env
	if polled {
		recEnv = origEnv
	}
	recBytes, _ := json.Marshal(recEnv)
	toolBytesErr := budget.AddToolBytes(len(recBytes))
	s.am.recordToolCall(ctx, toolLabel, string(recEnv.Outcome), toolDur, len(recBytes))
	s.am.setGauges(ctx, budget)
	if toolBytesErr != nil {
		s.am.addBudgetExhausted(ctx, "tool_bytes")
		r := forceReport(StatusBudgetExhausted, toolBytesErr.Error(), s.scope)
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

// sleepUntil blocks until t is reached or ctx is cancelled. It uses the safe
// time.Timer stop-and-drain pattern to avoid goroutine leaks.
func sleepUntil(ctx context.Context, t time.Time) error {
	w := time.Until(t)
	if w <= 0 {
		return nil
	}
	timer := time.NewTimer(w)
	select {
	case <-ctx.Done():
		// Stop the timer and drain its channel if it already fired,
		// following the safe stop pattern for time.Timer.
		if !timer.Stop() {
			<-timer.C
		}
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// resolvePending attempts to poll k8s_poll_operation until env is no longer
// OutcomePending. Resolution is best-effort: the pending envelope is returned
// unchanged when OperationID or NextPollAfter is absent, or when NextPollAfter
// cannot be parsed. It is a no-op when env.Outcome is not OutcomePending.
//
// polled reports whether at least one k8s_poll_operation ran. Each poll (including
// the final resolving one) is recorded and byte-counted here, so when polled is
// true the caller must not re-count the returned envelope's bytes.
func (s *runState) resolvePending(
	ctx context.Context,
	env tools.Envelope,
	reg *tools.Registry,
	deps tools.Deps,
	budget *guard.Budget,
) (resolved tools.Envelope, report *FinalReport, polled bool, err error) {
	// If the poll tool is not registered (async disabled at runtime), return the
	// pending envelope unchanged rather than surfacing a spurious InvalidArgs error.
	if _, ok := reg.Lookup("k8s_poll_operation"); !ok {
		return env, nil, false, nil
	}
	for env.Outcome == tools.OutcomePending && env.NextPollAfter != nil && env.OperationID != nil {
		nextPoll, parseErr := time.Parse(time.RFC3339, *env.NextPollAfter)
		if parseErr != nil {
			break // malformed timestamp; surface pending envelope as-is
		}
		if serr := sleepUntil(ctx, nextPoll); serr != nil {
			return tools.Envelope{}, nil, polled, serr
		}
		if cerr := budget.CheckToolCall(); cerr != nil {
			s.am.addBudgetExhausted(ctx, "tool_calls")
			r := forceReport(StatusBudgetExhausted, cerr.Error(), s.scope)
			return tools.Envelope{}, &r, polled, nil
		}
		pollArgs, merr := json.Marshal(map[string]string{"operation_id": *env.OperationID})
		if merr != nil {
			return tools.Envelope{}, nil, polled, fmt.Errorf("marshal poll args: %w", merr)
		}
		var execErr error
		pollStart := time.Now()
		env, execErr = executeTool(ctx, "k8s_poll_operation", pollArgs, reg, deps)
		pollDur := time.Since(pollStart)
		if execErr != nil {
			return tools.Envelope{}, nil, polled, execErr
		}
		polled = true
		// Record each internal poll like any other tool call so polling time,
		// output bytes, and call counts are not hidden from telemetry.
		pollBytes, _ := json.Marshal(env)
		pollBytesErr := budget.AddToolBytes(len(pollBytes))
		s.am.recordToolCall(ctx, "k8s_poll_operation", string(env.Outcome), pollDur, len(pollBytes))
		s.am.setGauges(ctx, budget)
		if pollBytesErr != nil {
			s.am.addBudgetExhausted(ctx, "tool_bytes")
			r := forceReport(StatusBudgetExhausted, pollBytesErr.Error(), s.scope)
			return tools.Envelope{}, &r, polled, nil
		}
	}
	return env, nil, polled, nil
}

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

func handlePanic(ctx context.Context, name string, deps tools.Deps, r any) (tools.Envelope, error) {
	if rerr, ok := r.(error); ok && (errors.Is(rerr, context.Canceled) || errors.Is(rerr, context.DeadlineExceeded)) {
		return tools.Envelope{}, rerr
	}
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

func safeFormat(r any) (s string) {
	defer func() {
		if recover() != nil {
			s = fmt.Sprintf("<%T>", r)
		}
	}()
	return fmt.Sprintf("%v", r)
}

func rawArgsFor(tc ollamaapi.ToolCall) json.RawMessage {
	b, _ := json.Marshal(tc.Function.Arguments)
	return json.RawMessage(b)
}

const maxLogBodyBytes = 4096

func truncateLogBody(s string) string {
	if len(s) <= maxLogBodyBytes {
		return s
	}
	cut := maxLogBodyBytes
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + fmt.Sprintf("…[%d bytes truncated]", len(s)-cut)
}
