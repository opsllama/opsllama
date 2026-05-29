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

package config

import (
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/viper"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/telemetry"
)

// DefaultModel is the default Ollama model used when no model flag is provided.
const DefaultModel = "qwen3.6:35b"

// Inference parameter defaults.
const (
	DefaultNumCtx        = 32768
	DefaultTemperature   = 0.4
	DefaultTopK          = 40
	DefaultTopP          = 0.9
	DefaultRepeatPenalty = 1.1
)

// Config holds the full resolved runtime configuration for a run.
// Precedence: CLI flag → environment variable → config file → compiled default.
type Config struct {
	Model          string
	OllamaHost     string
	EnableThinking bool

	NumCtx        int
	Temperature   float64
	TopK          int
	TopP          float64
	RepeatPenalty float64
	Seed          int

	Cluster      string   // raw flag value (comma-separated for multi-cluster)
	Clusters     []string // parsed and deduplicated list derived from Cluster
	Region       string
	Profile      string
	Namespace    string
	WorkloadKind string
	Workload     string
	Pod          string
	Selector     string

	Kubeconfig  string
	KubeContext string

	EnableRolloutRestart bool
	EnableRolloutUndo    bool
	EnableHelmRollback   bool
	EnableArgoCD         bool
	EnableFlux           bool
	EnableKEDA           bool
	EnableKarpenter      bool
	EnablePrometheus     bool
	PrometheusURL        string

	EnableDatadog  bool
	DatadogURL     string
	DatadogHeaders string

	EnableNewRelic  bool
	NewRelicURL     string
	NewRelicHeaders string

	JSONOutput    bool
	AuditFile     string
	LogFormat     string
	LogLevel      string
	LogFile       string
	LogToolBodies bool

	Budget guard.BudgetConfig
}

// Load reads config from viper (which already merges flags → env → file →
// defaults) and validates the result.
func Load(v *viper.Viper) (*Config, error) {
	cfg := Parse(v)
	return cfg, cfg.Validate()
}

// Parse builds a Config from viper without validating it. Use this when the
// config will be mutated after loading (e.g. applying instruction-file
// front-matter overrides); call Validate once the final values are in place so
// overrides are checked consistently and a valid override can supersede an
// invalid lower-precedence env/config value.
func Parse(v *viper.Viper) *Config {
	rawCluster := v.GetString("cluster")
	cfg := &Config{
		Model:          v.GetString("model"),
		OllamaHost:     v.GetString("ollama-host"),
		EnableThinking: v.GetBool("enable-thinking"),

		NumCtx:        v.GetInt("num-ctx"),
		Temperature:   v.GetFloat64("temperature"),
		TopK:          v.GetInt("top-k"),
		TopP:          v.GetFloat64("top-p"),
		RepeatPenalty: v.GetFloat64("repeat-penalty"),
		Seed:          v.GetInt("seed"),

		Cluster:      rawCluster,
		Clusters:     parseClusters(rawCluster),
		Region:       v.GetString("region"),
		Profile:      v.GetString("profile"),
		Namespace:    v.GetString("namespace"),
		WorkloadKind: v.GetString("workload-kind"),
		Workload:     v.GetString("workload"),
		Pod:          v.GetString("pod"),
		Selector:     v.GetString("selector"),

		Kubeconfig:  v.GetString("kubeconfig"),
		KubeContext: v.GetString("context"),

		EnableRolloutRestart: v.GetBool("enable-rollout-restart"),
		EnableRolloutUndo:    v.GetBool("enable-rollout-undo"),
		EnableHelmRollback:   v.GetBool("enable-helm-rollback"),
		EnableArgoCD:         v.GetBool("enable-argocd"),
		EnableFlux:           v.GetBool("enable-flux"),
		EnableKEDA:           v.GetBool("enable-keda"),
		EnableKarpenter:      v.GetBool("enable-karpenter"),
		EnablePrometheus:     v.GetBool("enable-prometheus"),
		PrometheusURL:        v.GetString("prometheus-url"),

		EnableDatadog:  v.GetBool("enable-datadog"),
		DatadogURL:     v.GetString("datadog-url"),
		DatadogHeaders: v.GetString("datadog-headers"),

		EnableNewRelic:  v.GetBool("enable-newrelic"),
		NewRelicURL:     v.GetString("newrelic-url"),
		NewRelicHeaders: v.GetString("newrelic-headers"),

		JSONOutput:    v.GetBool("json"),
		AuditFile:     v.GetString("audit-file"),
		LogFormat:     v.GetString("log-format"),
		LogLevel:      v.GetString("log-level"),
		LogFile:       v.GetString("log-file"),
		LogToolBodies: v.GetBool("log-tool-bodies"),

		Budget: guard.BudgetConfig{
			MaxIterations:    v.GetInt("max-iterations"),
			MaxToolCalls:     v.GetInt("max-tool-calls"),
			MaxRepeatedKey:   v.GetInt("max-repeated-calls"),
			MaxWallClock:     v.GetDuration("max-duration"),
			MaxToolBytes:     v.GetInt("max-tool-bytes"),
			MaxContextTokens: v.GetInt("max-context-tokens"),
		},
	}

	if cfg.Model == "" {
		cfg.Model = DefaultModel
	}

	cfg.ApplyBudgetDefaults()
	return cfg
}

// ApplyBudgetDefaults replaces any zero-valued budget field with its compiled
// default, mirroring the CLI convention that "0 = default". It is idempotent
// and safe to call again after mutating the config (e.g. after applying
// instruction-file front-matter, where an explicit `max-iterations: 0` means
// "reset to the default" and must resolve consistently with the CLI flag).
func (c *Config) ApplyBudgetDefaults() {
	def := guard.DefaultBudget()
	if c.Budget.MaxIterations == 0 {
		c.Budget.MaxIterations = def.MaxIterations
	}
	if c.Budget.MaxToolCalls == 0 {
		c.Budget.MaxToolCalls = def.MaxToolCalls
	}
	if c.Budget.MaxRepeatedKey == 0 {
		c.Budget.MaxRepeatedKey = def.MaxRepeatedKey
	}
	if c.Budget.MaxWallClock == 0 {
		c.Budget.MaxWallClock = def.MaxWallClock
	}
	if c.Budget.MaxToolBytes == 0 {
		c.Budget.MaxToolBytes = def.MaxToolBytes
	}
	if c.Budget.MaxContextTokens == 0 {
		c.Budget.MaxContextTokens = def.MaxContextTokens
	}
}

// Validate checks that all resolved config values satisfy their constraints.
// It is exported so callers that mutate the config after Load (e.g. applying
// instruction-file front-matter overrides) can re-check it consistently.
func (c *Config) Validate() error {
	var errs []string
	c.validateBudget(&errs)
	c.validateLogging(&errs)
	c.validatePrometheus(&errs)
	c.validateInference(&errs)
	c.validateDatadog(&errs)
	c.validateNewRelic(&errs)

	if len(errs) > 0 {
		return fmt.Errorf("config: %s", strings.Join(errs, "; "))
	}
	return nil
}

func (c *Config) validateBudget(errs *[]string) {
	if c.Budget.MaxIterations < 1 {
		*errs = append(*errs, "max-iterations must be >= 1")
	}
	if c.Budget.MaxToolCalls < 1 {
		*errs = append(*errs, "max-tool-calls must be >= 1")
	}
	if c.Budget.MaxRepeatedKey < 1 {
		*errs = append(*errs, "max-repeated-calls must be >= 1")
	}
	if c.Budget.MaxWallClock <= 0 {
		*errs = append(*errs, "max-duration must be > 0")
	}
	if c.Budget.MaxToolBytes < 1 {
		*errs = append(*errs, "max-tool-bytes must be >= 1")
	}
	if c.Budget.MaxContextTokens < 1 {
		*errs = append(*errs, "max-context-tokens must be >= 1")
	}
}

func (c *Config) validateLogging(errs *[]string) {
	switch strings.ToLower(c.LogLevel) {
	case "", "debug", "info", "warn", "error":
	default:
		*errs = append(*errs, fmt.Sprintf("log-level must be one of debug, info, warn, error; got %q", c.LogLevel))
	}
	switch strings.ToLower(c.LogFormat) {
	case "", "json", "text":
	default:
		*errs = append(*errs, fmt.Sprintf("log-format must be json or text; got %q", c.LogFormat))
	}
}

func (c *Config) validateInference(errs *[]string) {
	if c.NumCtx != 0 && c.NumCtx < 1024 {
		*errs = append(*errs, "num-ctx must be >= 1024 or 0 (server default)")
	}
	if math.IsNaN(c.Temperature) || math.IsInf(c.Temperature, 0) || c.Temperature < 0 || c.Temperature > 2 {
		*errs = append(*errs, "temperature must be a finite number in [0.0, 2.0]")
	}
	if c.TopK < 0 {
		*errs = append(*errs, "top-k must be >= 0")
	}
	if math.IsNaN(c.TopP) || math.IsInf(c.TopP, 0) || c.TopP < 0 || c.TopP > 1 {
		*errs = append(*errs, "top-p must be a finite number in [0.0, 1.0]")
	}
	if math.IsNaN(c.RepeatPenalty) || math.IsInf(c.RepeatPenalty, 0) || c.RepeatPenalty < 0 {
		*errs = append(*errs, "repeat-penalty must be a finite number >= 0.0 (0 = server default)")
	}
	if c.Seed < 0 {
		*errs = append(*errs, "seed must be >= 0")
	}
}

func (c *Config) validatePrometheus(errs *[]string) {
	if c.EnablePrometheus {
		if strings.TrimSpace(c.PrometheusURL) == "" {
			*errs = append(*errs, "--prometheus-url is required when --enable-prometheus is set")
		} else {
			u, err := url.Parse(c.PrometheusURL)
			if err != nil {
				*errs = append(*errs, fmt.Sprintf("invalid --prometheus-url: %s", err))
			} else if u.Scheme != "http" && u.Scheme != "https" {
				*errs = append(*errs, fmt.Sprintf("--prometheus-url must use http or https scheme (got %q)", u.Scheme))
			} else if u.Host == "" {
				*errs = append(*errs, fmt.Sprintf("invalid --prometheus-url: missing host (got %q)", c.PrometheusURL))
			}
		}
	}
}

// parseClusters splits a comma-separated cluster flag value, trims whitespace,
// and deduplicates while preserving order. Returns nil when raw is empty.
func parseClusters(raw string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (c *Config) validateDatadog(errs *[]string) {
	if c.EnableDatadog {
		if strings.TrimSpace(c.DatadogHeaders) == "" {
			*errs = append(*errs, "--datadog-headers is required when --enable-datadog is set")
		} else if len(telemetry.ParseHeaders(c.DatadogHeaders)) == 0 {
			*errs = append(*errs, "--datadog-headers contains no valid key=value pairs (expected format: Key=Value,Key2=Value2)")
		}
		if strings.TrimSpace(c.DatadogURL) == "" {
			*errs = append(*errs, "--datadog-url is required when --enable-datadog is set")
		} else {
			u, err := url.Parse(c.DatadogURL)
			if err != nil {
				*errs = append(*errs, fmt.Sprintf("invalid --datadog-url: %s", err))
			} else if u.Scheme != "http" && u.Scheme != "https" {
				*errs = append(*errs, fmt.Sprintf("--datadog-url must use http or https scheme (got %q)", u.Scheme))
			} else if u.Host == "" {
				*errs = append(*errs, fmt.Sprintf("invalid --datadog-url: missing host (got %q)", c.DatadogURL))
			} else if u.User != nil {
				*errs = append(*errs, "invalid --datadog-url: url must not contain userinfo/credentials")
			} else if u.RawQuery != "" || u.Fragment != "" {
				*errs = append(*errs, "invalid --datadog-url: url must not contain query parameters or fragments")
			}
		}
	}
}

func (c *Config) validateNewRelic(errs *[]string) {
	if c.EnableNewRelic {
		if strings.TrimSpace(c.NewRelicHeaders) == "" {
			*errs = append(*errs, "--newrelic-headers is required when --enable-newrelic is set")
		} else if len(telemetry.ParseHeaders(c.NewRelicHeaders)) == 0 {
			*errs = append(*errs, "--newrelic-headers contains no valid key=value pairs (expected format: Key=Value,Key2=Value2)")
		}
		if strings.TrimSpace(c.NewRelicURL) == "" {
			*errs = append(*errs, "--newrelic-url is required when --enable-newrelic is set")
		} else {
			u, err := url.Parse(c.NewRelicURL)
			if err != nil {
				*errs = append(*errs, fmt.Sprintf("invalid --newrelic-url: %s", err))
			} else if u.Scheme != "http" && u.Scheme != "https" {
				*errs = append(*errs, fmt.Sprintf("--newrelic-url must use http or https scheme (got %q)", u.Scheme))
			} else if u.Host == "" {
				*errs = append(*errs, fmt.Sprintf("invalid --newrelic-url: missing host (got %q)", c.NewRelicURL))
			} else if u.User != nil {
				*errs = append(*errs, "invalid --newrelic-url: url must not contain userinfo/credentials")
			} else if u.RawQuery != "" || u.Fragment != "" {
				*errs = append(*errs, "invalid --newrelic-url: url must not contain query parameters or fragments")
			}
		}
	}
}

// SetDefaults registers viper defaults. Call before binding flags.
func SetDefaults(v *viper.Viper) {
	def := guard.DefaultBudget()
	v.SetDefault("model", DefaultModel)
	v.SetDefault("ollama-host", "http://localhost:11434")
	v.SetDefault("enable-thinking", false)
	v.SetDefault("num-ctx", DefaultNumCtx)
	v.SetDefault("temperature", DefaultTemperature)
	v.SetDefault("top-k", DefaultTopK)
	v.SetDefault("top-p", DefaultTopP)
	v.SetDefault("repeat-penalty", DefaultRepeatPenalty)
	v.SetDefault("seed", 0)
	v.SetDefault("namespace", "")
	v.SetDefault("enable-rollout-restart", false)
	v.SetDefault("enable-rollout-undo", false)
	v.SetDefault("enable-helm-rollback", false)
	v.SetDefault("enable-argocd", false)
	v.SetDefault("enable-flux", false)
	v.SetDefault("enable-keda", false)
	v.SetDefault("enable-karpenter", false)
	v.SetDefault("enable-prometheus", false)
	v.SetDefault("prometheus-url", "")
	v.SetDefault("enable-datadog", false)
	v.SetDefault("datadog-url", "https://api.datadoghq.com")
	v.SetDefault("datadog-headers", "")
	v.SetDefault("enable-newrelic", false)
	v.SetDefault("newrelic-url", "https://api.newrelic.com/graphql")
	v.SetDefault("newrelic-headers", "")
	v.SetDefault("json", false)
	v.SetDefault("audit-file", "")
	v.SetDefault("log-format", "json")
	v.SetDefault("log-level", "info")
	v.SetDefault("log-file", "")
	v.SetDefault("log-tool-bodies", false)
	v.SetDefault("max-iterations", def.MaxIterations)
	v.SetDefault("max-tool-calls", def.MaxToolCalls)
	v.SetDefault("max-repeated-calls", def.MaxRepeatedKey)
	v.SetDefault("max-duration", def.MaxWallClock/time.Second*time.Second)
	v.SetDefault("max-tool-bytes", def.MaxToolBytes)
	v.SetDefault("max-context-tokens", def.MaxContextTokens)
}
