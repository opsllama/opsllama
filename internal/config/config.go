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
	"io"
	"math"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/spf13/viper"

	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/httpproxy"
	"github.com/opsllama/opsllama/internal/telemetry"
)

var (
	warningWriter io.Writer = os.Stderr
	warningMu     sync.RWMutex
)

// WarningWriter returns the destination for non-fatal configuration warnings.
// It defaults to os.Stderr and is safe for concurrent access.
func WarningWriter() io.Writer {
	warningMu.RLock()
	defer warningMu.RUnlock()
	return warningWriter
}

// SetWarningWriter overrides the destination for non-fatal configuration warnings.
// Set to nil or io.Discard to disable warning outputs. It is safe for concurrent access.
func SetWarningWriter(w io.Writer) {
	warningMu.Lock()
	defer warningMu.Unlock()
	warningWriter = w
}

// LogWarning formats and writes a warning message to warningWriter in a concurrency-safe manner.
func LogWarning(format string, args ...any) {
	warningMu.Lock()
	defer warningMu.Unlock()
	if warningWriter != nil && warningWriter != io.Discard {
		_, _ = fmt.Fprintf(warningWriter, format, args...)
	}
}

// DefaultModel is the default Ollama model used when no model flag is provided.
const (
	DefaultModel                     = "qwen3.8:27b"
	contextSummarizationThresholdKey = "context-summarization-threshold"

	// BackendOllama selects the native Ollama client.
	BackendOllama = "ollama"
	// BackendVLLM selects the OpenAI-compatible client with the vLLM profile.
	BackendVLLM = "vllm"
	// BackendLlamaCpp selects the OpenAI-compatible client with the llama.cpp profile.
	BackendLlamaCpp = "llamacpp"

	// DefaultOllamaHost is the default Ollama server base URL.
	DefaultOllamaHost = "http://localhost:11434"
	// DefaultVLLMHost is the default vLLM server base URL.
	DefaultVLLMHost = "http://localhost:8000"
	// DefaultLlamaCppHost is the default llama.cpp server base URL.
	DefaultLlamaCppHost = "http://localhost:8080"
)

// Inference parameter defaults.
const (
	DefaultNumCtx        = 131072
	DefaultNumPredict    = 8192
	DefaultTemperature   = 0.4
	DefaultTopK          = 40
	DefaultTopP          = 0.9
	DefaultRepeatPenalty = 1.1
)

// Config holds the full resolved runtime configuration for a run.
// Precedence: CLI flag → environment variable → config file → compiled default.
type Config struct {
	Backend            string
	LLMHost            string
	LLMAPIKey          string
	OllamaHostExplicit bool
	Model              string
	OllamaHost         string
	EnableThinking     bool
	Prewarm            bool

	NumCtx        int
	NumPredict    int
	Temperature   float64
	TopK          int
	TopP          float64
	RepeatPenalty float64
	Seed          int

	Cluster         string   // raw flag value (comma-separated for multi-cluster)
	Clusters        []string // parsed and deduplicated list derived from Cluster
	Region          string
	Profile         string
	Namespace       string
	WriteNamespaces string   // raw --write-namespaces flag value
	WriteScope      []string // resolved union of Namespace and WriteNamespaces
	WorkloadKind    string
	Workload        string
	Pod             string
	Selector        string

	Kubeconfig  string
	KubeContext string
	ProxyURL    string

	EnableRolloutRestart bool
	EnableRolloutUndo    bool
	EnableHelmRollback   bool
	// EnableHelmRollbackDeleteStale enables deletion of resources absent from
	// the target revision during helm_rollback. Requires EnableHelmRollback.
	EnableHelmRollbackDeleteStale bool
	EnableArgoCD                  bool
	EnableFlux                    bool
	EnableKEDA                    bool
	EnableKarpenter               bool
	EnablePrometheus              bool
	PrometheusURL                 string
	PrometheusHeaders             string

	EnableDatadog  bool
	DatadogURL     string
	DatadogHeaders string

	EnableNewRelic  bool
	NewRelicURL     string
	NewRelicHeaders string

	EnableCloudWatch bool
	EnableECS        bool
	EnableMSK        bool

	EnableRDS bool

	EnableSQS bool

	EnableElastiCache bool

	EnableEC2 bool

	EnableOpenSearch bool

	EnableLambda bool

	SecretsFile    string
	SecretsFileErr error
	SkillsDir      string

	EnableMCP        bool
	MCPConfig        string
	MCPAllowMutating bool

	JSONOutput    bool
	AuditFile     string
	LogFormat     string
	LogLevel      string
	LogFile       string
	LogToolBodies bool
	OTelProtocol  string

	ContextSummarizationThreshold float64
	NoContextSummarization        bool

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
	var secretsErr error
	if v.GetString("secrets-file") != "" {
		if err := ApplySecrets(v); err != nil {
			secretsErr = err
		}
	}

	rawCluster := v.GetString("cluster")
	backend := strings.ToLower(strings.TrimSpace(v.GetString("backend")))
	if backend == "" {
		backend = BackendOllama
	}
	ollamaHost := v.GetString("ollama-host")
	ollamaHostTrimmed := strings.TrimSpace(ollamaHost)
	ollamaHostExplicit := os.Getenv("OPSLLAMA_OLLAMA_HOST") != "" ||
		(ollamaHostTrimmed != "" && ollamaHostTrimmed != DefaultOllamaHost)

	cfg := &Config{
		Backend:            backend,
		LLMHost:            strings.TrimSpace(v.GetString("llm-host")),
		LLMAPIKey:          strings.TrimSpace(v.GetString("llm-api-key")),
		OllamaHostExplicit: ollamaHostExplicit,
		Model:              v.GetString("model"),
		OllamaHost:         ollamaHost,
		EnableThinking:     v.GetBool("enable-thinking"),
		Prewarm:            v.GetBool("prewarm"),

		NumCtx:        v.GetInt("num-ctx"),
		NumPredict:    v.GetInt("num-predict"),
		Temperature:   v.GetFloat64("temperature"),
		TopK:          v.GetInt("top-k"),
		TopP:          v.GetFloat64("top-p"),
		RepeatPenalty: v.GetFloat64("repeat-penalty"),
		Seed:          v.GetInt("seed"),

		Cluster:         rawCluster,
		Clusters:        parseClusters(rawCluster),
		Region:          v.GetString("region"),
		Profile:         v.GetString("profile"),
		Namespace:       v.GetString("namespace"),
		WriteNamespaces: v.GetString("write-namespaces"),
		WriteScope:      ResolveWriteScope(v.GetString("namespace"), v.GetString("write-namespaces")),
		WorkloadKind:    v.GetString("workload-kind"),
		Workload:        v.GetString("workload"),
		Pod:             v.GetString("pod"),
		Selector:        v.GetString("selector"),

		Kubeconfig:  v.GetString("kubeconfig"),
		KubeContext: v.GetString("context"),
		ProxyURL:    strings.TrimSpace(v.GetString("proxy")),

		EnableRolloutRestart: v.GetBool("enable-rollout-restart"),
		EnableRolloutUndo:    v.GetBool("enable-rollout-undo"),
		EnableHelmRollback:   v.GetBool("enable-helm-rollback"),

		EnableHelmRollbackDeleteStale: v.GetBool("enable-helm-rollback-delete-stale"),

		EnableArgoCD:      v.GetBool("enable-argocd"),
		EnableFlux:        v.GetBool("enable-flux"),
		EnableKEDA:        v.GetBool("enable-keda"),
		EnableKarpenter:   v.GetBool("enable-karpenter"),
		EnablePrometheus:  v.GetBool("enable-prometheus"),
		PrometheusURL:     v.GetString("prometheus-url"),
		PrometheusHeaders: v.GetString("prometheus-headers"),

		EnableDatadog:  v.GetBool("enable-datadog"),
		DatadogURL:     v.GetString("datadog-url"),
		DatadogHeaders: v.GetString("datadog-headers"),

		EnableNewRelic:  v.GetBool("enable-newrelic"),
		NewRelicURL:     v.GetString("newrelic-url"),
		NewRelicHeaders: v.GetString("newrelic-headers"),

		EnableCloudWatch: v.GetBool("enable-cloudwatch"),
		EnableECS:        v.GetBool("enable-ecs"),
		EnableMSK:        v.GetBool("enable-msk"),

		EnableRDS: v.GetBool("enable-rds"),

		EnableSQS: v.GetBool("enable-sqs"),

		EnableElastiCache: v.GetBool("enable-elasticache"),

		EnableEC2: v.GetBool("enable-ec2"),

		EnableOpenSearch: v.GetBool("enable-opensearch"),

		EnableLambda: v.GetBool("enable-lambda"),

		SecretsFile:    v.GetString("secrets-file"),
		SecretsFileErr: secretsErr,
		SkillsDir:      v.GetString("skills-dir"),

		EnableMCP:        v.GetBool("enable-mcp"),
		MCPConfig:        strings.TrimSpace(v.GetString("mcp-config")),
		MCPAllowMutating: v.GetBool("mcp-allow-mutating"),

		JSONOutput:    v.GetBool("json"),
		AuditFile:     v.GetString("audit-file"),
		LogFormat:     v.GetString("log-format"),
		LogLevel:      v.GetString("log-level"),
		LogFile:       v.GetString("log-file"),
		LogToolBodies: v.GetBool("log-tool-bodies"),
		OTelProtocol:  v.GetString("otel-protocol"),

		ContextSummarizationThreshold: v.GetFloat64(contextSummarizationThresholdKey),
		NoContextSummarization:        v.GetBool("no-context-summarization"),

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

	if cfg.ContextSummarizationThreshold == 0 && !v.IsSet(contextSummarizationThresholdKey) {
		cfg.ContextSummarizationThreshold = 0.8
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
// It also normalizes and clamps the budget's MaxContextTokens to NumCtx (emitting
// a warning to WarningWriter) if MaxContextTokens exceeds NumCtx when NumCtx >= 1024.
// It is exported so callers that mutate the config after Load (e.g. applying
// instruction-file front-matter overrides) can re-check it consistently.
func (c *Config) Validate() error {
	if c.SecretsFileErr != nil {
		return c.SecretsFileErr
	}

	if c.NumCtx >= 1024 && c.Budget.MaxContextTokens > c.NumCtx {
		LogWarning("WARNING: --max-context-tokens (%d) exceeds --num-ctx (%d). Clamping --max-context-tokens down to %d to avoid silent context truncation.\n", c.Budget.MaxContextTokens, c.NumCtx, c.NumCtx)
		c.Budget.MaxContextTokens = c.NumCtx
	}

	var errs []string
	c.validateLLM(&errs)
	c.validateBudget(&errs)
	c.validateLogging(&errs)
	c.validatePrometheus(&errs)
	c.validateInference(&errs)
	c.validateDatadog(&errs)
	c.validateNewRelic(&errs)
	c.validateOTel(&errs)
	c.validateCapabilities(&errs)
	c.validateWriteScope(&errs)
	c.validateRegionRequired(&errs)
	c.validateProxy(&errs)

	if math.IsNaN(c.ContextSummarizationThreshold) || math.IsInf(c.ContextSummarizationThreshold, 0) || c.ContextSummarizationThreshold <= 0 || c.ContextSummarizationThreshold > 1 {
		errs = append(errs, "context-summarization-threshold must be greater than 0.0 and less than or equal to 1.0")
	}

	if len(errs) > 0 {
		return fmt.Errorf("config: %s", strings.Join(errs, "; "))
	}
	return nil
}

func (c *Config) validateBudget(errs *[]string) {
	if c.Budget.MaxIterations < 0 {
		*errs = append(*errs, "max-iterations must be >= 0")
	}
	if c.Budget.MaxToolCalls < 0 {
		*errs = append(*errs, "max-tool-calls must be >= 0")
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

func (c *Config) validateOTel(errs *[]string) {
	p := strings.ToLower(c.OTelProtocol)
	switch p {
	case "", "grpc", "http/protobuf":
		if p != "" {
			c.OTelProtocol = p
		}
	default:
		*errs = append(*errs, fmt.Sprintf("otel-protocol: unrecognized value %q; must be grpc or http/protobuf", c.OTelProtocol))
	}
}

func (c *Config) validateInference(errs *[]string) {
	if c.NumCtx != 0 && c.NumCtx < 1024 {
		*errs = append(*errs, "num-ctx must be >= 1024 or 0 (server default)")
	}
	if c.NumPredict < 0 {
		*errs = append(*errs, "num-predict must be >= 0")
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

func (c *Config) validateCapabilities(errs *[]string) {
	if c.EnableHelmRollbackDeleteStale && !c.EnableHelmRollback {
		*errs = append(*errs, "--enable-helm-rollback-delete-stale requires --enable-helm-rollback")
	}
	if c.MCPAllowMutating && !c.EnableMCP {
		*errs = append(*errs, "--mcp-allow-mutating requires --enable-mcp")
	}
}

var regionRequiredFlags = []struct {
	enabled func(*Config) bool
	flag    string
}{
	{func(c *Config) bool { return c.EnableCloudWatch }, "enable-cloudwatch"},
	{func(c *Config) bool { return c.EnableRDS }, "enable-rds"},
	{func(c *Config) bool { return c.EnableSQS }, "enable-sqs"},
	{func(c *Config) bool { return c.EnableElastiCache }, "enable-elasticache"},
	{func(c *Config) bool { return c.EnableEC2 }, "enable-ec2"},
	{func(c *Config) bool { return c.EnableECS }, "enable-ecs"},
	{func(c *Config) bool { return c.EnableOpenSearch }, "enable-opensearch"},
	{func(c *Config) bool { return c.EnableMSK }, "enable-msk"},
	{func(c *Config) bool { return c.EnableLambda }, "enable-lambda"},
}

func (c *Config) validateProxy(errs *[]string) {
	c.ProxyURL = strings.TrimSpace(c.ProxyURL)
	if err := httpproxy.ValidateURL(c.ProxyURL); err != nil {
		*errs = append(*errs, err.Error())
	}
}

func (c *Config) validateRegionRequired(errs *[]string) {
	for _, f := range regionRequiredFlags {
		if f.enabled(c) && strings.TrimSpace(c.Region) == "" {
			*errs = append(*errs, fmt.Sprintf("--region is required when --%s is set", f.flag))
		}
	}
}

func (c *Config) validatePrometheus(errs *[]string) {
	if c.EnablePrometheus {
		if strings.TrimSpace(c.PrometheusURL) == "" {
			*errs = append(*errs, "--prometheus-url is required when --enable-prometheus is set")
		} else {
			u, err := url.Parse(c.PrometheusURL)
			switch {
			case err != nil:
				*errs = append(*errs, fmt.Sprintf("invalid --prometheus-url: %s", err))
			case u.Scheme != "http" && u.Scheme != "https":
				*errs = append(*errs, fmt.Sprintf("--prometheus-url must use http or https scheme (got %q)", u.Scheme))
			case u.Host == "":
				*errs = append(*errs, fmt.Sprintf("invalid --prometheus-url: missing host (got %q)", c.PrometheusURL))
			}
		}
	}
}

// parseClusters splits a comma-separated cluster flag value, trims whitespace,
// and deduplicates while preserving order. Returns nil when raw is empty.
func parseClusters(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool)
	for _, s := range parts {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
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
			validateTelemetryTarget("datadog", c.DatadogURL, errs)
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
			validateTelemetryTarget("newrelic", c.NewRelicURL, errs)
		}
	}
}

func validateTelemetryTarget(name, rawURL string, errs *[]string) {
	u, err := url.Parse(rawURL)
	switch {
	case err != nil:
		*errs = append(*errs, fmt.Sprintf("invalid --%s-url: %s", name, err))
	case u.Scheme != "http" && u.Scheme != "https":
		*errs = append(*errs, fmt.Sprintf("--%s-url must use http or https scheme (got %q)", name, u.Scheme))
	case u.Host == "":
		*errs = append(*errs, fmt.Sprintf("invalid --%s-url: missing host (got %q)", name, rawURL))
	case u.User != nil:
		*errs = append(*errs, fmt.Sprintf("invalid --%s-url: url must not contain userinfo/credentials", name))
	case u.RawQuery != "" || u.Fragment != "":
		*errs = append(*errs, fmt.Sprintf("invalid --%s-url: url must not contain query parameters or fragments", name))
	}
}

func (c *Config) validateLLM(errs *[]string) {
	c.Backend = strings.ToLower(strings.TrimSpace(c.Backend))
	if c.Backend == "" {
		c.Backend = BackendOllama
	}
	switch c.Backend {
	case BackendOllama, BackendVLLM, BackendLlamaCpp:
	default:
		*errs = append(*errs, fmt.Sprintf("invalid --backend %q: must be one of \"ollama\", \"vllm\", \"llamacpp\"", c.Backend))
	}

	ollamaHostSet := c.OllamaHostExplicit || (strings.TrimSpace(c.OllamaHost) != "" && strings.TrimSpace(c.OllamaHost) != DefaultOllamaHost)
	if c.Backend != BackendOllama && ollamaHostSet {
		*errs = append(*errs, fmt.Sprintf("--ollama-host cannot be used with --backend %s; use --llm-host instead", c.Backend))
	}
	if c.Backend == BackendOllama && strings.TrimSpace(c.LLMHost) != "" && ollamaHostSet {
		*errs = append(*errs, "--llm-host and --ollama-host cannot both be set with --backend ollama; use one or the other")
	}

	rawLLMHost := strings.TrimSpace(c.LLMHost)
	if rawLLMHost == "" {
		return
	}
	u, err := url.Parse(rawLLMHost)
	switch {
	case err != nil:
		*errs = append(*errs, fmt.Sprintf("invalid --llm-host: %s", err))
	case u.Scheme != "http" && u.Scheme != "https":
		*errs = append(*errs, fmt.Sprintf("--llm-host must use http or https scheme (got %q)", u.Scheme))
	case u.Host == "":
		*errs = append(*errs, fmt.Sprintf("invalid --llm-host: missing host (got %q)", rawLLMHost))
	case u.RawQuery != "" || u.Fragment != "":
		*errs = append(*errs, "invalid --llm-host: url must not contain query parameters or fragments")
	}
}

// EffectiveLLMHost resolves the backend server base URL for the configured
// backend while preserving existing OLLAMA_HOST behavior for Ollama.
func (c *Config) EffectiveLLMHost() string {
	b := strings.ToLower(strings.TrimSpace(c.Backend))
	if b == "" {
		b = BackendOllama
	}
	if host := strings.TrimSpace(c.LLMHost); host != "" {
		return host
	}
	switch b {
	case BackendVLLM:
		return DefaultVLLMHost
	case BackendLlamaCpp:
		return DefaultLlamaCppHost
	default:
		ollamaHost := strings.TrimSpace(c.OllamaHost)
		explicit := c.OllamaHostExplicit || (ollamaHost != "" && ollamaHost != DefaultOllamaHost)
		if explicit && ollamaHost != "" {
			return ollamaHost
		}
		if envHost := strings.TrimSpace(os.Getenv("OLLAMA_HOST")); envHost != "" {
			return envHost
		}
		if ollamaHost != "" {
			return ollamaHost
		}
		return DefaultOllamaHost
	}
}

// SetDefaults registers viper defaults from the canonical field registry
// (see Fields). Call before binding flags.
func SetDefaults(v *viper.Viper) {
	for _, f := range Fields() {
		v.SetDefault(f.Key, f.Default)
	}
}
