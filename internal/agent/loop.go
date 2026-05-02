package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	ollamaapi "github.com/ollama/ollama/api"

	"github.com/thiago-gonzaga/sre-agent/internal/guard"
	"github.com/thiago-gonzaga/sre-agent/internal/ollama"
	"github.com/thiago-gonzaga/sre-agent/internal/tools"
)

const finalReportTool = "final_report"

// RunConfig configures a single agent run.
type RunConfig struct {
	Task           string
	SystemPrompt   string
	Budget         guard.BudgetConfig
	JSONOutput     bool
	Out            io.Writer // human output; defaults to os.Stdout
	EnableThinking bool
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
	budget := guard.NewBudget(cfg.Budget)

	// Seed message history with system prompt + user task
	msgs := []ollamaapi.Message{
		{Role: "system", Content: cfg.SystemPrompt},
		{Role: "user", Content: cfg.Task},
	}

	var (
		scope        Scope // populated from target_preflight result
		finalRetried bool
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
		isFinalTurn := false // will be overridden if only final_report fires
		turn, err := client.Chat(ctx, msgs, reg, isFinalTurn)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return FinalReport{}, context.Canceled
			}
			return forceReport(StatusBlocked,
				fmt.Sprintf("Ollama returned an error: %v", err), scope), nil
		}
		if err := budget.AddTokens(turn.Usage.PromptEvalCount, turn.Usage.EvalCount); err != nil {
			return forceReport(StatusBudgetExhausted, err.Error(), scope), nil
		}

		fmt.Fprintf(cfg.Out, "[agent] turn %d, tool_calls=%d\n", budget.Iterations, len(turn.Message.ToolCalls))

		// --- No tool calls: model is trying to produce a text answer ---
		if len(turn.Message.ToolCalls) == 0 {
			// Encourage the model to use final_report
			msgs = append(msgs, turn.Message, ollamaapi.Message{
				Role:    "user",
				Content: "Please call the final_report tool to complete the session.",
			})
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
				if finalRetried {
					return forceReport(StatusInconclusive,
						"Model repeatedly sent final_report with other tool calls.", scope), nil
				}
				finalRetried = true
				msgs = append(msgs, turn.Message, ollamaapi.Message{
					Role:    "user",
					Content: "final_report must be the only tool call in the turn. Please retry with only final_report.",
				})
				continue
			}

			rawArgs := rawArgsFor(turn.Message.ToolCalls[0])
			report, vErr := validateFinalReport(rawArgs)
			if vErr != nil {
				if finalRetried {
					return forceReport(StatusInconclusive,
						fmt.Sprintf("final_report schema invalid after retry: %v", vErr), scope), nil
				}
				finalRetried = true
				msgs = append(msgs, turn.Message, ollamaapi.Message{
					Role:    "user",
					Content: fmt.Sprintf("final_report schema validation failed: %v. Please fix and retry.", vErr),
				})
				continue
			}
			return report, nil
		}

		// --- Execute tool calls sequentially ---
		var toolResults []ollama.ToolResult
		for _, tc := range turn.Message.ToolCalls {
			if err := budget.CheckToolCall(); err != nil {
				msgs = ollama.AppendAssistantAndToolResults(msgs, turn.Message, toolResults, false, cfg.EnableThinking)
				return forceReport(StatusBudgetExhausted, err.Error(), scope), nil
			}

			rawArgs := rawArgsFor(tc)
			env := executeTool(ctx, tc.Function.Name, rawArgs, reg, deps)

			// Accumulate bytes
			envBytes, _ := json.Marshal(env)
			if err := budget.AddToolBytes(len(envBytes)); err != nil {
				return forceReport(StatusBudgetExhausted, err.Error(), scope), nil
			}

			// Check repeated-action breaker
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

			toolResults = append(toolResults, ollama.ToolResult{Name: tc.Function.Name, Envelope: env})
			fmt.Fprintf(cfg.Out, "  [tool] %s → %s\n", tc.Function.Name, env.Outcome)
		}

		msgs = ollama.AppendAssistantAndToolResults(msgs, turn.Message, toolResults, false, cfg.EnableThinking)
	}
}

// executeTool dispatches a single tool call and returns its Envelope.
// Validate errors and unknown tool names become Envelope results so the
// model can self-correct rather than crashing the loop.
func executeTool(ctx context.Context, name string, raw json.RawMessage, reg *tools.Registry, deps tools.Deps) tools.Envelope {
	t, ok := reg.Lookup(name)
	if !ok {
		return tools.Envelope{
			Outcome:   tools.OutcomeInvalidArgs,
			Summary:   fmt.Sprintf("unknown tool %q", name),
			Error:     fmt.Sprintf("no tool named %q is registered", name),
			Retryable: false,
		}
	}

	parsed, failEnv := t.Validate(raw)
	if failEnv != nil {
		return *failEnv
	}
	// programming error: Validate returned (nil, nil)
	if parsed == nil {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   fmt.Sprintf("tool %q Validate returned (nil, nil) — this is a bug", name),
			Retryable: false,
		}
	}

	env, err := t.Execute(ctx, parsed, deps)
	if err != nil {
		// context.Canceled must not become an envelope — propagate
		if errors.Is(err, context.Canceled) {
			return tools.Envelope{Outcome: tools.OutcomeError, Summary: "cancelled", Retryable: false}
		}
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error(), Retryable: true}
	}
	return env
}

// rawArgsFor extracts the raw JSON arguments from a tool call.
func rawArgsFor(tc ollamaapi.ToolCall) json.RawMessage {
	b, _ := json.Marshal(tc.Function.Arguments)
	return json.RawMessage(b)
}
