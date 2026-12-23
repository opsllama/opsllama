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
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/opsllama/opsllama/internal/audit"
	"github.com/opsllama/opsllama/internal/errwrap"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/tools"
	"github.com/opsllama/opsllama/internal/tools/cloudwatch"
	"github.com/opsllama/opsllama/internal/tools/preflight"
)

const (
	finalReportTool            = "final_report"
	targetPreflightTool        = "target_preflight"
	maxConsecutiveBreakerTurns = 2
)

// RunConfig configures a single agent run.
type RunConfig struct {
	Task         string
	SystemPrompt string
	Budget       guard.BudgetConfig
	JSONOutput   bool
	// Out receives turn progress lines (default os.Stderr). The final report
	// is rendered separately via Render so redirected stdout stays clean.
	Out                           io.Writer
	EnableThinking                bool
	LogToolBodies                 bool
	RunID                         string
	Logger                        *slog.Logger
	ContextSummarizationThreshold float64
	NoContextSummarization        bool
	Prewarm                       bool
}

type runState struct {
	cfg    RunConfig
	client llm.Client
	reg    *tools.Registry
	deps   tools.Deps
	budget *guard.Budget
	logger *slog.Logger

	msgs                   []llm.Message
	scope                  Scope
	am                     *agentMetrics
	toolCache              *toolResultCache
	toolCacheBatchMutation bool
	lastLLMMsgCount        int

	finalNotAloneRetried    bool
	finalSchemaRetried      bool
	needsFinalTurn          bool
	consecutiveBreakerTurns int
	executedTools           map[string]bool
	succeededTools          map[string]bool

	pendingToolBatch              *incrementalToolBatch
	incrementalToolResultsFlushed bool
	cancelPrewarmFn               context.CancelFunc
}

// Run executes the bounded SRE agent loop and returns the final report.
// It returns a context.Canceled error directly if the user cancelled.
func Run(
	ctx context.Context,
	cfg RunConfig,
	client llm.Client,
	reg *tools.Registry,
	deps tools.Deps,
) (FinalReport, error) {
	if cfg.Out == nil {
		cfg.Out = os.Stderr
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

	parentCtx := ctx
	if deadline, ok := budget.Deadline(); ok {
		var cancelDeadline context.CancelFunc
		ctx, cancelDeadline = context.WithDeadline(ctx, deadline)
		defer cancelDeadline()
	}

	var cancelPrewarm context.CancelFunc
	if cfg.Prewarm {
		var prewarmCtx context.Context
		prewarmCtx, cancelPrewarm = context.WithCancel(ctx)
		go func() {
			prewarmMsgs := []llm.Message{
				{Role: "system", Content: cfg.SystemPrompt},
				{Role: "user", Content: "acknowledge"},
			}
			logger.DebugContext(prewarmCtx, "starting async Ollama model pre-warming")
			_, err := client.Chat(prewarmCtx, prewarmMsgs, nil, false)
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					logger.DebugContext(prewarmCtx, "async Ollama model pre-warming failed", "error", err)
				} else {
					logger.DebugContext(prewarmCtx, "async Ollama model pre-warming cancelled")
				}
			} else {
				logger.DebugContext(prewarmCtx, "async Ollama model pre-warming completed successfully")
			}
		}()
		time.Sleep(10 * time.Millisecond)
	}

	am, err := newAgentMetrics(deps.Meter, client.Model(), deps.Audit)
	if err != nil {
		logger.WarnContext(ctx, "failed to initialise agent metrics; proceeding without instrumentation", "error", err)
		am, _ = newAgentMetrics(nil, client.Model(), deps.Audit)
	}
	defer func() {
		if closeErr := am.Close(); closeErr != nil {
			logger.WarnContext(ctx, "failed to unregister metrics callback", "error", closeErr)
		}
	}()
	am.setGauges(ctx, budget)

	state := &runState{
		cfg:    cfg,
		client: client,
		reg:    reg,
		deps:   deps,
		budget: budget,
		logger: logger,
		msgs: []llm.Message{
			{Role: "system", Content: cfg.SystemPrompt},
			{Role: "user", Content: cfg.Task},
		},
		am:              am,
		toolCache:       newToolResultCache(defaultToolCacheSize),
		executedTools:   make(map[string]bool),
		succeededTools:  make(map[string]bool),
		lastLLMMsgCount: 2,
		cancelPrewarmFn: cancelPrewarm,
	}
	defer state.cancelPrewarm()

	for {
		report, done, err := state.iterate(ctx)
		if done {
			if err != nil && errors.Is(err, context.DeadlineExceeded) && parentCtx.Err() == nil && ctx.Err() == context.DeadlineExceeded {
				state.am.addBudgetExhausted(parentCtx, "wall_clock")
				return forceReport(StatusBudgetExhausted, budget.WallClockError().Error(), state.scope), nil
			}
			return report, err
		}
	}
}

func (s *runState) iterate(ctx context.Context) (FinalReport, bool, error) {
	s.estimateActiveContextSize(ctx)

	if r, exhausted := s.checkPreCallBudget(ctx); exhausted {
		return r, true, nil
	}

	if !s.cfg.JSONOutput {
		_, _ = fmt.Fprintf(
			s.cfg.Out, "[turn %d/%d | %s / %s tokens]\n",
			s.budget.IterationCount()+1,
			s.cfg.Budget.MaxIterations,
			formatCommas(s.budget.ActiveContext()),
			formatCommas(s.cfg.Budget.MaxContextTokens),
		)
	}

	summarized, err := s.maybeSummarize(ctx)
	if err != nil {
		report, done, err := s.handleSummarizeError(ctx, err)
		if done || err != nil {
			return report, done, err
		}
	} else if summarized {
		return FinalReport{}, false, nil
	}

	iterNum := s.budget.IncrementIteration() - 1
	s.am.addIteration(ctx)
	s.am.setGauges(ctx, s.budget)

	var iterSpan trace.Span
	if s.deps.Tracer != nil {
		ctx, iterSpan = s.deps.Tracer.Start(ctx, fmt.Sprintf("iteration.%d", iterNum))
		defer iterSpan.End()
	}

	turn, terminal, err := s.callModel(ctx)
	if err != nil {
		return FinalReport{}, true, err
	}
	if terminal != nil {
		return *terminal, true, nil
	}

	return s.processModelTurn(ctx, turn)
}

func (s *runState) estimateActiveContextSize(ctx context.Context) {
	if s.lastLLMMsgCount <= 0 || len(s.msgs) <= s.lastLLMMsgCount {
		return
	}
	var newChars int
	for i := s.lastLLMMsgCount; i < len(s.msgs); i++ {
		newChars += len(s.msgs[i].Content)
	}
	estimatedNewTokens := int(float64(newChars) / 3.0)
	if estimatedNewTokens > 0 {
		s.budget.SetActiveContextSize(s.budget.ActiveContext() + estimatedNewTokens)
		s.am.setGauges(ctx, s.budget)
	}
}

func (s *runState) handleSummarizeError(ctx context.Context, err error) (FinalReport, bool, error) {
	var budgetErr *guard.BudgetError
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		if ctx.Err() != nil {
			return FinalReport{}, true, ctx.Err()
		}
		return FinalReport{}, true, err
	} else if errors.As(err, &budgetErr) {
		return forceReport(StatusBudgetExhausted, budgetErr.Error(), s.scope), true, nil
	}
	s.logger.WarnContext(ctx, "failed to summarise history; proceeding without compression", "error", err)
	return FinalReport{}, false, nil
}

func (s *runState) processModelTurn(
	ctx context.Context,
	turn llm.TurnResult,
) (FinalReport, bool, error) {
	if hasFinalReportCall(turn.Message.ToolCalls) {
		if batch := s.pendingToolBatch; batch != nil && batch.hasDispatchedOutcomes() {
			if calls := batch.executedCalls(turn.Message.ToolCalls); len(calls) > 0 {
				assistant := turn.Message
				assistant.ToolCalls = calls
				s.msgs = llm.AppendAssistantAndToolResults(
					s.msgs, assistant, batch.toolResults(calls), false, s.cfg.EnableThinking,
				)
				s.incrementalToolResultsFlushed = true
			}
		}
		s.pendingToolBatch = nil
	}

	if len(turn.Message.ToolCalls) == 0 {
		if r, done := s.appendNudgeForFinalReport(ctx, turn); done {
			return r, true, nil
		}
		return FinalReport{}, false, nil
	}

	if hasFinalReportCall(turn.Message.ToolCalls) {
		report, done := s.handleFinalReport(ctx, turn)
		if done {
			return report, true, nil
		}
		return FinalReport{}, false, nil
	}

	return s.executeToolBatch(ctx, turn)
}

// maybeSummarize triggers context summarization when the active context
// exceeds the configured threshold ratio. It is a no-op when summarization
// is disabled or no context limit is set.
func (s *runState) maybeSummarize(ctx context.Context) (bool, error) {
	if s.cfg.NoContextSummarization || s.cfg.Budget.MaxContextTokens <= 0 {
		return false, nil
	}
	thresholdRatio := s.cfg.ContextSummarizationThreshold
	if thresholdRatio <= 0 {
		thresholdRatio = 0.8
	}
	threshold := float64(s.cfg.Budget.MaxContextTokens) * thresholdRatio
	if float64(s.budget.ActiveContext()) < threshold {
		return false, nil
	}

	return s.maybeSummarizeHistory(ctx)
}

func (s *runState) maybeSummarizeHistory(ctx context.Context) (bool, error) {
	return s.summarizeHistory(ctx, true)
}

func (s *runState) checkPreCallBudget(ctx context.Context) (FinalReport, bool) {
	if err := s.budget.CheckWallClock(); err != nil {
		s.am.addBudgetExhausted(ctx, "wall_clock")
		return forceReport(StatusBudgetExhausted, err.Error(), s.scope), true
	}
	if s.cfg.Budget.MaxIterations > 0 && s.budget.IterationCount() >= s.cfg.Budget.MaxIterations {
		s.am.addBudgetExhausted(ctx, "iterations")
		return forceReport(StatusBudgetExhausted, fmt.Sprintf("budget: max iterations (%d) reached", s.cfg.Budget.MaxIterations), s.scope), true
	}
	if active := s.budget.ActiveContext(); s.cfg.NoContextSummarization && s.cfg.Budget.MaxContextTokens > 0 && active > s.cfg.Budget.MaxContextTokens {
		s.am.addBudgetExhausted(ctx, "context_tokens")
		return forceReport(StatusBudgetExhausted, fmt.Sprintf("budget: max context tokens (%d) exceeded (active: %d)", s.cfg.Budget.MaxContextTokens, active), s.scope), true
	}
	return FinalReport{}, false
}

func (s *runState) callModel(ctx context.Context) (llm.TurnResult, *FinalReport, error) {
	isFinalTurn := s.needsFinalTurn
	s.needsFinalTurn = false

	toolCtx := ctx
	var span trace.Span
	if s.deps.Tracer != nil {
		ctx, span = s.deps.Tracer.Start(ctx, "llm_call")
		defer span.End()
		span.SetAttributes(
			attribute.String("gen_ai.system", s.client.Backend()),
			attribute.String("gen_ai.request.model", s.client.Model()),
		)
	}

	s.pendingToolBatch = nil
	s.incrementalToolResultsFlushed = false
	var chatOpts llm.ChatOptions
	if !isFinalTurn && s.reg.Len() > 0 {
		batch := newIncrementalToolBatch(s, toolCtx)
		s.pendingToolBatch = batch
		chatOpts.OnToolCall = batch.onToolCall
		chatOpts.OnStreamChunk = batch.beginChunk
	}

	turn, err := s.chatWithTimingOpts(ctx, s.msgs, isFinalTurn, chatOpts)
	if err != nil {
		if batch := s.pendingToolBatch; batch != nil {
			batch.cancelTools()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return llm.TurnResult{}, nil, err
		}
		s.logger.ErrorContext(ctx, "ollama chat error", "backend", s.client.Backend(), "error", err, "iteration", s.budget.IterationCount())
		r := forceReport(StatusBlocked,
			fmt.Sprintf("%s returned an error: %v", backendDisplayName(s.client.Backend()), err), s.scope)
		return llm.TurnResult{}, &r, nil
	}

	if span != nil {
		span.SetAttributes(
			attribute.Int("gen_ai.usage.input_tokens", turn.Usage.PromptEvalCount),
			attribute.Int("gen_ai.usage.output_tokens", turn.Usage.EvalCount),
		)
	}

	tokenErr := s.budget.AddTokens(turn.Usage.PromptEvalCount, turn.Usage.EvalCount)
	s.am.setGauges(ctx, s.budget)
	if tokenErr != nil {
		return s.recoverAndRetryCallModel(ctx, isFinalTurn, tokenErr)
	}

	s.logger.InfoContext(
		ctx, "agent turn",
		"iteration", s.budget.IterationCount(),
		"tool_calls", len(turn.Message.ToolCalls),
		"prompt_tokens", turn.Usage.PromptEvalCount,
		"eval_tokens", turn.Usage.EvalCount,
	)
	if batch := s.pendingToolBatch; batch != nil {
		if terminal := batch.terminalReport(); terminal != nil {
			return turn, terminal, nil
		}
	}

	s.lastLLMMsgCount = len(s.msgs)
	return turn, nil, nil
}

func (s *runState) discardPendingToolBatch() {
	if batch := s.pendingToolBatch; batch != nil {
		batch.cancelTools()
		s.pendingToolBatch = nil
	}
	s.incrementalToolResultsFlushed = false
}

func (s *runState) recoverAndRetryCallModel(
	ctx context.Context,
	isFinalTurn bool,
	tokenErr error,
) (llm.TurnResult, *FinalReport, error) {
	s.discardPendingToolBatch()

	if s.cfg.NoContextSummarization || s.cfg.Budget.MaxContextTokens <= 0 {
		s.am.addBudgetExhausted(ctx, "context_tokens")
		r := forceReport(StatusBudgetExhausted, tokenErr.Error(), s.scope)
		return llm.TurnResult{}, &r, nil
	}

	s.logger.WarnContext(ctx, "context tokens exceeded; attempting history summarisation and retry", "used", s.budget.ActiveContext(), "max", s.cfg.Budget.MaxContextTokens)

	if !s.hasHistoryToSummarize() {
		s.logger.WarnContext(ctx, "no history available to summarize for recovery")
		s.am.addBudgetExhausted(ctx, "context_tokens")
		r := forceReport(StatusBudgetExhausted, tokenErr.Error(), s.scope)
		return llm.TurnResult{}, &r, nil
	}

	_, sumErr := s.summarizeHistory(ctx, false)
	if sumErr != nil {
		s.logger.WarnContext(ctx, "failed to summarise history during recovery", "error", sumErr)
		var budgetErr *guard.BudgetError
		if errors.Is(sumErr, context.Canceled) || errors.Is(sumErr, context.DeadlineExceeded) || ctx.Err() != nil {
			if ctx.Err() != nil {
				return llm.TurnResult{}, nil, ctx.Err()
			}
			return llm.TurnResult{}, nil, sumErr
		} else if errors.As(sumErr, &budgetErr) {
			r := forceReport(StatusBudgetExhausted, budgetErr.Error(), s.scope)
			return llm.TurnResult{}, &r, nil
		}
		s.am.addBudgetExhausted(ctx, "context_tokens")
		r := forceReport(StatusBudgetExhausted, tokenErr.Error(), s.scope)
		return llm.TurnResult{}, &r, nil
	}

	s.logger.InfoContext(ctx, "history summarised successfully; retrying agent turn", "iteration", s.budget.IterationCount())
	return s.retryCallModel(ctx, isFinalTurn)
}

func (s *runState) hasHistoryToSummarize() bool {
	for i := len(s.msgs) - 1; i >= 0; i-- {
		if s.msgs[i].Role == "assistant" {
			return i >= 2
		}
	}
	return false
}

func (s *runState) retryCallModel(ctx context.Context, isFinalTurn bool) (llm.TurnResult, *FinalReport, error) {
	turn, err := s.chatWithTiming(ctx, s.msgs, isFinalTurn)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return llm.TurnResult{}, nil, err
		}
		s.logger.ErrorContext(ctx, "ollama chat error on retry", "backend", s.client.Backend(), "error", err, "iteration", s.budget.IterationCount())
		r := forceReport(StatusBlocked, fmt.Sprintf("%s returned an error on retry: %v", backendDisplayName(s.client.Backend()), err), s.scope)
		return llm.TurnResult{}, &r, nil
	}

	tokenErr := s.budget.AddTokens(turn.Usage.PromptEvalCount, turn.Usage.EvalCount)
	s.am.setGauges(ctx, s.budget)
	if tokenErr != nil {
		s.am.addBudgetExhausted(ctx, "context_tokens")
		r := forceReport(StatusBudgetExhausted, tokenErr.Error(), s.scope)
		return llm.TurnResult{}, &r, nil
	}

	s.logger.InfoContext(
		ctx, "agent turn retry succeeded",
		"iteration", s.budget.IterationCount(),
		"tool_calls", len(turn.Message.ToolCalls),
		"prompt_tokens", turn.Usage.PromptEvalCount,
		"eval_tokens", turn.Usage.EvalCount,
	)
	s.lastLLMMsgCount = len(s.msgs)
	return turn, nil, nil
}

const rawToolCallParserHint = "Model emitted raw <tool_call> text instead of structured tool calls. Check your LLM runtime tool-calling parser/template configuration (e.g. --enable-auto-tool-choice / --tool-call-parser for vLLM, --jinja for llama.cpp, or a tool-capable model template)."

func (s *runState) appendNudgeForFinalReport(
	ctx context.Context, turn llm.TurnResult,
) (FinalReport, bool) {
	rawToolCall := llm.ContainsRawToolCallText(turn.Message.Content)
	if rawToolCall {
		s.logger.WarnContext(ctx, "model emitted raw <tool_call> text instead of structured tool calls; check runtime tool-call parser configuration",
			"backend", s.client.Backend(),
			"model", s.client.Model(),
			"iteration", s.budget.IterationCount())
	}
	if s.budget.IterationsRemaining() <= 0 {
		s.logger.WarnContext(ctx, "budget exhausted with no tool calls; synthesising forced report",
			"iteration", s.budget.IterationCount())
		var summary string
		if rawToolCall {
			summary = rawToolCallParserHint
		} else {
			summary = runeHead(tools.ScrubRedact(turn.Message.Content), 512)
			if summary == "" {
				summary = "Budget exhausted before final_report was called."
			}
		}
		return forceReport(StatusBudgetExhausted, summary, s.scope), true
	}
	if rawToolCall {
		s.msgs = append(s.msgs, turn.Message, llm.Message{
			Role:    "user",
			Content: "Raw <tool_call> text cannot be executed. Invoke tools via structured tool calls (or call final_report to complete the session). If structured tool calls are unavailable, check your runtime tool-call parser/template configuration.",
		})
		s.needsFinalTurn = true
		return FinalReport{}, false
	}
	s.logger.WarnContext(ctx, "model produced no tool calls; nudging to use final_report",
		"iteration", s.budget.IterationCount())
	s.msgs = append(s.msgs, turn.Message, llm.Message{
		Role:    "user",
		Content: "Please call the final_report tool to complete the session.",
	})
	s.needsFinalTurn = true
	return FinalReport{}, false
}

func hasFinalReportCall(calls []llm.ToolCall) bool {
	for _, tc := range calls {
		if tc.Name == finalReportTool {
			return true
		}
	}
	return false
}

func assistantMessageWithOnlyFinalReport(msg llm.Message) llm.Message {
	out := msg
	var onlyFinal []llm.ToolCall
	for _, tc := range msg.ToolCalls {
		if tc.Name == finalReportTool {
			onlyFinal = append(onlyFinal, tc)
		}
	}
	out.ToolCalls = onlyFinal
	return out
}

func (s *runState) handleFinalReport(
	ctx context.Context, turn llm.TurnResult,
) (FinalReport, bool) {
	if len(turn.Message.ToolCalls) != 1 {
		if r, force := s.retryFinalNotAlone(ctx, turn); force {
			return r, true
		}
		return FinalReport{}, false
	}

	rawArgs := rawArgsFor(turn.Message.ToolCalls[0])
	report, vErr := validateFinalReport(rawArgs)
	if vErr == nil {
		vErr = s.validateReportGrounding(report)
	}
	if vErr != nil {
		if r, force := s.retryFinalSchema(ctx, turn, vErr); force {
			return r, true
		}
		return FinalReport{}, false
	}

	s.mergeScopeIntoReport(&report)
	s.logger.InfoContext(ctx, "final_report accepted", "status", report.Status)
	return report, true
}

func (s *runState) validateReportGrounding(r FinalReport) error {
	for i, e := range r.Evidence {
		toolName := strings.TrimSpace(e.Tool)
		if !s.executedTools[toolName] {
			executed := make([]string, 0, len(s.executedTools))
			for name := range s.executedTools {
				executed = append(executed, name)
			}
			slices.Sort(executed)
			executedList := "none"
			if len(executed) > 0 {
				executedList = strings.Join(executed, ", ")
			}
			return fmt.Errorf("final_report validation: evidence[%d].tool %q was not executed in this session (executed: %s); cite only tools you called or move unconfirmed claims to hypotheses with confirm_by", i, toolName, executedList)
		}
	}

	if r.Status == StatusFindingsOnly || r.Status == StatusResolved {
		hasUsableObservation := false
		for _, e := range r.Evidence {
			if s.succeededTools[strings.TrimSpace(e.Tool)] {
				hasUsableObservation = true
				break
			}
		}
		if !hasUsableObservation {
			return fmt.Errorf("final_report validation: status %q requires at least one evidence item from a tool that succeeded (ok or not_found); use status blocked or inconclusive when tools failed", r.Status)
		}
	}

	if trafficBlackholeRe.MatchString(r.Summary) &&
		!s.succeededTools["k8s_get_workload_status"] &&
		!s.succeededTools["k8s_list_failing_workloads"] &&
		!s.succeededTools["helm_get_release"] &&
		!s.succeededTools["helm_list_releases"] {
		return errors.New(`final_report validation: summary calls a Service a "traffic blackhole" without inspecting owning workloads (k8s_get_workload_status, k8s_list_failing_workloads) or Helm releases (helm_list_releases/helm_get_release); report zero endpoints as an observation in evidence and move the suspected fault to hypotheses with confirm_by`)
	}

	return nil
}

func (s *runState) retryFinalNotAlone(
	ctx context.Context, turn llm.TurnResult,
) (FinalReport, bool) {
	if s.finalNotAloneRetried {
		s.logger.WarnContext(ctx, "model repeatedly sent final_report with other tool calls; force-closing",
			"iteration", s.budget.IterationCount())
		return forceReport(StatusInconclusive,
			"Model repeatedly sent final_report with other tool calls.", s.scope), true
	}
	s.finalNotAloneRetried = true
	s.logger.WarnContext(ctx, "final_report must be alone; retrying", "iteration", s.budget.IterationCount())
	appendMsg := turn.Message
	if s.incrementalToolResultsFlushed {
		appendMsg = assistantMessageWithOnlyFinalReport(turn.Message)
	}
	s.msgs = append(s.msgs, appendMsg, llm.Message{
		Role:    "user",
		Content: "final_report must be the only tool call in the turn. Please retry with only final_report.",
	})
	s.needsFinalTurn = true
	return FinalReport{}, false
}

func (s *runState) retryFinalSchema(
	ctx context.Context, turn llm.TurnResult, vErr error,
) (FinalReport, bool) {
	if s.finalSchemaRetried {
		s.logger.WarnContext(ctx, "final_report schema invalid after retry; force-closing",
			"error", vErr, "iteration", s.budget.IterationCount())
		return forceReport(StatusInconclusive,
			fmt.Sprintf("final_report schema invalid after retry: %v", vErr), s.scope), true
	}
	s.finalSchemaRetried = true
	s.logger.WarnContext(ctx, "final_report schema validation failed; retrying",
		"error", vErr, "iteration", s.budget.IterationCount())
	s.msgs = append(s.msgs, turn.Message, llm.Message{
		Role:    "user",
		Content: fmt.Sprintf("final_report schema validation failed: %v. Please fix and retry.", vErr),
	})
	s.needsFinalTurn = true
	return FinalReport{}, false
}

func (s *runState) recordExecutedTool(name string, preBreakerOutcome, finalOutcome tools.Outcome) {
	if preBreakerOutcome == tools.OutcomeInvalidArgs ||
		preBreakerOutcome == tools.OutcomeBreakerOpen ||
		preBreakerOutcome == tools.OutcomeBudgetExhausted {
		return
	}
	if s.executedTools == nil {
		s.executedTools = make(map[string]bool)
	}
	s.executedTools[name] = true
	if finalOutcome == tools.OutcomeOK || finalOutcome == tools.OutcomeNotFound {
		if s.succeededTools == nil {
			s.succeededTools = make(map[string]bool)
		}
		s.succeededTools[name] = true
	}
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

const maxConcurrentToolCalls = 5

// toolExecTestHook, when non-nil, adjusts parallel tool outcomes during tests.
var toolExecTestHook func(callIndex int, out *toolExecOutcome)

// toolExecOutcome holds the result of the parallel-safe execution phase. The
// repeated-call breaker and byte accounting run in finalizeToolCall so breaker
// keys are recorded in submission order.
type toolExecOutcome struct {
	env           tools.Envelope
	origEnv       tools.Envelope
	polled        bool
	fromCache     bool
	toolLabel     string
	rawArgs       json.RawMessage
	toolDur       time.Duration
	span          trace.Span
	terminal      *FinalReport
	err           error
	reservedBytes int // tool-byte reservation to release in finalizeToolCall
}

func (s *runState) executeToolBatch(
	ctx context.Context,
	turn llm.TurnResult,
) (FinalReport, bool, error) {
	if batch := s.pendingToolBatch; batch != nil && batch.isUsable() {
		s.pendingToolBatch = nil
		results := batch.toolResults(turn.Message.ToolCalls)
		s.msgs = llm.AppendAssistantAndToolResults(
			s.msgs, turn.Message, results, false, s.cfg.EnableThinking,
		)
		s.trackBreakerTurns(ctx, results)
		return FinalReport{}, false, nil
	}

	calls := turn.Message.ToolCalls
	if len(calls) == 0 {
		s.msgs = llm.AppendAssistantAndToolResults(s.msgs, turn.Message, nil, false, s.cfg.EnableThinking)
		return FinalReport{}, false, nil
	}

	// Invalidate the tool cache before prefetch so we do not issue CloudWatch
	// reads for calls that will be served from the per-run tool cache.
	if len(calls) == 1 {
		if tools.InvalidatesToolCache(calls[0].Name) {
			s.toolCache.invalidateAll()
		}
	} else if batchContainsCacheInvalidatingTool(calls) {
		s.toolCache.invalidateAll()
		s.toolCacheBatchMutation = true
		defer func() { s.toolCacheBatchMutation = false }()
	}

	cloudwatch.BeginTurnBatch(s.deps)
	cloudwatch.PrefetchTurnMetrics(ctx, s.deps, s.reg, s.metricCallsForPrefetch(calls))

	if len(calls) == 1 {
		env, terminal, err := s.runOneToolCall(ctx, calls[0])
		if err != nil {
			return FinalReport{}, true, err
		}
		if terminal != nil {
			return *terminal, true, nil
		}
		results := []llm.ToolResult{{ToolCallID: calls[0].ID, ToolName: calls[0].Name, Envelope: env}}
		s.msgs = llm.AppendAssistantAndToolResults(
			s.msgs, turn.Message, results, false, s.cfg.EnableThinking,
		)
		s.trackBreakerTurns(ctx, results)
		return FinalReport{}, false, nil
	}

	outcomes := make([]toolExecOutcome, len(calls))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(maxConcurrentToolCalls)
	for i := range calls {
		i := i
		g.Go(func() error {
			outcomes[i] = s.executeToolCall(gctx, calls[i])
			if toolExecTestHook != nil {
				toolExecTestHook(i, &outcomes[i])
			}
			return outcomes[i].err
		})
	}
	_ = g.Wait()

	toolResults := make([]llm.ToolResult, len(calls))
	for i, tc := range calls {
		out := outcomes[i]
		if out.err != nil {
			closeUnfinalizedToolSpans(outcomes[i:])
			return FinalReport{}, true, firstToolBatchError(outcomes[i:], out.err)
		}
		if out.terminal != nil {
			closeUnfinalizedToolSpans(outcomes[i:])
			return *out.terminal, true, nil
		}
		env, terminal, _ := s.finalizeToolCall(ctx, tc, out)
		if terminal != nil {
			closeUnfinalizedToolSpans(outcomes[i+1:])
			return *terminal, true, nil
		}
		toolResults[i] = llm.ToolResult{ToolCallID: tc.ID, ToolName: tc.Name, Envelope: env}
	}
	s.msgs = llm.AppendAssistantAndToolResults(s.msgs, turn.Message, toolResults, false, s.cfg.EnableThinking)
	s.trackBreakerTurns(ctx, toolResults)
	return FinalReport{}, false, nil
}

func (s *runState) trackBreakerTurns(ctx context.Context, results []llm.ToolResult) {
	if len(results) == 0 {
		return
	}
	for _, r := range results {
		if r.Envelope.Outcome != tools.OutcomeBreakerOpen {
			s.consecutiveBreakerTurns = 0
			return
		}
	}
	s.consecutiveBreakerTurns++
	if s.consecutiveBreakerTurns >= maxConsecutiveBreakerTurns {
		s.logger.WarnContext(ctx, "consecutive breaker_open turns; forcing final_report",
			"iteration", s.budget.IterationCount(),
			"consecutive_breaker_turns", s.consecutiveBreakerTurns)
		s.msgs = append(s.msgs, llm.Message{
			Role:    "user",
			Content: "Multiple consecutive tool calls were blocked by the repeated-action breaker. Stop calling blocked tools and call final_report now using the evidence already gathered.",
		})
		s.needsFinalTurn = true
		s.consecutiveBreakerTurns = 0
	}
}

func (s *runState) metricCallsForPrefetch(calls []llm.ToolCall) []cloudwatch.ToolCallInput {
	metricCalls := make([]cloudwatch.ToolCallInput, 0, len(calls))
	for _, tc := range calls {
		rawArgs := rawArgsFor(tc)
		if !s.toolCacheBatchMutation {
			cacheKey := toolCacheKey(tc.Name, rawArgs, s.deps.Target)
			if _, ok := s.toolCache.get(cacheKey); ok {
				continue
			}
		}
		metricCalls = append(metricCalls, cloudwatch.ToolCallInput{
			Name:    tc.Name,
			RawArgs: rawArgs,
		})
	}
	return metricCalls
}

const (
	attrToolOutcome    = "tool.outcome"
	attrToolDurationMs = "tool.duration_ms"

	// toolOutcomeCacheHit is a metric-only label for opsllama.tool_calls when a
	// cached envelope is returned. It is not a tools.Outcome value.
	toolOutcomeCacheHit = "cache_hit"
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
	tc llm.ToolCall,
) (tools.Envelope, *FinalReport, error) {
	out := s.executeToolCall(ctx, tc)
	if out.err != nil {
		return tools.Envelope{}, nil, out.err
	}
	if out.terminal != nil {
		return tools.Envelope{}, out.terminal, nil
	}
	return s.finalizeToolCall(ctx, tc, out)
}

func (s *runState) executeToolCall(ctx context.Context, tc llm.ToolCall) toolExecOutcome {
	toolLabel := tc.Name
	rawName := runeHead(toolLabel, 128)
	if _, ok := s.reg.Lookup(toolLabel); !ok {
		toolLabel = "__unknown__"
	}

	var span trace.Span
	if s.deps.Tracer != nil {
		ctx, span = s.deps.Tracer.Start(ctx, "tool_call."+toolLabel)
		span.SetAttributes(
			attribute.String("tool.name", toolLabel),
			attribute.String("tool.raw_name", tools.ScrubRedact(rawName)),
		)
	}

	if err := s.budget.CheckToolCall(); err != nil {
		s.am.addBudgetExhausted(ctx, "tool_calls")
		r := forceReport(StatusBudgetExhausted, err.Error(), s.scope)
		setToolSpanAttrs(span, "budget_exhausted", 0)
		endToolSpan(span)
		return toolExecOutcome{span: span, terminal: &r}
	}

	rawArgs := rawArgsFor(tc)
	if s.cfg.LogToolBodies && s.logger.Enabled(ctx, slog.LevelDebug) {
		s.logger.DebugContext(
			ctx, "tool input",
			"tool_name", tc.Name,
			"args", scrubLogBody(string(rawArgs)),
		)
	}

	cacheKey := toolCacheKey(tc.Name, rawArgs, s.deps.Target)
	toolStart := time.Now()
	if !s.toolCacheBatchMutation {
		if cached, ok := s.toolCache.get(cacheKey); ok {
			return toolExecOutcome{
				env:       cached,
				origEnv:   cached,
				toolLabel: toolLabel,
				rawArgs:   rawArgs,
				toolDur:   time.Since(toolStart),
				span:      span,
				fromCache: true,
			}
		}
	}

	env, reserved, execErr := executeTool(ctx, tc.Name, rawArgs, s.reg, s.deps, s.budget)
	toolDur := time.Since(toolStart)
	if execErr != nil {
		setToolSpanAttrs(span, string(tools.OutcomeError), toolDur.Milliseconds())
		endToolSpan(span)
		return toolExecOutcome{span: span, toolDur: toolDur, err: execErr}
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
	env, pollReport, polled, execErr = s.resolvePending(ctx, env)
	if execErr != nil {
		s.budget.ReleaseToolBytes(reserved)
		endToolSpan(span)
		return toolExecOutcome{span: span, toolDur: toolDur, err: execErr}
	}
	if pollReport != nil {
		// Auto-poll hit a terminal budget condition. The polls that ran were
		// already recorded/counted by resolvePending; record the original tool
		// execution (its own pending output) so it is not lost, then surface the
		// report. The byte error is ignored: the report already supersedes it.
		origBytes, _ := json.Marshal(origEnv)
		_ = s.budget.AddToolBytes(len(origBytes))
		s.budget.ReleaseToolBytes(reserved)
		setToolSpanAttrs(span, string(origEnv.Outcome), toolDur.Milliseconds())
		s.am.recordToolCall(ctx, toolLabel, string(origEnv.Outcome), toolDur, len(origBytes))
		s.am.setGauges(ctx, s.budget)
		endToolSpan(span)
		return toolExecOutcome{span: span, toolDur: toolDur, terminal: pollReport}
	}

	if s.cfg.LogToolBodies && s.logger.Enabled(ctx, slog.LevelDebug) {
		s.logger.DebugContext(
			ctx, "tool output",
			"tool_name", tc.Name,
			"outcome", env.Outcome,
			"summary", tools.ScrubRedact(env.Summary),
			"data", scrubLogBody(string(env.Data)),
		)
	}

	return toolExecOutcome{
		env:           env,
		origEnv:       origEnv,
		polled:        polled,
		toolLabel:     toolLabel,
		rawArgs:       rawArgs,
		toolDur:       toolDur,
		span:          span,
		reservedBytes: reserved,
	}
}

func (s *runState) finalizeToolCall(
	ctx context.Context,
	tc llm.ToolCall,
	out toolExecOutcome,
) (tools.Envelope, *FinalReport, error) {
	env := out.env
	preBreakerOutcome := env.Outcome
	if !out.fromCache && !s.toolCacheBatchMutation && cacheableEnvelope(env) && !tools.InvalidatesToolCache(tc.Name) {
		s.toolCache.put(toolCacheKey(tc.Name, out.rawArgs, s.deps.Target), env)
	}
	env = applyRepeatedCallBreaker(env, tc, out.rawArgs, s.cfg, s.deps, s.budget)
	setToolSpanAttrs(out.span, string(env.Outcome), out.toolDur.Milliseconds())
	defer endToolSpan(out.span)

	if env.Outcome == tools.OutcomeBreakerOpen {
		kind := "repeated-call"
		if preBreakerOutcome == tools.OutcomeBreakerOpen {
			kind = "dependency" // gobreaker opened inside the tool
		}
		s.am.addBreakerTrip(ctx, kind)
	}

	recEnv := env
	if out.polled {
		recEnv = out.origEnv
	}
	recBytes, _ := json.Marshal(recEnv)
	// Record actual bytes before releasing the pre-execution reservation so
	// parallel hinted tools keep seeing a conservative remaining budget.
	toolBytesErr := s.budget.AddToolBytes(len(recBytes))
	s.budget.ReleaseToolBytes(out.reservedBytes)
	metricOutcome := string(recEnv.Outcome)
	if out.fromCache && env.Outcome != tools.OutcomeBreakerOpen {
		metricOutcome = toolOutcomeCacheHit
	}
	s.am.recordToolCall(ctx, out.toolLabel, metricOutcome, out.toolDur, len(recBytes))
	s.am.setGauges(ctx, s.budget)
	if toolBytesErr != nil {
		s.am.addBudgetExhausted(ctx, "tool_bytes")
		r := forceReport(StatusBudgetExhausted, toolBytesErr.Error(), s.scope)
		return tools.Envelope{}, &r, nil
	}

	s.updateScopeFromTool(tc, env)
	s.recordExecutedTool(tc.Name, preBreakerOutcome, env.Outcome)

	logAttrs := []any{
		"tool_name", tc.Name,
		"outcome", env.Outcome,
		"summary", truncateLogSummary(tools.ScrubRedact(env.Summary)),
		"retryable", env.Retryable,
		"truncated", env.Truncated,
		"iteration", s.budget.IterationCount(),
	}
	if out.fromCache {
		logAttrs = append(logAttrs, "cache_hit", true)
	}
	s.logger.InfoContext(ctx, "tool executed", logAttrs...)
	s.emitToolCallAudit(trace.ContextWithSpan(ctx, out.span), tc.Name, out.rawArgs, env, out.fromCache)
	return env, nil, nil
}

// auditErrorMaxLen bounds the error text kept in a tool-call audit event.
const auditErrorMaxLen = 256

// auditTarget holds the target fields a tool call's arguments may name.
type auditTarget struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
}

// emitToolCallAudit records one audit event per tool call: the tool, the
// target named in its arguments, and the outcome. Arguments and output are
// not recorded, only these fields and a short, scrubbed error.
func (s *runState) emitToolCallAudit(ctx context.Context, toolName string, rawArgs json.RawMessage, env tools.Envelope, cached bool) {
	if s.deps.Audit == nil {
		return
	}
	var target auditTarget
	if len(rawArgs) > 0 {
		_ = json.Unmarshal(rawArgs, &target) // best effort: tools without these fields leave them empty
	}
	if target.Cluster == "" {
		target.Cluster = s.deps.Target.Cluster
	}
	_, runHash, traceID, spanID := s.deps.ParseAuditParams(ctx, nil)
	errStr := ""
	if env.Outcome != tools.OutcomeOK && env.Error != "" {
		errStr = tools.ScrubRedact(env.Error)
		if len(errStr) > auditErrorMaxLen {
			errStr = strings.ToValidUTF8(errStr[:auditErrorMaxLen], "") + "…"
		}
	}
	s.deps.Audit.Emit(&audit.Event{
		Action:     "tool_call",
		Tool:       toolName,
		Cluster:    target.Cluster,
		Namespace:  target.Namespace,
		Kind:       target.Kind,
		Name:       target.Name,
		Outcome:    string(env.Outcome),
		Error:      errStr,
		PromptHash: runHash,
		RunID:      s.deps.RunID,
		TraceID:    traceID,
		SpanID:     spanID,
		Cached:     cached,
	})
}

func endToolSpan(span trace.Span) {
	if span != nil {
		span.End()
	}
}

func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// firstToolBatchError returns the earliest tool error in submission order,
// preferring a concrete failure over context-cancellation noise from errgroup.
func firstToolBatchError(outcomes []toolExecOutcome, waitErr error) error {
	for _, out := range outcomes {
		if out.err != nil && !isContextErr(out.err) {
			return out.err
		}
	}
	for _, out := range outcomes {
		if out.err != nil {
			return out.err
		}
	}
	return waitErr
}

// closeUnfinalizedToolSpans ends spans for tools that finished execution but
// were not finalized because the batch returned early.
func closeUnfinalizedToolSpans(outcomes []toolExecOutcome) {
	for _, out := range outcomes {
		if out.err != nil || out.terminal != nil || out.span == nil {
			continue
		}
		setToolSpanAttrs(out.span, string(out.env.Outcome), out.toolDur.Milliseconds())
		endToolSpan(out.span)
	}
}

func batchContainsCacheInvalidatingTool(calls []llm.ToolCall) bool {
	for _, tc := range calls {
		if tools.InvalidatesToolCache(tc.Name) {
			return true
		}
	}
	return false
}

func applyRepeatedCallBreaker(
	env tools.Envelope, tc llm.ToolCall, rawArgs json.RawMessage,
	cfg RunConfig, deps tools.Deps, budget *guard.Budget,
) tools.Envelope {
	errClass := string(env.Outcome)
	if env.Outcome == tools.OutcomeOK {
		errClass = ""
	}
	key := tools.EquivalentCallKey(tc.Name, rawArgs, deps.Target, errClass)
	if !budget.RecordCallKey(key) {
		return env
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeBreakerOpen,
		Summary:   fmt.Sprintf("Repeated-action breaker opened for %q — same call+outcome seen more than %d times.", tc.Name, cfg.Budget.MaxRepeatedKey),
		Retryable: false,
	}
}

func (s *runState) updateScopeFromTool(tc llm.ToolCall, env tools.Envelope) {
	if tc.Name == targetPreflightTool && env.Outcome == tools.OutcomeOK && env.Data != nil {
		var pr preflight.Result
		if json.Unmarshal(env.Data, &pr) == nil {
			s.scope = Scope{
				Cluster:          pr.Cluster,
				Region:           pr.Region,
				Namespace:        pr.Namespace,
				MetricsAvailable: pr.MetricsAvailable || s.scope.MetricsAvailable,
				LogsAvailable:    s.scope.LogsAvailable,
			}
		}
	}
	if env.Outcome == tools.OutcomeOK {
		if !s.scope.LogsAvailable && isLogTool(tc.Name) {
			s.scope.LogsAvailable = true
		}
		if !s.scope.MetricsAvailable && isMetricTool(tc.Name) {
			s.scope.MetricsAvailable = true
		}
	}
}

func isLogTool(name string) bool {
	switch name {
	case "k8s_get_pod_logs", "k8s_get_pod_restart_evidence",
		"cw_filter_log_events", "cw_get_log_events",
		"dd_search_logs", "nr_query_logs", "os_search_logs":
		return true
	}
	if strings.HasPrefix(name, "mcp_") {
		lower := strings.ToLower(name)
		return strings.Contains(lower, "loki") || strings.Contains(lower, "_log") || strings.HasSuffix(lower, "logs")
	}
	return false
}

func isMetricTool(name string) bool {
	switch name {
	case "prom_query", "prom_query_range", "k8s_top_nodes", "k8s_top_pods":
		return true
	}
	if strings.HasPrefix(name, "mcp_") {
		lower := strings.ToLower(name)
		return strings.Contains(lower, "prometheus") || strings.Contains(lower, "metric")
	}
	return false
}

// executeTool runs a single tool through validation, a pre-execution byte-budget
// check, and Execute. The returned reserved value is the number of tool-output
// bytes provisionally reserved against the budget for this call (0 when none);
// callers must release it via budget.ReleaseToolBytes once the actual output is
// accounted, or when discarding the result on an aborting error path.
func executeTool(ctx context.Context, name string, raw json.RawMessage, reg *tools.Registry, deps tools.Deps, budget *guard.Budget) (env tools.Envelope, reserved int, err error) {
	t, ok := reg.Lookup(name)
	if !ok {
		return tools.Envelope{
			Outcome:   tools.OutcomeInvalidArgs,
			Summary:   fmt.Sprintf("unknown tool %q", name),
			Error:     fmt.Sprintf("no tool named %q is registered", name),
			Retryable: false,
		}, 0, nil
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
		return vEnv, 0, vErr
	}

	if failEnv != nil {
		return *failEnv, 0, nil
	}
	if parsed == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("tool %q Validate returned (nil, nil) — this is a bug", name),
			Retryable: false,
		}, 0, nil
	}

	if hint := tools.EffectiveMaxOutputHint(t, deps); hint > 0 && budget != nil {
		if !budget.TryReserveToolBytes(hint) {
			return tools.Envelope{
				Outcome: tools.OutcomeBudgetExhausted,
				Summary: fmt.Sprintf(
					"skipped %q: output may reach %d bytes, %d remaining",
					name, hint, budget.ToolBytesRemaining(),
				),
				Retryable: false,
			}, 0, nil
		}
		reserved = hint
	}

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
			if budget != nil {
				budget.ReleaseToolBytes(reserved)
			}
			return tools.Envelope{}, 0, err
		}
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error(), Retryable: true}, reserved, nil
	}
	return env, reserved, nil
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
	// runeHead appends an ellipsis when it truncates, so only reserve one rune
	// for it when the message actually exceeds the cap. A message exactly
	// maxPanicSummaryLen runes long is left unmodified (inclusive cap).
	msg := fmt.Sprintf("tool %q panicked (type: %T)", name, r)
	if utf8.RuneCountInString(msg) > maxPanicSummaryLen {
		msg = runeHead(msg, maxPanicSummaryLen-1)
	}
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

func rawArgsFor(tc llm.ToolCall) json.RawMessage {
	return llm.NormalizeToolArguments(tc.Arguments)
}

func backendDisplayName(backend string) string {
	switch backend {
	case "ollama":
		return "Ollama"
	case "":
		return "LLM"
	default:
		return backend
	}
}

const (
	maxLogBodyBytes    = 4096
	maxLogSummaryBytes = 512

	// maxPanicSummaryLen caps the model-facing panic summary (in runes) so that a
	// panicking tool can never inject an unbounded amount of text (such as a raw
	// panic payload) into the conversation. The summary only carries the tool name
	// and the panic value's type, both of which are well within this limit.
	maxPanicSummaryLen = 160

	// scrubMarginBytes is the minimum headroom scrubbed past maxLogBodyBytes. The
	// scrub window is at least maxLogBodyBytes+scrubMarginBytes and is then extended
	// to the next whitespace boundary (see scrubWindow) so no secret token is ever
	// bisected before redaction.
	scrubMarginBytes = 512
)

// isLogWhitespace reports whether b is an ASCII whitespace byte. It is a
// superset of regexp's \s so that any byte the scrub patterns treat as a token
// separator (\S boundary) also ends the scrub window.
func isLogWhitespace(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '\f', '\v':
		return true
	default:
		return false
	}
}

// scrubWindow returns the leading portion of s that ScrubRedact must inspect to
// safely redact everything that can survive into the final maxLogBodyBytes of
// output. It takes at least `limit` bytes, then extends forward to the next
// ASCII whitespace (or end of string). Stopping on a whitespace boundary
// guarantees no non-whitespace run — the broadest secret shape any scrub pattern
// matches, including the non-prefix JWT matcher — is bisected by the window cut,
// which would otherwise hide it from redaction and leak raw bytes. Because the
// cut lands on a single-byte ASCII whitespace (or len(s)), it is also always a
// valid UTF-8 boundary. For whitespace-free payloads this scans the whole body,
// the only safe option for an unbroken token.
func scrubWindow(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut < len(s) && !isLogWhitespace(s[cut]) {
		cut++
	}
	return s[:cut]
}

func truncateLogString(s string, limit int) string {
	return truncateLogStringOrig(s, limit, len(s))
}

// truncateLogStringOrig truncates s to at most `limit` bytes including the
// appended "…[N bytes truncated]" suffix. The omitted-byte count is reported
// relative to origLen, which may exceed len(s) when s is only a scrubbed window
// of a larger original body — without this the note would under-report how much
// of the original payload was dropped. origLen must be >= the original body size
// that s was derived from.
func truncateLogStringOrig(s string, limit, origLen int) string {
	if len(s) <= limit && origLen <= limit {
		return s
	}
	// Reserve room for the suffix so prefix+suffix never exceeds limit. The
	// reported count (origLen-cut) is <= origLen, so sizing the reservation with
	// origLen yields a stable upper bound on the suffix's byte length.
	suffix := func(truncated int) string {
		return fmt.Sprintf("…[%d bytes truncated]", truncated)
	}
	cut := limit - len(suffix(origLen))
	if cut < 0 {
		cut = 0
	}
	if cut > len(s) {
		cut = len(s)
	}
	for cut > 0 && cut < len(s) && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + suffix(origLen-cut)
}

func truncateLogBody(s string) string {
	return truncateLogString(s, maxLogBodyBytes)
}

// scrubLogBody redacts and truncates a tool body for debug logging. To avoid
// running the redaction regexes over the full (potentially huge) payload, it
// scrubs only a bounded leading window; the window is extended to a whitespace
// boundary so redaction equivalence is preserved for every configured pattern
// (see scrubWindow). The returned string never exceeds maxLogBodyBytes, and its
// truncation suffix reports bytes omitted relative to the original body.
func scrubLogBody(s string) string {
	window := scrubWindow(s, maxLogBodyBytes+scrubMarginBytes)
	scrubbed := tools.ScrubRedact(window)
	return truncateLogStringOrig(scrubbed, maxLogBodyBytes, len(s))
}

func truncateLogSummary(s string) string {
	return truncateLogString(s, maxLogSummaryBytes)
}

func findSummarizationSplitIdx(msgs []llm.Message) (int, bool) {
	assistantIndices := make([]int, 0, len(msgs)/2)
	for i := 2; i < len(msgs); i++ {
		if msgs[i].Role == "assistant" {
			assistantIndices = append(assistantIndices, i)
		}
	}

	if len(assistantIndices) == 0 {
		return 0, false
	}

	var splitIdx int
	if len(assistantIndices) == 1 {
		splitIdx = len(msgs)
	} else {
		splitIdx = assistantIndices[len(assistantIndices)-1]
	}
	return splitIdx, true
}

func buildSummarizationMessages(toSummarize []llm.Message) []llm.Message {
	msgs := make([]llm.Message, 0, len(toSummarize)+2)
	msgs = append(msgs, llm.Message{
		Role:    "system",
		Content: "You are a helpful SRE assistant. Your task is to produce a compact, highly dense summary of the tool executions and evidence collected so far. Focus on key findings, error messages, and successful commands so the main agent can continue the diagnosis with recovered context budget. Do not lose critical diagnostic findings.",
	})
	msgs = append(msgs, toSummarize...)
	msgs = append(msgs, llm.Message{
		Role:    "user",
		Content: "Please summarize the tool interactions above into a single compact bulleted list of evidence, findings, and errors.",
	})
	return msgs
}

func (s *runState) summarizeHistory(
	ctx context.Context,
	enforceEstimatedBudget bool,
) (bool, error) {
	s.cancelPrewarm()
	splitIdx, ok := findSummarizationSplitIdx(s.msgs)
	if !ok {
		return false, nil
	}

	messagesToSummarize := s.msgs[2:splitIdx]
	tokensBefore := s.budget.ActiveContext()
	s.logger.DebugContext(
		ctx, "context summarisation triggered",
		"tokens_before", tokensBefore,
		"messages_to_summarize", len(messagesToSummarize),
	)

	summarizationMsgs := buildSummarizationMessages(messagesToSummarize)

	if err := s.budget.CheckIteration(); err != nil {
		s.am.addBudgetExhausted(ctx, "iterations")
		return false, err
	}
	s.am.addIteration(ctx)

	if !s.cfg.JSONOutput {
		_, _ = fmt.Fprintf(
			s.cfg.Out, "[turn %d/%d | summarising history...]\n",
			s.budget.IterationCount(),
			s.cfg.Budget.MaxIterations,
		)
	}

	origActiveContextSize := s.budget.ActiveContext()

	llmStart := time.Now()
	turn, err := s.client.Chat(ctx, summarizationMsgs, nil, false)
	llmDur := time.Since(llmStart)
	if err != nil {
		s.am.recordLLMCall(ctx, llmDur, "error", 0)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, errwrap.WithSentinel(ErrSummarizationFailed, fmt.Errorf("summarisation model call: %w", err))
	}
	s.am.recordLLMCall(ctx, llmDur, "success", turn.Usage.EvalCount)

	summaryText := tools.ScrubRedact(strings.TrimSpace(turn.Message.Content))
	if summaryText == "" {
		return false, ErrSummarizationEmpty
	}

	// The summarisation call is an implementation detail that reduces future
	// context usage, so its tokens are tracked cumulatively but excluded from
	// the context-budget limit. Otherwise the call would push cumulative usage
	// over MaxContextTokens and abort the very compression it performs.
	s.budget.AddTokensUnbounded(turn.Usage.PromptEvalCount, turn.Usage.EvalCount)

	if s.deps.Audit != nil {
		errStr, runHash, traceID, spanID := s.deps.ParseAuditParams(ctx, nil)
		s.deps.Audit.Emit(&audit.Event{
			Action:     "context_summarisation",
			Cluster:    s.deps.Target.Cluster,
			Outcome:    "ok",
			Error:      errStr,
			PromptHash: runHash,
			RunID:      s.deps.RunID,
			TraceID:    traceID,
			SpanID:     spanID,
		})
	}

	summaryMsg := llm.Message{
		Role:    "user",
		Content: "Here is a summary of the older tool interactions and evidence collected so far:\n\n" + summaryText,
	}

	estimatedActive := s.estimateSummarizedContextSize(summaryMsg, splitIdx, origActiveContextSize, turn.Usage.EvalCount)

	s.am.setGauges(ctx, s.budget)

	// Excluding the summarisation call from the budget lets compression run,
	// but the compressed result must still be able to fit. The summary's own
	// output (EvalCount) becomes part of every future prompt, so if it alone
	// exceeds MaxContextTokens no amount of further compression can recover —
	// stop with a budget error instead of looping into another over-budget
	// LLM call.
	if s.cfg.Budget.MaxContextTokens > 0 && turn.Usage.EvalCount > s.cfg.Budget.MaxContextTokens {
		s.am.addBudgetExhausted(ctx, "context_tokens")
		return false, &guard.BudgetError{Reason: fmt.Sprintf(
			"max context tokens (%d) exceeded after summarisation (summary output: %d)",
			s.cfg.Budget.MaxContextTokens, turn.Usage.EvalCount,
		)}
	}

	// Even when the summary output alone fits, the compressed context may still
	// be over budget. estimatedActive is a conservative whole-prompt estimate
	// (it counts the system prompt and task, which the stored ActiveContextSize
	// threshold heuristic deliberately omits) so it does not raise false
	// budget-exhaustion on runs that actually fit. Enforcing it on the proactive
	// summarization path stops the loop from issuing another, potentially
	// expensive, over-budget LLM call only to have the next real AddTokens
	// accounting reject it. It is intentionally skipped on the recovery path,
	// where compression of an already-over-budget context is a best-effort
	// salvage that must still be allowed to retry. The estimate floors at
	// EvalCount, so this strictly extends the guard above without weakening it.
	if enforceEstimatedBudget && s.cfg.Budget.MaxContextTokens > 0 && estimatedActive > s.cfg.Budget.MaxContextTokens {
		s.am.addBudgetExhausted(ctx, "context_tokens")
		return false, &guard.BudgetError{Reason: fmt.Sprintf(
			"max context tokens (%d) still exceeded after summarisation (estimated active: %d)",
			s.cfg.Budget.MaxContextTokens, estimatedActive,
		)}
	}

	s.logger.DebugContext(ctx, "context summarisation completed")
	s.lastLLMMsgCount = len(s.msgs)
	return true, nil
}

// estimateSummarizedContextSize replaces the summarized span of the message
// history with summaryMsg and updates the budget's active context size to an estimate
// of the compressed active context. It returns a separate, conservative
// whole-prompt estimate intended for budget enforcement.
//
// Two estimates are produced on purpose:
//   - The stored ActiveContextSize uses a tail-only density (history messages,
//     excluding the system prompt and task). This preserves the existing
//     summarization-threshold and gauge behaviour.
//   - The returned value uses a whole-prompt density (all messages, including
//     the large and largely incompressible system prompt). Dividing the full
//     prompt+eval token count by only the tail chars would overstate the
//     tokens-per-char density and make the post-summary estimate spuriously
//     large, tripping the budget guard on runs that actually fit. Counting all
//     chars keeps the budget estimate conservative.
func (s *runState) estimateSummarizedContextSize(
	summaryMsg llm.Message,
	splitIdx int,
	origActiveContextSize int,
	evalCount int,
) int {
	var tailCharsBefore, allCharsBefore int
	for i := range s.msgs {
		allCharsBefore += len(s.msgs[i].Content)
		if i >= 2 {
			tailCharsBefore += len(s.msgs[i].Content)
		}
	}

	newMsgs := make([]llm.Message, 0, len(s.msgs))
	newMsgs = append(newMsgs, s.msgs[0:2]...)
	newMsgs = append(newMsgs, summaryMsg)
	newMsgs = append(newMsgs, s.msgs[splitIdx:]...)
	s.msgs = newMsgs

	var tailCharsAfter, allCharsAfter int
	for i := range s.msgs {
		allCharsAfter += len(s.msgs[i].Content)
		if i >= 2 {
			tailCharsAfter += len(s.msgs[i].Content)
		}
	}

	estimatedActiveContext := origActiveContextSize
	if tailCharsBefore > 0 {
		estimatedActiveContext = int(float64(tailCharsAfter) * (float64(origActiveContextSize) / float64(tailCharsBefore)))
	}
	if estimatedActiveContext < evalCount {
		estimatedActiveContext = evalCount
	}
	s.budget.SetActiveContextSize(estimatedActiveContext)

	budgetEstimate := origActiveContextSize
	if allCharsBefore > 0 {
		budgetEstimate = int(float64(allCharsAfter) * (float64(origActiveContextSize) / float64(allCharsBefore)))
	}
	if budgetEstimate < evalCount {
		budgetEstimate = evalCount
	}
	return budgetEstimate
}

func formatCommas(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var sb strings.Builder
	rem := len(s) % 3
	if rem == 0 {
		rem = 3
	}
	sb.WriteString(s[:rem])
	for i := rem; i < len(s); i += 3 {
		sb.WriteByte(',')
		sb.WriteString(s[i : i+3])
	}
	return sb.String()
}

func (s *runState) cancelPrewarm() {
	if s.cancelPrewarmFn != nil {
		s.cancelPrewarmFn()
		s.cancelPrewarmFn = nil
	}
}

func (s *runState) chatWithTiming(
	ctx context.Context,
	msgs []llm.Message,
	isFinalTurn bool,
) (llm.TurnResult, error) {
	return s.chatWithTimingOpts(ctx, msgs, isFinalTurn, llm.ChatOptions{})
}

func (s *runState) chatWithTimingOpts(
	ctx context.Context,
	msgs []llm.Message,
	isFinalTurn bool,
	opts llm.ChatOptions,
) (llm.TurnResult, error) {
	s.cancelPrewarm()
	llmStart := time.Now()
	turn, err := s.client.ChatWithOptions(ctx, msgs, s.reg, isFinalTurn, opts)
	llmDur := time.Since(llmStart)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			if ctx.Err() != nil {
				return llm.TurnResult{}, ctx.Err()
			}
			return llm.TurnResult{}, err
		}
		s.am.recordLLMCall(ctx, llmDur, "error", 0)
		return llm.TurnResult{}, err
	}
	s.am.recordLLMCall(ctx, llmDur, "success", turn.Usage.EvalCount)
	return turn, nil
}

func (s *runState) resolvePending(
	ctx context.Context,
	env tools.Envelope,
) (resolved tools.Envelope, report *FinalReport, polled bool, err error) {
	// If the poll tool is not registered (async disabled at runtime), return the
	// pending envelope unchanged rather than surfacing a spurious InvalidArgs error.
	if _, ok := s.reg.Lookup("k8s_poll_operation"); !ok {
		return env, nil, false, nil
	}
	for env.Outcome == tools.OutcomePending && env.NextPollAfter != nil && env.OperationID != nil {
		nextPoll, parseErr := time.Parse(time.RFC3339, *env.NextPollAfter)
		if parseErr != nil {
			break // malformed timestamp; surface pending envelope as-is
		}
		if serr := sleepUntil(ctx, s.deps.Clock, nextPoll); serr != nil {
			return tools.Envelope{}, nil, polled, serr
		}
		if cerr := s.budget.CheckToolCall(); cerr != nil {
			s.am.addBudgetExhausted(ctx, "tool_calls")
			r := forceReport(StatusBudgetExhausted, cerr.Error(), s.scope)
			return tools.Envelope{}, &r, polled, nil
		}
		pollArgs, merr := json.Marshal(map[string]string{"operation_id": *env.OperationID})
		if merr != nil {
			return tools.Envelope{}, nil, polled, fmt.Errorf("marshal poll args: %w", merr)
		}
		var execErr error
		var pollReserved int
		pollStart := time.Now()
		env, pollReserved, execErr = executeTool(ctx, "k8s_poll_operation", pollArgs, s.reg, s.deps, s.budget)
		pollDur := time.Since(pollStart)
		if execErr != nil {
			return tools.Envelope{}, nil, polled, execErr
		}
		polled = true
		// Record each internal poll like any other tool call so polling time,
		// output bytes, and call counts are not hidden from telemetry. Add bytes
		// before releasing any pre-execution reservation so parallel hinted tools
		// keep seeing a conservative remaining budget.
		pollBytes, _ := json.Marshal(env)
		pollBytesErr := s.budget.AddToolBytes(len(pollBytes))
		s.budget.ReleaseToolBytes(pollReserved)
		s.am.recordToolCall(ctx, "k8s_poll_operation", string(env.Outcome), pollDur, len(pollBytes))
		s.am.setGauges(ctx, s.budget)
		if pollBytesErr != nil {
			s.am.addBudgetExhausted(ctx, "tool_bytes")
			r := forceReport(StatusBudgetExhausted, pollBytesErr.Error(), s.scope)
			return tools.Envelope{}, &r, polled, nil
		}
	}
	return env, nil, polled, nil
}

// timerClock is optionally implemented by a tools.Clocker (typically in tests)
// to replace real wall-clock sleep timers with a deterministic channel.
type timerClock interface {
	NewTimer(d time.Duration) (<-chan time.Time, func())
}

func newWaitTimer(clock tools.Clocker, d time.Duration) (<-chan time.Time, func()) {
	if tc, ok := clock.(timerClock); ok {
		return tc.NewTimer(d)
	}
	timer := time.NewTimer(d)
	// Go 1.23+ guarantees Stop prevents further sends on timer.C without draining.
	return timer.C, func() { timer.Stop() }
}

func sleepUntil(ctx context.Context, clock tools.Clocker, until time.Time) error {
	now := time.Now()
	if clock != nil {
		now = clock.Now()
	}
	delay := until.Sub(now)
	if delay <= 0 {
		return nil
	}
	timerC, stop := newWaitTimer(clock, delay)
	select {
	case <-ctx.Done():
		stop()
		return ctx.Err()
	case <-timerC:
		return nil
	}
}
