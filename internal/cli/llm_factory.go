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
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/opsllama/opsllama/internal/config"
	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/llm/openaicompat"
	"github.com/opsllama/opsllama/internal/ollama"
)

func newLLMClient(cfg *config.Config) (llm.Client, error) {
	opts := llm.Options{
		EnableThinkingAllTurns: cfg.EnableThinking,
		NumCtx:                 cfg.NumCtx,
		NumPredict:             cfg.NumPredict,
		Temperature:            &cfg.Temperature,
		TopK:                   &cfg.TopK,
		TopP:                   &cfg.TopP,
		RepeatPenalty:          nonZeroFloat64Ptr(cfg.RepeatPenalty),
		Seed:                   cfg.Seed,
	}

	switch cfg.Backend {
	case "", config.BackendOllama:
		if host := cfg.EffectiveLLMHost(); host != "" {
			_ = os.Setenv("OLLAMA_HOST", host)
		}
		c, err := ollama.New(cfg.Model, opts)
		if err != nil {
			return nil, fmt.Errorf("ollama: %w", err)
		}
		return c, nil

	case config.BackendVLLM, config.BackendLlamaCpp:
		prof, err := openaicompat.ProfileByName(cfg.Backend)
		if err != nil {
			return nil, err
		}
		return openaicompat.New(openaicompat.Config{
			Profile:  prof,
			BaseURL:  cfg.EffectiveLLMHost(),
			Model:    cfg.Model,
			APIKey:   cfg.LLMAPIKey,
			ProxyURL: cfg.ProxyURL,
			Options:  opts,
		})

	default:
		return nil, fmt.Errorf("unsupported --backend %q", cfg.Backend)
	}
}

func connectLLMClient(ctx context.Context, cfg *config.Config, logger *slog.Logger) (llm.Client, error) {
	c, err := newLLMClient(cfg)
	if err != nil {
		return nil, err
	}
	logger.Info("checking LLM server", "backend", c.Backend())
	if err := c.Ping(ctx); err != nil {
		c.Close()
		return nil, err
	}
	logger.Info("checking model tool capability", "backend", c.Backend(), "model", cfg.Model)
	if err := c.CheckToolCapability(ctx); err != nil {
		c.Close()
		return nil, err
	}
	logger.Info(
		"model inference params",
		"backend", c.Backend(),
		"num_ctx", cfg.NumCtx, "num_ctx_overridden", cfg.NumCtx != 0,
		"num_predict", cfg.NumPredict,
		"temperature", cfg.Temperature,
		"top_k", cfg.TopK,
		"top_p", cfg.TopP,
		"repeat_penalty", cfg.RepeatPenalty, "repeat_penalty_overridden", cfg.RepeatPenalty != 0,
		"seed", cfg.Seed, "seed_overridden", cfg.Seed != 0,
	)
	return c, nil
}

func warnIfExternalLLMHost(backend, raw string, logger *slog.Logger) {
	if backend == "" || backend == config.BackendOllama {
		warnIfExternalOllamaHost(raw, logger)
		return
	}
	if logger == nil {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	toParse := trimmed
	if !strings.Contains(toParse, "://") {
		toParse = "//" + toParse
	}
	u, err := url.Parse(toParse)
	if err != nil {
		return
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || host == "localhost" {
		return
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return
	}
	logger.Warn("using non-local LLM host; cluster diagnostics and tool outputs leave the local machine",
		"backend", backend, "host", u.Host)
}
