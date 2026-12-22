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

package modelbench_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/build"
	"github.com/opsllama/opsllama/internal/modelbench"
	"github.com/opsllama/opsllama/internal/skills"
)

func TestLiveOllama_Benchmark(t *testing.T) {
	if os.Getenv("OPSLLAMA_MODEL_BENCH") == "" {
		t.Skip("set OPSLLAMA_MODEL_BENCH=1 (or run ./scripts/bench-models.sh) to execute live Ollama benchmark")
	}

	modelsEnv := envOrDefault("OPSLLAMA_BENCH_MODELS", "qwen4:35b-a3b-q4_K_M,qwen3.8:27b,gemma4:26b,gemma4:12b-it-q8_0")
	models := splitComma(modelsEnv)
	require.NotEmpty(t, models)

	trials := envInt("OPSLLAMA_BENCH_TRIALS", 3)
	numCtx := envInt("OPSLLAMA_BENCH_NUM_CTX", 131072)
	numPredict := envInt("OPSLLAMA_BENCH_NUM_PREDICT", 8192)
	benchDate := envOrDefault("OPSLLAMA_BENCH_DATE", time.Now().UTC().Format("2006-01-02"))
	outDir := envOrDefault("OPSLLAMA_BENCH_OUT_DIR", filepath.Join("..", "..", "docs", "benchmarks"))

	ctx := context.Background()
	ollamaVer, modelMetas, err := modelbench.QueryOllamaMeta(ctx, models)
	require.NoError(t, err)

	cat, err := skills.Discover([]string{filepath.Join("..", "..", "examples", "skills")})
	require.NoError(t, err)
	require.Equal(t, 7, cat.Len())

	env := modelbench.Environment{
		Date:              benchDate,
		RecordedAt:        time.Now().UTC().Format(time.RFC3339),
		OS:                envOrDefault("OPSLLAMA_BENCH_OS", "unknown"),
		CPU:               envOrDefault("OPSLLAMA_BENCH_CPU", "unknown"),
		GPU:               envOrDefault("OPSLLAMA_BENCH_GPU", "unknown"),
		Memory:            envOrDefault("OPSLLAMA_BENCH_MEMORY", "unknown"),
		OllamaHost:        envOrDefault("OLLAMA_HOST", "http://localhost:11434"),
		OllamaVersion:     ollamaVer,
		NumCtx:            numCtx,
		NumPredict:        numPredict,
		TrialsPerScenario: trials,
		OpsllamaVersion:   envOrDefault("OPSLLAMA_BENCH_VERSION", build.Version),
		OpsllamaCommit:    envOrDefault("OPSLLAMA_BENCH_COMMIT", build.Commit),
		Command:           envOrDefault("OPSLLAMA_BENCH_COMMAND", "./scripts/bench-models.sh"),
	}

	writeReport := func(rep modelbench.BenchmarkReport) {
		// A setup failure before the first trial still checkpoints an empty
		// report. Do not let it replace an earlier report for the same date.
		if len(rep.Trials) == 0 {
			return
		}
		require.NoError(t, os.MkdirAll(outDir, 0o750))
		jsonBytes, jsonErr := modelbench.RenderJSON(rep)
		require.NoError(t, jsonErr)
		jsonPath := filepath.Join(outDir, benchDate+".json")
		mdPath := filepath.Join(outDir, benchDate+".md")
		require.NoError(t, os.WriteFile(jsonPath, append(jsonBytes, '\n'), 0o600))
		require.NoError(t, os.WriteFile(mdPath, []byte(modelbench.RenderMarkdown(rep)), 0o600))
	}

	cfg := modelbench.BenchmarkConfig{
		Environment:         env,
		Models:              modelMetas,
		Scenarios:           modelbench.DefaultScenarios(),
		Catalog:             cat,
		Trials:              trials,
		NumCtx:              numCtx,
		NumPredict:          numPredict,
		MaxDurationPerTrial: 5 * time.Minute,
		OnTrialDone: func(tr modelbench.TrialResult) {
			t.Logf("model=%s trial=%d scenario=%s status=%s skill=%v cause=%v unsupported=%d abstain=%v iters=%d tools=%d wall=%.2fs err=%q",
				tr.Model, tr.Trial, tr.Scenario, tr.Status, tr.SkillLoaded, tr.FoundExpectedCause,
				tr.UnsupportedClaims, tr.UnnecessaryAbstention, tr.Iterations, tr.ToolCalls, tr.WallSeconds, tr.Error)
		},
		OnModelDone: writeReport,
	}

	report, err := modelbench.RunBenchmark(ctx, cfg)
	require.NoError(t, err)
	writeReport(report)
}

func TestRescore(t *testing.T) {
	path := strings.TrimSpace(os.Getenv("MODELBENCH_RESCORE_PATH"))
	if path == "" {
		t.Skip("set MODELBENCH_RESCORE_PATH=/path/to/report.json to re-score a stored benchmark run offline")
	}

	raw, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)

	var orig modelbench.BenchmarkReport
	require.NoError(t, json.Unmarshal(raw, &orig))

	rescored, err := modelbench.RescoreReport(orig, modelbench.DefaultScenarios())
	require.NoError(t, err)

	for i := range orig.Trials {
		before, after := orig.Trials[i], rescored.Trials[i]
		if before.FoundExpectedCause != after.FoundExpectedCause || before.UnsupportedClaims != after.UnsupportedClaims || before.UnnecessaryAbstention != after.UnnecessaryAbstention {
			t.Logf("changed model=%s trial=%d scenario=%s cause=%v->%v unsupported=%d->%d (%v -> %v) abstain=%v->%v",
				before.Model, before.Trial, before.Scenario,
				before.FoundExpectedCause, after.FoundExpectedCause,
				before.UnsupportedClaims, after.UnsupportedClaims,
				before.UnsupportedReasons, after.UnsupportedReasons,
				before.UnnecessaryAbstention, after.UnnecessaryAbstention)
		}
	}
	require.Equal(t, orig.Models, rescored.Models)
	require.Equal(t, orig.Trials, rescored.Trials)
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func splitComma(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
