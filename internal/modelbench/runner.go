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

package modelbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	ollamaapi "github.com/ollama/ollama/api"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/audit"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/ollama"
	"github.com/opsllama/opsllama/internal/prompt"
	"github.com/opsllama/opsllama/internal/registry"
	"github.com/opsllama/opsllama/internal/skills"
	"github.com/opsllama/opsllama/internal/tools"
)

// BenchmarkConfig controls a multi-model, multi-trial benchmark execution.
type BenchmarkConfig struct {
	Environment         Environment
	Models              []ModelMeta
	Scenarios           []Scenario
	Catalog             *skills.Catalog
	Trials              int
	NumCtx              int
	NumPredict          int
	MaxDurationPerTrial time.Duration
	ClientFactory       func(model string, opts ollama.Options) (*ollama.Client, error)
	OnTrialDone         func(TrialResult)
	OnModelDone         func(BenchmarkReport)
}

// QueryOllamaMeta queries the local Ollama server version and resolves digests
// and metadata for the requested model tags.
func QueryOllamaMeta(ctx context.Context, models []string) (string, []ModelMeta, error) {
	api, err := ollamaapi.ClientFromEnvironment()
	if err != nil {
		return "", nil, fmt.Errorf("create ollama api client: %w", err)
	}
	ver, err := api.Version(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("query ollama version: %w", err)
	}
	listed, err := api.List(ctx)
	if err != nil {
		return ver, nil, fmt.Errorf("list ollama models: %w", err)
	}

	byName := make(map[string]ollamaapi.ListModelResponse, len(listed.Models)*2)
	for _, m := range listed.Models {
		byName[m.Name] = m
		byName[m.Model] = m
	}

	metas := make([]ModelMeta, 0, len(models))
	for _, name := range models {
		meta := ModelMeta{Name: name, Digest: "unknown"}
		if found, ok := lookupListedModel(byName, name); ok {
			if found.Digest != "" {
				meta.Digest = found.Digest
			}
			meta.ParameterSize = found.Details.ParameterSize
			meta.Quantization = found.Details.QuantizationLevel
		}
		metas = append(metas, meta)
	}
	return ver, metas, nil
}

func lookupListedModel(byName map[string]ollamaapi.ListModelResponse, name string) (ollamaapi.ListModelResponse, bool) {
	if m, ok := byName[name]; ok {
		return m, true
	}
	if !strings.Contains(name, ":") {
		if m, ok := byName[name+":latest"]; ok {
			return m, true
		}
	}
	return ollamaapi.ListModelResponse{}, false
}

// RunBenchmark executes Trials iterations of every scenario for each model and
// returns the aggregated report.
func RunBenchmark(ctx context.Context, cfg BenchmarkConfig) (BenchmarkReport, error) {
	trialsPerScenario := cfg.Trials
	if trialsPerScenario <= 0 {
		trialsPerScenario = 1
	}
	maxWall := cfg.MaxDurationPerTrial
	if maxWall <= 0 {
		maxWall = 5 * time.Minute
	}
	newClient := cfg.ClientFactory
	if newClient == nil {
		newClient = ollama.New
	}

	var allTrials []TrialResult
	for _, modelMeta := range cfg.Models {
		client, err := newClient(modelMeta.Name, ollama.Options{
			NumCtx:     cfg.NumCtx,
			NumPredict: cfg.NumPredict,
		})
		if err != nil {
			return checkpoint(cfg, allTrials), fmt.Errorf("create ollama client for %s: %w", modelMeta.Name, err)
		}
		if err := client.Ping(ctx); err != nil {
			return checkpoint(cfg, allTrials), fmt.Errorf("ping ollama for %s: %w", modelMeta.Name, err)
		}
		if err := client.CheckToolCapability(ctx); err != nil {
			return checkpoint(cfg, allTrials), fmt.Errorf("check tool capability for %s: %w", modelMeta.Name, err)
		}

		for trial := 1; trial <= trialsPerScenario; trial++ {
			for _, sc := range cfg.Scenarios {
				tr, runErr := runTrialWithRecovery(ctx, client, cfg.Catalog, sc, trial, modelMeta, maxWall)
				if runErr != nil {
					return checkpoint(cfg, allTrials),
						fmt.Errorf("model %s trial %d scenario %s: %w", modelMeta.Name, trial, sc.Name, runErr)
				}
				allTrials = append(allTrials, tr)
				if cfg.OnTrialDone != nil {
					cfg.OnTrialDone(tr)
				}
			}
		}

		unloadModel(ctx, modelMeta.Name)

		if cfg.OnModelDone != nil {
			partial := Summarize(cfg.Environment, cfg.Models, allTrials, cfg.Scenarios)
			cfg.OnModelDone(partial)
		}

		if tr, ok := http.DefaultTransport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}

	return Summarize(cfg.Environment, cfg.Models, allTrials, cfg.Scenarios), nil
}

// ollamaOutageWait bounds how long a trial waits for Ollama to come back.
var ollamaOutageWait = 2 * time.Minute

// ollamaOutagePoll is the interval between reachability probes during an outage.
var ollamaOutagePoll = 5 * time.Second

// isInfraFailure reports whether a trial failed because Ollama itself failed
// (crash, dropped connection), not because the model produced a bad report.
func isInfraFailure(report agent.FinalReport, err error) bool {
	if err != nil && errors.Is(err, ollama.ErrUnreachable) {
		return true
	}
	return report.Status == agent.StatusBlocked &&
		strings.HasPrefix(report.Summary, "Ollama returned an error") &&
		!isModelOutputError(report.Summary)
}

// isModelOutputError reports whether an Ollama error was caused by what the
// model generated, such as a tool call whose arguments are not valid JSON.
// Those are model failures and are scored as such, not retried as outages.
func isModelOutputError(msg string) bool {
	lower := strings.ToLower(msg)
	return containsAny(lower,
		"invalid arguments in call to tool",
		"failed to produce valid json",
		"failed to parse tool call",
		"invalid tool call")
}

// runTrialWithRecovery runs one trial. When Ollama fails mid-trial it waits for
// the server to return and retries once; a second failure is returned as an
// error so outages are never scored as model results.
func runTrialWithRecovery(
	ctx context.Context,
	client *ollama.Client,
	cat *skills.Catalog,
	sc Scenario,
	trial int,
	meta ModelMeta,
	maxWall time.Duration,
) (TrialResult, error) {
	retries := 0
	for {
		report, tr, runErr := RunSingleTrial(ctx, client, cat, sc, trial, meta, maxWall)
		if !isInfraFailure(report, runErr) {
			if runErr != nil && tr.Error == "" {
				tr.Error = runErr.Error()
			}
			if tr.Error == "" && isModelOutputError(report.Summary) {
				tr.Error = "model produced an invalid tool call: " + report.Summary
			}
			tr.InfraRetries = retries
			return tr, nil
		}
		if retries >= 1 {
			return tr, fmt.Errorf("ollama failed again after recovery: %s", report.Summary)
		}
		if err := waitForOllama(ctx, client); err != nil {
			return tr, fmt.Errorf("ollama did not recover: %w", err)
		}
		retries++
	}
}

func waitForOllama(ctx context.Context, client *ollama.Client) error {
	deadline := time.Now().Add(ollamaOutageWait)
	for {
		err := client.Ping(ctx)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(ollamaOutagePoll):
		}
	}
}

// unloadModel asks Ollama to release a model's memory so the next model has
// the full GPU. It is best effort and ignores errors.
func unloadModel(ctx context.Context, model string) {
	api, err := ollamaapi.ClientFromEnvironment()
	if err != nil {
		return
	}
	_ = api.Generate(ctx, &ollamaapi.GenerateRequest{
		Model:     model,
		KeepAlive: &ollamaapi.Duration{Duration: 0},
	}, func(ollamaapi.GenerateResponse) error { return nil })
}

// RunSingleTrial executes one isolated agent run for sc and returns the raw
// final report together with its scored TrialResult.
func RunSingleTrial(
	ctx context.Context,
	client *ollama.Client,
	cat *skills.Catalog,
	sc Scenario,
	trial int,
	meta ModelMeta,
	maxWall time.Duration,
) (agent.FinalReport, TrialResult, error) {
	if sc.BuildKube == nil {
		err := fmt.Errorf("scenario %q has nil BuildKube", sc.Name)
		return agent.FinalReport{}, errorTrialResult(sc, trial, meta, 0, err), err
	}
	kube, err := sc.BuildKube()
	if err != nil {
		return agent.FinalReport{}, errorTrialResult(sc, trial, meta, 0, err), err
	}

	recorder := &callRecorder{}
	rawReg := tools.NewRegistry()
	registry.RegisterStandard(rawReg, registry.StandardOptions{})
	sysPrompt := prompt.SystemPrompt
	if cat != nil {
		rawReg.Register(skills.NewReadSkillTool(cat))
		sysPrompt += cat.PromptSection()
	}

	reg := tools.NewRegistry()
	for _, t := range rawReg.All() {
		if t.Name() == "final_report" {
			reg.Register(t)
			continue
		}
		reg.Register(&recordingTool{inner: t, recorder: recorder})
	}

	counter := &turnCounterHandler{}
	logger := slog.New(counter)
	deps := tools.Deps{
		Kube:    kube,
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "bench-eval", Namespace: sc.Namespace},
		Limits:  tools.Limits{MaxToolBytes: 64 * 1024, MaxLogBytes: 256 * 1024, MaxItems: 100},
		Clock:   tools.RealClocker{},
		State:   &tools.ToolState{},
		Audit:   noopAudit{},
		Logger:  logger,
	}

	budget := guard.DefaultBudget()
	if maxWall > 0 {
		budget.MaxWallClock = maxWall
	}
	// Match the CLI: never let the agent's context budget exceed the window
	// Ollama was asked for, or a smaller --num-ctx silently truncates turns.
	if n := ctxWindow(client); n >= 1024 && budget.MaxContextTokens > n {
		budget.MaxContextTokens = n
	}
	cfg := agent.RunConfig{
		Task:         sc.Prompt,
		SystemPrompt: sysPrompt,
		Budget:       budget,
		Out:          io.Discard,
		Logger:       logger,
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if maxWall > 0 {
		runCtx, cancel = context.WithTimeout(ctx, maxWall)
		defer cancel()
	}

	start := time.Now()
	report, err := agent.Run(runCtx, cfg, client, reg, deps)
	wall := time.Since(start)

	calls := recorder.snapshot()
	iters, totalTools := counter.counts()
	if totalTools < len(calls) {
		totalTools = len(calls)
	}
	if err != nil {
		tr := errorTrialResult(sc, trial, meta, wall, err)
		tr.Iterations = iters
		tr.ToolCalls = totalTools
		tr.SkillLoaded = skillWasLoaded(sc.ExpectedSkill, calls)
		tr.RecordedToolCalls = slices.Clone(calls)
		return report, tr, err
	}

	tr := ScoreTrial(sc, report, calls, iters, totalTools, wall, trial, meta)
	return report, tr, nil
}

func errorTrialResult(sc Scenario, trial int, meta ModelMeta, wall time.Duration, err error) TrialResult {
	return TrialResult{
		Model:         meta.Name,
		ModelDigest:   meta.Digest,
		Scenario:      sc.Name,
		Category:      sc.Category,
		Mode:          sc.Mode,
		HiddenState:   sc.HiddenState,
		GroundTruth:   sc.GroundTruth,
		Trial:         trial,
		ExpectedSkill: sc.ExpectedSkill,
		WallSeconds:   round2(wall.Seconds()),
		Error:         err.Error(),
	}
}

type recordedArgs struct {
	raw   string
	inner any
}

type callRecorder struct {
	mu    sync.Mutex
	calls []RecordedToolCall
}

func (r *callRecorder) append(c RecordedToolCall) {
	r.mu.Lock()
	r.calls = append(r.calls, c)
	r.mu.Unlock()
}

func (r *callRecorder) snapshot() []RecordedToolCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RecordedToolCall, len(r.calls))
	copy(out, r.calls)
	return out
}

type recordingTool struct {
	inner    tools.Tool
	recorder *callRecorder
}

func (r *recordingTool) Name() string            { return r.inner.Name() }
func (r *recordingTool) Description() string     { return r.inner.Description() }
func (r *recordingTool) Schema() json.RawMessage { return r.inner.Schema() }
func (r *recordingTool) MaxOutputHint() int      { return tools.MaxOutputHint(r.inner) }

func (r *recordingTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	parsed, failEnv := r.inner.Validate(raw)
	if failEnv != nil {
		return nil, failEnv
	}
	return recordedArgs{raw: string(raw), inner: parsed}, nil
}

func (r *recordingTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	raw := ""
	innerArgs := args
	if ra, ok := args.(recordedArgs); ok {
		raw = ra.raw
		innerArgs = ra.inner
	}
	env, err := r.inner.Execute(ctx, innerArgs, deps)
	if err == nil {
		r.recorder.append(RecordedToolCall{
			Name:      r.inner.Name(),
			Arguments: raw,
			Outcome:   env.Outcome,
			Summary:   env.Summary,
			Data:      string(env.Data),
		})
	}
	return env, err
}

type noopAudit struct{}

func (noopAudit) Emit(_ *audit.Event) {}

type turnCounterHandler struct {
	mu         sync.Mutex
	iterations int
	toolCalls  int
}

func (h *turnCounterHandler) Enabled(_ context.Context, _ slog.Level) bool { return true }

func (h *turnCounterHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	switch r.Message {
	case "agent turn":
		h.iterations++
	case "tool executed":
		h.toolCalls++
	}
	h.mu.Unlock()
	return nil
}

func (h *turnCounterHandler) WithAttrs(_ []slog.Attr) slog.Handler { return h }
func (h *turnCounterHandler) WithGroup(_ string) slog.Handler      { return h }

func (h *turnCounterHandler) counts() (int, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.iterations, h.toolCalls
}

// checkpoint summarizes the trials completed so far and hands them to
// OnModelDone, so a failure before or during a model's trials keeps the
// results of every model that already finished.
func checkpoint(cfg BenchmarkConfig, trials []TrialResult) BenchmarkReport {
	rep := Summarize(cfg.Environment, cfg.Models, trials, cfg.Scenarios)
	if cfg.OnModelDone != nil {
		cfg.OnModelDone(rep)
	}
	return rep
}

func ctxWindow(c *ollama.Client) int {
	if c == nil {
		return 0
	}
	return c.NumCtx()
}
