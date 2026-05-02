package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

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

	// Seed message history with system prompt + user task
	msgs := []ollamaapi.Message{
		{Role: "system", Content: cfg.SystemPrompt},
		{Role: "user", Content: cfg.Task},
	}

	var (
		scope Scope // populated from target_preflight result

		// Two independent retry budgets for the two distinct final_report
		// failure modes, so a model that hits one still gets a retry on the other.
		finalNotAloneRetried bool // final_report was not the only call in the turn
		finalSchemaRetried   bool // final_report had a schema-invalid payload

		// needsFinalTurn signals that the NEXT model call should have
		// isFinalTurn=true so thinking is enabled for the synthesis turn.
		needsFinalTurn bool
	)

	for {
		// --- Budget checks ---
		if err := budget.CheckWallClock(); err != nil {
			return forceReport(StatusBudgetExhausted, err.Error(), scope), nil
		}
		if err := budget.CheckIteration(); err != nil {
			return forceReport(StatusBudgetExhausted, err.Error(), scope), nil
		}

		// --- Model call ---
		isFinalTurn := needsFinalTurn
		needsFinalTurn = false

		turn, err := client.Chat(ctx, msgs, reg, isFinalTurn)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return FinalReport{}, err
			}
			logger.ErrorContext(ctx, "ollama chat error", "error", err, "iteration", budget.Iterations)
			return forceReport(StatusBlocked,
				fmt.Sprintf("Ollama returned an error: %v", err), scope), nil
		}
		if err := budget.AddTokens(turn.Usage.PromptEvalCount, turn.Usage.EvalCount); err != nil {
			return forceReport(StatusBudgetExhausted, err.Error(), scope), nil
		}

		logger.InfoContext(ctx, "agent turn",
			"iteration", budget.Iterations,
			"tool_calls", len(turn.Message.ToolCalls),
			"prompt_tokens", turn.Usage.PromptEvalCount,
			"eval_tokens", turn.Usage.EvalCount,
		)

		// --- No tool calls: model is trying to produce a text answer ---
		if len(turn.Message.ToolCalls) == 0 {
			logger.WarnContext(ctx, "model produced no tool calls; nudging to use final_report",
				"iteration", budget.Iterations)
			msgs = append(msgs, turn.Message, ollamaapi.Message{
				Role:    "user",
				Content: "Please call the final_report tool to complete the session.",
			})
			needsFinalTurn = true
			continue
		}

		// --- Check for final_report ---
		hasFinal := false
		for _, tc := range turn.Message.ToolCalls {
			if tc.Function.Name == finalReportTool {
				hasFinal = true
				break
			}
		}

		if hasFinal {
			// Enforce: final_report must be alone in the turn
			if len(turn.Message.ToolCalls) != 1 {
				if finalNotAloneRetried {
					logger.WarnContext(ctx, "model repeatedly sent final_report with other tool calls; force-closing",
						"iteration", budget.Iterations)
					return forceReport(StatusInconclusive,
						"Model repeatedly sent final_report with other tool calls.", scope), nil
				}
				finalNotAloneRetried = true
				logger.WarnContext(ctx, "final_report must be alone; retrying", "iteration", budget.Iterations)
				msgs = append(msgs, turn.Message, ollamaapi.Message{
					Role:    "user",
					Content: "final_report must be the only tool call in the turn. Please retry with only final_report.",
				})
				needsFinalTurn = true
				continue
			}

			rawArgs := rawArgsFor(turn.Message.ToolCalls[0])
			report, vErr := validateFinalReport(rawArgs)
			if vErr != nil {
				if finalSchemaRetried {
					logger.WarnContext(ctx, "final_report schema invalid after retry; force-closing",
						"error", vErr, "iteration", budget.Iterations)
					return forceReport(StatusInconclusive,
						fmt.Sprintf("final_report schema invalid after retry: %v", vErr), scope), nil
				}
				finalSchemaRetried = true
				logger.WarnContext(ctx, "final_report schema validation failed; retrying",
					"error", vErr, "iteration", budget.Iterations)
				msgs = append(msgs, turn.Message, ollamaapi.Message{
					Role:    "user",
					Content: fmt.Sprintf("final_report schema validation failed: %v. Please fix and retry.", vErr),
				})
				needsFinalTurn = true
				continue
			}
			// Merge the agent-loop scope into the report's scope for fields the
			// model may have left empty (it can override them explicitly).
			if report.Scope.Cluster == "" {
				report.Scope.Cluster = scope.Cluster
			}
			if report.Scope.Region == "" {
				report.Scope.Region = scope.Region
			}
			if report.Scope.Namespace == "" {
				report.Scope.Namespace = scope.Namespace
			}
			// For boolean scope fields, trust the preflight ground truth when
			// the loop scope says true but the model left the field as false.
			if !report.Scope.MetricsAvailable && scope.MetricsAvailable {
				report.Scope.MetricsAvailable = true
			}
			if !report.Scope.LogsAvailable && scope.LogsAvailable {
				report.Scope.LogsAvailable = true
			}
			logger.InfoContext(ctx, "final_report accepted", "status", report.Status)
			return report, nil
		}

		// --- Execute tool calls sequentially ---
		var toolResults []ollama.ToolResult
		for _, tc := range turn.Message.ToolCalls {
			if err := budget.CheckToolCall(); err != nil {
				return forceReport(StatusBudgetExhausted, err.Error(), scope), nil
			}

			rawArgs := rawArgsFor(tc)
			env, execErr := executeTool(ctx, tc.Function.Name, rawArgs, reg, deps)
			if execErr != nil {
				// context.Canceled propagates out of the loop directly.
				return FinalReport{}, execErr
			}

			// Check repeated-action breaker first so byte accounting
			// reflects the envelope actually returned to the model.
			errClass := string(env.Outcome)
			if env.Outcome == tools.OutcomeOK {
				errClass = ""
			}
			key := tools.EquivalentCallKey(tc.Function.Name, rawArgs, deps.Target, errClass)
			if budget.RecordCallKey(key) {
				env = tools.Envelope{
					Outcome:   tools.OutcomeBreakerOpen,
					Summary:   fmt.Sprintf("Repeated-action breaker opened for %q — same call+outcome seen more than %d times.", tc.Function.Name, cfg.Budget.MaxRepeatedKey),
					Retryable: false,
				}
			}

			// Accumulate bytes for the envelope actually sent to the model.
			envBytes, _ := json.Marshal(env)
			if err := budget.AddToolBytes(len(envBytes)); err != nil {
				return forceReport(StatusBudgetExhausted, err.Error(), scope), nil
			}

			// Populate scope from target_preflight result.
			if tc.Function.Name == targetPreflightTool && env.Outcome == tools.OutcomeOK && env.Data != nil {
				var pr preflight.Result
				if jsonErr := json.Unmarshal(env.Data, &pr); jsonErr == nil {
					scope = Scope{
						Cluster:          pr.Cluster,
						Region:           pr.Region,
						Namespace:        pr.Namespace,
						MetricsAvailable: pr.MetricsAvailable,
					}
				}
			}

			// Track log availability when any log-retrieving tool succeeds.
			if env.Outcome == tools.OutcomeOK && !scope.LogsAvailable {
				switch tc.Function.Name {
				case "k8s_get_pod_logs", "k8s_get_pod_restart_evidence":
					scope.LogsAvailable = true
				}
			}

			logger.InfoContext(ctx, "tool executed",
				"tool_name", tc.Function.Name,
				"outcome", env.Outcome,
				"retryable", env.Retryable,
				"truncated", env.Truncated,
				"iteration", budget.Iterations,
			)

			toolResults = append(toolResults, ollama.ToolResult{Name: tc.Function.Name, Envelope: env})
		}

		msgs = ollama.AppendAssistantAndToolResults(msgs, turn.Message, toolResults, false, cfg.EnableThinking)
	}
}

// executeTool dispatches a single tool call and returns its Envelope.
// Validate errors and unknown tool names become Envelope results so the
// model can self-correct rather than crashing the loop.
// context.Canceled is returned as an error so the loop can bail immediately.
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

	parsed, failEnv := t.Validate(raw)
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

	env, err := t.Execute(ctx, parsed, deps)
	if err != nil {
		// Propagate context errors so the loop exits immediately.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return tools.Envelope{}, err
		}
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error(), Retryable: true}, nil
	}
	return env, nil
}

// rawArgsFor extracts the raw JSON arguments from a tool call.
func rawArgsFor(tc ollamaapi.ToolCall) json.RawMessage {
	b, _ := json.Marshal(tc.Function.Arguments)
	return json.RawMessage(b)
}
