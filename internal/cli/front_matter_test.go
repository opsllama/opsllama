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

package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/devops-thiago/opsllama/internal/config"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/instructions"
)

func loadDefaultConfig(t *testing.T) (*config.Config, error) {
	t.Helper()
	v := viper.New()
	config.SetDefaults(v)
	return config.Load(v)
}

func newTestCmd(t *testing.T, setFlags ...string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "test"}
	registerFlags(cmd)
	if len(setFlags) > 0 {
		if err := cmd.ParseFlags(setFlags); err != nil {
			t.Fatalf("ParseFlags: %v", err)
		}
	}
	return cmd
}

func floatPtr(f float64) *float64 { return &f }
func intPtr(i int) *int           { return &i }

// fullFrontMatter returns a FrontMatter with every overridable field populated.
func fullFrontMatter() instructions.FrontMatter {
	return instructions.FrontMatter{
		Model:         "fm-model",
		OllamaHost:    "http://fm-host:11434",
		NumCtx:        intPtr(16384),
		Temperature:   floatPtr(0.2),
		TopK:          intPtr(20),
		TopP:          floatPtr(0.8),
		RepeatPenalty: floatPtr(1.2),
		MaxIterations: intPtr(30),
		MaxToolCalls:  intPtr(50),
		MaxRepeated:   intPtr(5),
		MaxDuration:   "20m",
		MaxToolBytes:  intPtr(2097152),
		MaxCtxTokens:  intPtr(65536),
	}
}

func TestApplyFrontMatter_AppliesWhenFlagUnset(t *testing.T) {
	cmd := newTestCmd(t)
	cfg := &config.Config{}

	if err := applyFrontMatter(cmd, cfg, fullFrontMatter()); err != nil {
		t.Fatalf("applyFrontMatter: %v", err)
	}

	if cfg.Model != "fm-model" {
		t.Errorf("model: got %q", cfg.Model)
	}
	if cfg.OllamaHost != "http://fm-host:11434" {
		t.Errorf("ollama-host: got %q", cfg.OllamaHost)
	}
	if cfg.NumCtx != 16384 {
		t.Errorf("num-ctx: got %d", cfg.NumCtx)
	}
	if cfg.Temperature != 0.2 {
		t.Errorf("temperature: got %v", cfg.Temperature)
	}
	if cfg.TopK != 20 {
		t.Errorf("top-k: got %d", cfg.TopK)
	}
	if cfg.TopP != 0.8 {
		t.Errorf("top-p: got %v", cfg.TopP)
	}
	if cfg.RepeatPenalty != 1.2 {
		t.Errorf("repeat-penalty: got %v", cfg.RepeatPenalty)
	}
	if cfg.Budget.MaxIterations != 30 {
		t.Errorf("max-iterations: got %d", cfg.Budget.MaxIterations)
	}
	if cfg.Budget.MaxToolCalls != 50 {
		t.Errorf("max-tool-calls: got %d", cfg.Budget.MaxToolCalls)
	}
	if cfg.Budget.MaxRepeatedKey != 5 {
		t.Errorf("max-repeated-calls: got %d", cfg.Budget.MaxRepeatedKey)
	}
	if cfg.Budget.MaxWallClock != 20*time.Minute {
		t.Errorf("max-duration: got %v", cfg.Budget.MaxWallClock)
	}
	if cfg.Budget.MaxToolBytes != 2097152 {
		t.Errorf("max-tool-bytes: got %d", cfg.Budget.MaxToolBytes)
	}
	if cfg.Budget.MaxContextTokens != 65536 {
		t.Errorf("max-context-tokens: got %d", cfg.Budget.MaxContextTokens)
	}
}

func TestApplyFrontMatter_FlagWins(t *testing.T) {
	// Every overridable flag is explicitly set; front-matter must not override.
	cmd := newTestCmd(
		t,
		"--model", "cli-model",
		"--ollama-host", "http://cli-host:11434",
		"--num-ctx", "8192",
		"--temperature", "0.9",
		"--top-k", "10",
		"--top-p", "0.5",
		"--repeat-penalty", "1.05",
		"--max-iterations", "7",
		"--max-tool-calls", "8",
		"--max-repeated-calls", "9",
		"--max-duration", "1m",
		"--max-tool-bytes", "1024",
		"--max-context-tokens", "2048",
	)
	cfg := &config.Config{
		Model:         "cli-model",
		OllamaHost:    "http://cli-host:11434",
		NumCtx:        8192,
		Temperature:   0.9,
		TopK:          10,
		TopP:          0.5,
		RepeatPenalty: 1.05,
	}
	cfg.Budget.MaxIterations = 7
	cfg.Budget.MaxToolCalls = 8
	cfg.Budget.MaxRepeatedKey = 9
	cfg.Budget.MaxWallClock = time.Minute
	cfg.Budget.MaxToolBytes = 1024
	cfg.Budget.MaxContextTokens = 2048

	if err := applyFrontMatter(cmd, cfg, fullFrontMatter()); err != nil {
		t.Fatalf("applyFrontMatter: %v", err)
	}

	if cfg.Model != "cli-model" {
		t.Errorf("model should keep CLI value, got %q", cfg.Model)
	}
	if cfg.OllamaHost != "http://cli-host:11434" {
		t.Errorf("ollama-host should keep CLI value, got %q", cfg.OllamaHost)
	}
	if cfg.NumCtx != 8192 {
		t.Errorf("num-ctx should keep CLI value, got %d", cfg.NumCtx)
	}
	if cfg.Temperature != 0.9 {
		t.Errorf("temperature should keep CLI value, got %v", cfg.Temperature)
	}
	if cfg.TopK != 10 {
		t.Errorf("top-k should keep CLI value, got %d", cfg.TopK)
	}
	if cfg.TopP != 0.5 {
		t.Errorf("top-p should keep CLI value, got %v", cfg.TopP)
	}
	if cfg.RepeatPenalty != 1.05 {
		t.Errorf("repeat-penalty should keep CLI value, got %v", cfg.RepeatPenalty)
	}
	if cfg.Budget.MaxIterations != 7 {
		t.Errorf("max-iterations should keep CLI value, got %d", cfg.Budget.MaxIterations)
	}
	if cfg.Budget.MaxWallClock != time.Minute {
		t.Errorf("max-duration should keep CLI value, got %v", cfg.Budget.MaxWallClock)
	}
}

func TestApplyFrontMatter_EmptyFrontMatterNoChange(t *testing.T) {
	cmd := newTestCmd(t)
	cfg := &config.Config{Model: "original"}
	cfg.Budget.MaxIterations = 12

	if err := applyFrontMatter(cmd, cfg, instructions.FrontMatter{}); err != nil {
		t.Fatalf("applyFrontMatter: %v", err)
	}

	if cfg.Model != "original" {
		t.Errorf("model should be unchanged, got %q", cfg.Model)
	}
	if cfg.Budget.MaxIterations != 12 {
		t.Errorf("max-iterations should be unchanged, got %d", cfg.Budget.MaxIterations)
	}
}

func TestApplyFrontMatter_InvalidDurationRejected(t *testing.T) {
	cmd := newTestCmd(t)
	cfg := &config.Config{}
	cfg.Budget.MaxWallClock = 5 * time.Minute

	err := applyFrontMatter(cmd, cfg, instructions.FrontMatter{MaxDuration: "20minutes"})
	if err == nil {
		t.Fatal("expected error for invalid max-duration")
	}
	if !strings.Contains(err.Error(), "max-duration") {
		t.Errorf("error should mention max-duration, got %v", err)
	}
}

func TestApplyFrontMatter_NumCtxZeroApplied(t *testing.T) {
	// num-ctx: 0 means "server default" and is a meaningful explicit value, so
	// the pointer field must let it through (not be treated as absent).
	cmd := newTestCmd(t)
	cfg := &config.Config{NumCtx: 32768}

	if err := applyFrontMatter(cmd, cfg, instructions.FrontMatter{NumCtx: intPtr(0)}); err != nil {
		t.Fatalf("applyFrontMatter: %v", err)
	}

	if cfg.NumCtx != 0 {
		t.Errorf("num-ctx: got %d, want 0 (server default applied)", cfg.NumCtx)
	}
}

func TestApplyFrontMatter_InvalidValueRejectedByValidate(t *testing.T) {
	// Front-matter overrides must be subject to the same constraints as CLI/env
	// values: an out-of-range value should fail config.Validate after applying.
	cmd := newTestCmd(t)
	cfg, err := loadDefaultConfig(t)
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}

	if err := applyFrontMatter(cmd, cfg, instructions.FrontMatter{MaxIterations: intPtr(-1)}); err != nil {
		t.Fatalf("applyFrontMatter: %v", err)
	}

	if err := cfg.Validate(); err == nil {
		t.Fatal("expected Validate to reject max-iterations: -1 from front-matter")
	}
}

func TestApplyFrontMatter_BudgetZeroResolvesToDefault(t *testing.T) {
	// max-iterations: 0 means "use the compiled default" and must override a
	// pre-existing (e.g. env/config) value, mirroring the CLI flag semantics.
	cmd := newTestCmd(t)
	cfg := &config.Config{}
	cfg.Budget.MaxIterations = 999 // simulate an env/config-supplied value

	if err := applyFrontMatter(cmd, cfg, instructions.FrontMatter{MaxIterations: intPtr(0)}); err != nil {
		t.Fatalf("applyFrontMatter: %v", err)
	}
	if cfg.Budget.MaxIterations != 0 {
		t.Fatalf("expected explicit 0 to be written, got %d", cfg.Budget.MaxIterations)
	}

	cfg.ApplyBudgetDefaults()
	if cfg.Budget.MaxIterations != guard.DefaultBudget().MaxIterations {
		t.Errorf("max-iterations: got %d, want compiled default %d",
			cfg.Budget.MaxIterations, guard.DefaultBudget().MaxIterations)
	}
}

func TestBuildSystemPrompt(t *testing.T) {
	const base = "BASE PROMPT"

	t.Run("nil instruction returns base", func(t *testing.T) {
		if got := buildSystemPrompt(base, nil); got != base {
			t.Errorf("got %q, want %q", got, base)
		}
	})

	t.Run("empty body returns base", func(t *testing.T) {
		instr := &instructions.File{Body: "   \n\t "}
		if got := buildSystemPrompt(base, instr); got != base {
			t.Errorf("got %q, want %q", got, base)
		}
	})

	t.Run("body is appended under heading", func(t *testing.T) {
		instr := &instructions.File{Body: "  Check payments namespace.  "}
		got := buildSystemPrompt(base, instr)
		want := base + "\n\n## Project Instructions\n\nCheck payments namespace."
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}
