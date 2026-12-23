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

package config_test

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/config"
	"github.com/opsllama/opsllama/internal/guard"
)

func newViper() *viper.Viper {
	v := viper.New()
	config.SetDefaults(v)
	return v
}

func TestLoad_DefaultsAreValid(t *testing.T) {
	cfg, err := config.Load(newViper())
	require.NoError(t, err)
	require.Equal(t, config.DefaultModel, cfg.Model)
	require.Zero(t, cfg.Budget.MaxIterations)
	require.Zero(t, cfg.Budget.MaxToolCalls)
	require.NotZero(t, cfg.Budget.MaxRepeatedKey)
	require.NotZero(t, cfg.Budget.MaxWallClock)
	require.NotZero(t, cfg.Budget.MaxToolBytes)
	require.NotZero(t, cfg.Budget.MaxContextTokens)
}

func TestLoad_CustomModel(t *testing.T) {
	v := newViper()
	v.Set("model", "llama3:8b")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, "llama3:8b", cfg.Model)
}

func TestLoad_EmptyModelFallsBackToDefault(t *testing.T) {
	v := newViper()
	v.Set("model", "")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, config.DefaultModel, cfg.Model)
}

func TestLoad_ValidationErrors(t *testing.T) {
	tests := []struct {
		name      string
		key       string
		value     any
		errSubstr string
	}{
		{name: "invalid_max_iterations", key: "max-iterations", value: -1, errSubstr: "max-iterations"},
		{name: "invalid_max_tool_calls", key: "max-tool-calls", value: -1, errSubstr: "max-tool-calls"},
		{name: "invalid_log_level", key: "log-level", value: "debgu", errSubstr: "log-level"},
		{name: "invalid_log_format", key: "log-format", value: "xml", errSubstr: "log-format"},
		{name: "invalid_otel_protocol", key: "otel-protocol", value: "grpc/http", errSubstr: "otel-protocol"},
		{name: "invalid_repeated_calls", key: "max-repeated-calls", value: -1, errSubstr: "max-repeated-calls"},
		{name: "invalid_duration", key: "max-duration", value: -time.Second, errSubstr: "max-duration"},
		{name: "invalid_tool_bytes", key: "max-tool-bytes", value: -1, errSubstr: "max-tool-bytes"},
		{name: "invalid_context_tokens", key: "max-context-tokens", value: -1, errSubstr: "max-context-tokens"},
		{name: "invalid_num_ctx", key: "num-ctx", value: 512, errSubstr: "num-ctx"},
		{name: "invalid_num_predict", key: "num-predict", value: -1, errSubstr: "num-predict"},
		{name: "invalid_temperature_negative", key: "temperature", value: -0.1, errSubstr: "temperature"},
		{name: "invalid_top_k", key: "top-k", value: -1, errSubstr: "top-k"},
		{name: "invalid_top_p_too_high", key: "top-p", value: 1.5, errSubstr: "top-p"},
		{name: "invalid_top_p_negative", key: "top-p", value: -0.1, errSubstr: "top-p"},
		{name: "invalid_repeat_penalty_negative", key: "repeat-penalty", value: -1.0, errSubstr: "repeat-penalty"},
		{name: "invalid_temperature_too_high", key: "temperature", value: 2.1, errSubstr: "temperature"},
		{name: "invalid_seed", key: "seed", value: -1, errSubstr: "seed"},
		{name: "nan_temperature", key: "temperature", value: math.NaN(), errSubstr: "temperature"},
		{name: "inf_temperature", key: "temperature", value: math.Inf(1), errSubstr: "temperature"},
		{name: "nan_top_p", key: "top-p", value: math.NaN(), errSubstr: "top-p"},
		{name: "inf_repeat_penalty", key: "repeat-penalty", value: math.Inf(1), errSubstr: "repeat-penalty"},
		{name: "invalid_context_summarization_threshold_too_low", key: "context-summarization-threshold", value: 0.0, errSubstr: "context-summarization-threshold"},
		{name: "invalid_context_summarization_threshold_too_high", key: "context-summarization-threshold", value: 1.1, errSubstr: "context-summarization-threshold"},
		{name: "nan_context_summarization_threshold", key: "context-summarization-threshold", value: math.NaN(), errSubstr: "context-summarization-threshold"},
		{name: "inf_context_summarization_threshold", key: "context-summarization-threshold", value: math.Inf(1), errSubstr: "context-summarization-threshold"},
		{name: "invalid_proxy_scheme", key: "proxy", value: "ftp://proxy:21", errSubstr: "proxy"},
		{name: "invalid_proxy_malformed", key: "proxy", value: "://bad", errSubstr: "proxy"},
		{name: "invalid_proxy_missing_host", key: "proxy", value: "http://", errSubstr: "missing host"},
		{name: "invalid_proxy_parse", key: "proxy", value: "http://%zz", errSubstr: "invalid --proxy"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := newViper()
			v.Set(tt.key, tt.value)
			_, err := config.Load(v)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.errSubstr)
		})
	}
}

func TestLoad_ValidProxyURLs(t *testing.T) {
	for _, raw := range []string{
		"http://proxy:3128",
		"https://proxy:3128",
		"socks5://proxy:1080",
		"http://user:pass@proxy:3128",
	} {
		t.Run(raw, func(t *testing.T) {
			v := newViper()
			v.Set("proxy", raw)
			cfg, err := config.Load(v)
			require.NoError(t, err)
			require.Equal(t, raw, cfg.ProxyURL)
		})
	}
}

func TestLoad_ProxyURLWhitespaceNormalized(t *testing.T) {
	v := newViper()
	v.Set("proxy", "  http://proxy:3128  ")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, "http://proxy:3128", cfg.ProxyURL)
}

func TestLoad_ZeroBudgetFieldsSubstituteDefaults(t *testing.T) {
	v := viper.New()
	v.Set("max-iterations", 0)
	v.Set("max-tool-calls", 0)
	v.Set("max-repeated-calls", 0)
	v.Set("max-duration", time.Duration(0))
	v.Set("max-tool-bytes", 0)
	v.Set("max-context-tokens", 0)

	cfg, err := config.Load(v)
	require.NoError(t, err)

	def := guard.DefaultBudget()
	require.Equal(t, def.MaxIterations, cfg.Budget.MaxIterations)
	require.Equal(t, def.MaxToolCalls, cfg.Budget.MaxToolCalls)
	require.Equal(t, def.MaxRepeatedKey, cfg.Budget.MaxRepeatedKey)
	require.Equal(t, def.MaxWallClock, cfg.Budget.MaxWallClock)
	require.Equal(t, def.MaxToolBytes, cfg.Budget.MaxToolBytes)
	require.Equal(t, def.MaxContextTokens, cfg.Budget.MaxContextTokens)
}

func TestLoad_BudgetOverrides(t *testing.T) {
	v := newViper()
	v.Set("max-iterations", 5)
	v.Set("max-tool-calls", 10)
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, 5, cfg.Budget.MaxIterations)
	require.Equal(t, 10, cfg.Budget.MaxToolCalls)
}

func TestLoad_JSONOutput(t *testing.T) {
	v := newViper()
	v.Set("json", true)
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.True(t, cfg.JSONOutput)
}

func TestLoad_Target(t *testing.T) {
	v := newViper()
	v.Set("cluster", "my-cluster")
	v.Set("region", "eu-west-1")
	v.Set("namespace", "production")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, "my-cluster", cfg.Cluster)
	require.Equal(t, "eu-west-1", cfg.Region)
	require.Equal(t, "production", cfg.Namespace)
}

func TestLoad_LoggingFlags(t *testing.T) {
	cfg, err := config.Load(newViper())
	require.NoError(t, err)
	require.Equal(t, "info", cfg.LogLevel, "LogLevel must default to info")
	require.Empty(t, cfg.LogFile, "LogFile must default to empty")
	require.False(t, cfg.LogToolBodies, "LogToolBodies must default to false")

	v := newViper()
	v.Set("log-level", "debug")
	v.Set("log-file", "/tmp/test.log")
	v.Set("log-tool-bodies", true)
	cfg, err = config.Load(v)
	require.NoError(t, err)
	require.Equal(t, "debug", cfg.LogLevel)
	require.Equal(t, "/tmp/test.log", cfg.LogFile)
	require.True(t, cfg.LogToolBodies)
}

func TestLoad_ValidOTelProtocol(t *testing.T) {
	v := newViper()
	v.Set("otel-protocol", "Http/Protobuf")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, "http/protobuf", cfg.OTelProtocol)

	v = newViper()
	v.Set("otel-protocol", "GRPC")
	cfg, err = config.Load(v)
	require.NoError(t, err)
	require.Equal(t, "grpc", cfg.OTelProtocol)
}

func TestSetDefaults_RegistersAllBudgetFields(t *testing.T) {
	v := viper.New()
	config.SetDefaults(v)
	require.True(t, v.IsSet("max-iterations"))
	require.True(t, v.IsSet("max-tool-calls"))
	require.Zero(t, v.GetInt("max-iterations"))
	require.Zero(t, v.GetInt("max-tool-calls"))
	require.NotZero(t, v.GetInt("max-repeated-calls"))
	require.NotZero(t, v.GetDuration("max-duration"))
	require.NotZero(t, v.GetInt("max-tool-bytes"))
	require.NotZero(t, v.GetInt("max-context-tokens"))
}

func TestLoad_MultiCluster_CommaList(t *testing.T) {
	v := newViper()
	v.Set("cluster", "prod-us-east-1,prod-eu-west-1")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, []string{"prod-us-east-1", "prod-eu-west-1"}, cfg.Clusters)
}

func TestLoad_MultiCluster_Whitespace(t *testing.T) {
	v := newViper()
	v.Set("cluster", " prod-us-east-1 , prod-eu-west-1 ")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, []string{"prod-us-east-1", "prod-eu-west-1"}, cfg.Clusters)
}

func TestLoad_MultiCluster_Dedup(t *testing.T) {
	v := newViper()
	v.Set("cluster", "prod,staging,prod")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, []string{"prod", "staging"}, cfg.Clusters)
}

func TestLoad_MultiCluster_Empty(t *testing.T) {
	v := newViper()
	v.Set("cluster", "")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Empty(t, cfg.Clusters)
}

func TestLoad_MultiCluster_Single(t *testing.T) {
	v := newViper()
	v.Set("cluster", "my-cluster")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, []string{"my-cluster"}, cfg.Clusters)
}

func TestLoad_DeleteStaleRequiresHelmRollback(t *testing.T) {
	v := newViper()
	v.Set("enable-helm-rollback-delete-stale", true)
	// enable-helm-rollback intentionally left false.
	_, err := config.Load(v)
	require.Error(t, err)
	require.Contains(t, err.Error(), "--enable-helm-rollback-delete-stale requires --enable-helm-rollback")
}

func TestLoad_DeleteStaleWithHelmRollback_OK(t *testing.T) {
	v := newViper()
	v.Set("enable-helm-rollback", true)
	v.Set("enable-helm-rollback-delete-stale", true)
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.True(t, cfg.EnableHelmRollback)
	require.True(t, cfg.EnableHelmRollbackDeleteStale)
}

func TestLoad_PrometheusURLValidation(t *testing.T) {
	runURLValidationTests(t, "enable-prometheus", "prometheus-url")
}

func TestLoad_DatadogURLValidation(t *testing.T) {
	runURLValidationTests(t, "enable-datadog", "datadog-url")
}

func TestLoad_NewRelicURLValidation(t *testing.T) {
	runURLValidationTests(t, "enable-newrelic", "newrelic-url")
}

func runURLValidationTests(t *testing.T, enableFlag, urlFlag string) {
	t.Helper()

	// Helper to create viper with headers if needed
	setupViper := func() *viper.Viper {
		v := newViper()
		switch enableFlag {
		case "enable-datadog":
			v.Set("datadog-headers", "DD-API-KEY=xxx")
		case "enable-newrelic":
			v.Set("newrelic-headers", "API-Key=yyy")
		}
		return v
	}

	// 1. Missing URL when enabled
	v := setupViper()
	v.Set(enableFlag, true)
	v.Set(urlFlag, "")
	_, err := config.Load(v)
	require.Error(t, err)
	require.Contains(t, err.Error(), fmt.Sprintf("--%s is required", urlFlag))

	// 2. Invalid URL scheme (non-http/https)
	v2 := setupViper()
	v2.Set(enableFlag, true)
	v2.Set(urlFlag, "ftp://localhost")
	_, err = config.Load(v2)
	require.Error(t, err)
	require.Contains(t, err.Error(), "must use http or https scheme")

	// 3. Unparseable URL
	v3 := setupViper()
	v3.Set(enableFlag, true)
	v3.Set(urlFlag, "::invalid-url::")
	_, err = config.Load(v3)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid --"+urlFlag)

	// 4. Missing Host in URL
	v4 := setupViper()
	v4.Set(enableFlag, true)
	v4.Set(urlFlag, "http://")
	_, err = config.Load(v4)
	require.Error(t, err)
	require.Contains(t, err.Error(), "missing host")

	// 5. Userinfo in URL (only for Datadog and NewRelic)
	if urlFlag == "datadog-url" || urlFlag == "newrelic-url" {
		v5 := setupViper()
		v5.Set(enableFlag, true)
		v5.Set(urlFlag, "https://user:pass@localhost")
		_, err = config.Load(v5)
		require.Error(t, err)
		require.Contains(t, err.Error(), "must not contain userinfo/credentials")

		// 6. Query parameter in URL
		v6 := setupViper()
		v6.Set(enableFlag, true)
		v6.Set(urlFlag, "https://localhost/?token=secret")
		_, err = config.Load(v6)
		require.Error(t, err)
		require.Contains(t, err.Error(), "must not contain query parameters or fragments")

		// 7. Fragment in URL
		v7 := setupViper()
		v7.Set(enableFlag, true)
		v7.Set(urlFlag, "https://localhost/#secret")
		_, err = config.Load(v7)
		require.Error(t, err)
		require.Contains(t, err.Error(), "must not contain query parameters or fragments")
	}
}

func TestLoad_DatadogMissingHeaders(t *testing.T) {
	v := newViper()
	v.Set("enable-datadog", true)
	v.Set("datadog-headers", "")
	_, err := config.Load(v)
	require.Error(t, err)
	require.Contains(t, err.Error(), "--datadog-headers is required")
}

func TestLoad_NewRelicMissingHeaders(t *testing.T) {
	v := newViper()
	v.Set("enable-newrelic", true)
	v.Set("newrelic-headers", "")
	_, err := config.Load(v)
	require.Error(t, err)
	require.Contains(t, err.Error(), "--newrelic-headers is required")
}

func TestLoad_AWSFlagsRequireRegion(t *testing.T) {
	tests := []struct {
		flag    string
		wantErr string
	}{
		{"enable-cloudwatch", "--region is required when --enable-cloudwatch is set"},
		{"enable-rds", "--region is required when --enable-rds is set"},
		{"enable-sqs", "--region is required when --enable-sqs is set"},
		{"enable-elasticache", "--region is required when --enable-elasticache is set"},
		{"enable-ec2", "--region is required when --enable-ec2 is set"},
		{"enable-ecs", "--region is required when --enable-ecs is set"},
		{"enable-opensearch", "--region is required when --enable-opensearch is set"},
		{"enable-msk", "--region is required when --enable-msk is set"},
		{"enable-lambda", "--region is required when --enable-lambda is set"},
	}
	for _, tt := range tests {
		t.Run(tt.flag, func(t *testing.T) {
			v := newViper()
			v.Set(tt.flag, true)
			v.Set("region", "")
			_, err := config.Load(v)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestLoad_AWSFlagsWithRegion(t *testing.T) {
	tests := []struct {
		flag    string
		enabled func(*config.Config) bool
	}{
		{"enable-cloudwatch", func(c *config.Config) bool { return c.EnableCloudWatch }},
		{"enable-rds", func(c *config.Config) bool { return c.EnableRDS }},
		{"enable-sqs", func(c *config.Config) bool { return c.EnableSQS }},
		{"enable-elasticache", func(c *config.Config) bool { return c.EnableElastiCache }},
		{"enable-ec2", func(c *config.Config) bool { return c.EnableEC2 }},
		{"enable-ecs", func(c *config.Config) bool { return c.EnableECS }},
		{"enable-opensearch", func(c *config.Config) bool { return c.EnableOpenSearch }},
		{"enable-msk", func(c *config.Config) bool { return c.EnableMSK }},
		{"enable-lambda", func(c *config.Config) bool { return c.EnableLambda }},
	}
	for _, tt := range tests {
		t.Run(tt.flag, func(t *testing.T) {
			v := newViper()
			v.Set(tt.flag, true)
			v.Set("region", "us-east-1")
			cfg, err := config.Load(v)
			require.NoError(t, err)
			require.True(t, tt.enabled(cfg))
			require.Equal(t, "us-east-1", cfg.Region)
		})
	}
}

func TestLoad_DatadogMalformedHeaders(t *testing.T) {
	v := newViper()
	v.Set("enable-datadog", true)
	v.Set("datadog-headers", "badpair") // no "=" → ParseHeaders returns nil
	v.Set("datadog-url", "https://api.datadoghq.com")
	_, err := config.Load(v)
	require.Error(t, err)
	require.Contains(t, err.Error(), "--datadog-headers contains no valid key=value pairs")
}

func TestLoad_NewRelicMalformedHeaders(t *testing.T) {
	v := newViper()
	v.Set("enable-newrelic", true)
	v.Set("newrelic-headers", "badpair") // no "=" → ParseHeaders returns nil
	v.Set("newrelic-url", "https://api.newrelic.com")
	_, err := config.Load(v)
	require.Error(t, err)
	require.Contains(t, err.Error(), "--newrelic-headers contains no valid key=value pairs")
}

// ─── Inference parameters ─────────────────────────────────────────────────────

func TestLoad_DefaultInferenceParams(t *testing.T) {
	cfg, err := config.Load(newViper())
	require.NoError(t, err)
	require.Equal(t, config.DefaultNumCtx, cfg.NumCtx)
	require.InDelta(t, config.DefaultTemperature, cfg.Temperature, 0.0001)
	require.Equal(t, config.DefaultTopK, cfg.TopK)
	require.InDelta(t, config.DefaultTopP, cfg.TopP, 0.0001)
	require.InDelta(t, config.DefaultRepeatPenalty, cfg.RepeatPenalty, 0.0001)
	require.Equal(t, 0, cfg.Seed)
}

func TestLoad_CustomInferenceParams(t *testing.T) {
	v := newViper()
	v.Set("num-ctx", 8192)
	v.Set("temperature", 0.2)
	v.Set("top-k", 20)
	v.Set("top-p", 0.8)
	v.Set("repeat-penalty", 1.3)
	v.Set("seed", 42)
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, 8192, cfg.NumCtx)
	require.InDelta(t, 0.2, cfg.Temperature, 0.0001)
	require.Equal(t, 20, cfg.TopK)
	require.InDelta(t, 0.8, cfg.TopP, 0.0001)
	require.InDelta(t, 1.3, cfg.RepeatPenalty, 0.0001)
	require.Equal(t, 42, cfg.Seed)
}

func TestLoad_ZeroNumCtxIsAllowed(t *testing.T) {
	v := newViper()
	v.Set("num-ctx", 0)
	_, err := config.Load(v)
	require.NoError(t, err)
}

func TestLoad_RepeatPenaltyZeroIsValid(t *testing.T) {
	// 0.0 means "use server default" — not sent to Ollama — so it must be valid.
	v := newViper()
	v.Set("repeat-penalty", 0.0)
	_, err := config.Load(v)
	require.NoError(t, err)
}

func TestLoad_TemperatureZeroIsValid(t *testing.T) {
	v := newViper()
	v.Set("temperature", 0.0)
	_, err := config.Load(v)
	require.NoError(t, err)
}

func TestSetDefaults_RegistersInferenceFields(t *testing.T) {
	v := viper.New()
	config.SetDefaults(v)
	require.Equal(t, config.DefaultNumCtx, v.GetInt("num-ctx"))
	require.InDelta(t, config.DefaultTemperature, v.GetFloat64("temperature"), 0.0001)
	require.Equal(t, config.DefaultTopK, v.GetInt("top-k"))
	require.InDelta(t, config.DefaultTopP, v.GetFloat64("top-p"), 0.0001)
	require.InDelta(t, config.DefaultRepeatPenalty, v.GetFloat64("repeat-penalty"), 0.0001)
	require.Equal(t, 0, v.GetInt("seed"))
}

func TestLoad_ContextSummarizationThreshold_Default(t *testing.T) {
	v := newViper()
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.InDelta(t, 0.8, cfg.ContextSummarizationThreshold, 0.0001)
}

func TestLoad_ContextSummarizationThreshold_Valid(t *testing.T) {
	v := newViper()
	v.Set("context-summarization-threshold", 0.5)
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.InDelta(t, 0.5, cfg.ContextSummarizationThreshold, 0.0001)

	v.Set("context-summarization-threshold", 1.0)
	cfg, err = config.Load(v)
	require.NoError(t, err)
	require.InDelta(t, 1.0, cfg.ContextSummarizationThreshold, 0.0001)
}

func TestLoad_ClampMaxContextTokens(t *testing.T) {
	var buf bytes.Buffer
	oldWriter := config.WarningWriter()
	config.SetWarningWriter(&buf)

	v := newViper()
	v.Set("num-ctx", 4096)
	v.Set("max-context-tokens", 8192)
	cfg, err := config.Load(v)
	config.SetWarningWriter(oldWriter)

	require.NoError(t, err)
	require.Equal(t, 4096, cfg.Budget.MaxContextTokens)
	require.Contains(t, buf.String(), "WARNING: --max-context-tokens (8192) exceeds --num-ctx (4096)")
}

func TestLoad_NoClampWhenNumCtxZero(t *testing.T) {
	var buf bytes.Buffer
	oldWriter := config.WarningWriter()
	config.SetWarningWriter(&buf)

	v := newViper()
	v.Set("num-ctx", 0)
	v.Set("max-context-tokens", 8192)
	cfg, err := config.Load(v)
	config.SetWarningWriter(oldWriter)

	require.NoError(t, err)
	require.Equal(t, 8192, cfg.Budget.MaxContextTokens)
	require.Empty(t, buf.String())
}

func TestLoad_NoClampWhenNumCtxInvalid(t *testing.T) {
	var buf bytes.Buffer
	oldWriter := config.WarningWriter()
	config.SetWarningWriter(&buf)

	v := newViper()
	v.Set("num-ctx", 512)
	v.Set("max-context-tokens", 8192)
	_, err := config.Load(v)
	config.SetWarningWriter(oldWriter)

	require.Error(t, err)
	require.Contains(t, err.Error(), "num-ctx")
	require.Empty(t, buf.String())
}

func TestLoad_ClampMaxContextTokensDefaults(t *testing.T) {
	var buf bytes.Buffer
	oldWriter := config.WarningWriter()
	config.SetWarningWriter(&buf)

	v := newViper()
	cfg, err := config.Load(v)
	config.SetWarningWriter(oldWriter)

	require.NoError(t, err)
	defaultMaxTokens := guard.DefaultBudget().MaxContextTokens
	require.Equal(t, config.DefaultNumCtx, defaultMaxTokens)
	require.Equal(t, config.DefaultNumCtx, cfg.Budget.MaxContextTokens)
	require.Empty(t, buf.String(), "default num-ctx and max-context-tokens should match without emitting a clamp warning")
}

func TestPrometheusHeaders_IsSecretAndLoadedFromSecretsFile(t *testing.T) {
	config.ExportResetOverriddenSecrets()
	t.Cleanup(config.ExportResetOverriddenSecrets)

	require.True(t, config.IsSecret("prometheus-headers"))

	tmpDir := t.TempDir()
	secretsPath := filepath.Join(tmpDir, "secrets.env")
	require.NoError(t, os.WriteFile(secretsPath, []byte("PROMETHEUS_HEADERS=Authorization=Bearer tok-123\n"), 0o600))

	v := newViper()
	v.Set("secrets-file", secretsPath)
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, "Authorization=Bearer tok-123", cfg.PrometheusHeaders)
	require.True(t, config.OverriddenSecrets["prometheus-headers"])
}

func TestLoad_SecretsFile_InvalidPermissions(t *testing.T) {
	config.ExportResetOverriddenSecrets()
	t.Cleanup(config.ExportResetOverriddenSecrets)
	if runtime.GOOS == "windows" {
		t.Skip("skipping unix permissions test on Windows")
	}

	tmpDir := t.TempDir()
	secretsPath := filepath.Join(tmpDir, "secrets.env")
	err := os.WriteFile(secretsPath, []byte("DATADOG_HEADERS=xxx"), 0o644) //nolint:gosec
	require.NoError(t, err)

	v := newViper()
	v.Set("secrets-file", secretsPath)

	_, err = config.Load(v)
	require.Error(t, err)
	require.Contains(t, err.Error(), "must have 0600 permissions")
}

func TestLoad_SecretsFile_Valid(t *testing.T) {
	config.ExportResetOverriddenSecrets()
	t.Cleanup(config.ExportResetOverriddenSecrets)
	tmpDir := t.TempDir()
	secretsPath := filepath.Join(tmpDir, "secrets.env")
	err := os.WriteFile(secretsPath, []byte("DATADOG_HEADERS=xxx"), 0o600)
	require.NoError(t, err)

	v := newViper()
	v.Set("secrets-file", secretsPath)

	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, "xxx", cfg.DatadogHeaders)
}

func TestLoad_ProxyURL_WhitespaceOnlyTreatedAsEmpty(t *testing.T) {
	v := newViper()
	v.Set("proxy", "   ")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Empty(t, cfg.ProxyURL)
}

func TestLoad_SecretsFile_NotExist(t *testing.T) {
	v := newViper()
	v.Set("secrets-file", "/nonexistent/secrets.env")

	_, err := config.Load(v)
	require.Error(t, err)
}

func TestConfig_BackendValidationAndDefaults(t *testing.T) {
	t.Setenv("OLLAMA_HOST", "")

	v := newViper()
	cfg, err := config.Load(v)
	require.NoError(t, err)
	require.Equal(t, config.BackendOllama, cfg.Backend)
	require.Equal(t, config.DefaultOllamaHost, cfg.EffectiveLLMHost())

	vv := newViper()
	vv.Set("backend", "vllm")
	cfgV, err := config.Load(vv)
	require.NoError(t, err)
	require.Equal(t, config.BackendVLLM, cfgV.Backend)
	require.Equal(t, config.DefaultVLLMHost, cfgV.EffectiveLLMHost())

	vl := newViper()
	vl.Set("backend", "llamacpp")
	cfgL, err := config.Load(vl)
	require.NoError(t, err)
	require.Equal(t, config.BackendLlamaCpp, cfgL.Backend)
	require.Equal(t, config.DefaultLlamaCppHost, cfgL.EffectiveLLMHost())

	// Explicit --llm-host overrides default.
	vl.Set("llm-host", "http://gpu-01.internal:9000/v1")
	cfgLH, err := config.Load(vl)
	require.NoError(t, err)
	require.Equal(t, "http://gpu-01.internal:9000/v1", cfgLH.EffectiveLLMHost())

	// Invalid backend rejected.
	vi := newViper()
	vi.Set("backend", "openai")
	_, err = config.Load(vi)
	require.Error(t, err)
	require.Contains(t, err.Error(), `invalid --backend "openai"`)

	// Invalid --llm-host URLs rejected.
	for _, bad := range []string{"://bad", "ftp://localhost:8000", "http:///nohost", "http://localhost:8000?a=1", "http://localhost:8000#frag"} {
		vb := newViper()
		vb.Set("backend", "vllm")
		vb.Set("llm-host", bad)
		_, err = config.Load(vb)
		require.Error(t, err, "expected error for llm-host %q", bad)
	}

	// EffectiveLLMHost handles empty backend, OLLAMA_HOST fallback, explicit override, and empty OllamaHost.
	empty := &config.Config{}
	require.Equal(t, config.DefaultOllamaHost, empty.EffectiveLLMHost())

	t.Setenv("OLLAMA_HOST", "http://env-ollama:11434")
	require.Equal(t, "http://env-ollama:11434", (&config.Config{Backend: config.BackendOllama, OllamaHost: config.DefaultOllamaHost}).EffectiveLLMHost())
	require.Equal(t, "http://explicit:11434", (&config.Config{Backend: config.BackendOllama, OllamaHost: "http://explicit:11434", OllamaHostExplicit: true}).EffectiveLLMHost())
	t.Setenv("OLLAMA_HOST", "")
	require.Equal(t, config.DefaultOllamaHost, (&config.Config{Backend: config.BackendOllama}).EffectiveLLMHost())
}

func TestConfig_OllamaHostConflictWithNonOllamaBackend(t *testing.T) {
	t.Setenv("OPSLLAMA_OLLAMA_HOST", "")

	// Non-default ollama-host with vllm fails.
	v := newViper()
	v.Set("backend", "vllm")
	v.Set("ollama-host", "http://gpu:11434")
	_, err := config.Load(v)
	require.Error(t, err)
	require.Contains(t, err.Error(), "--ollama-host cannot be used with --backend vllm")

	// Explicit default ollama-host with llamacpp fails.
	cfgExp := config.Parse(newViper())
	cfgExp.Backend = config.BackendLlamaCpp
	cfgExp.OllamaHost = config.DefaultOllamaHost
	cfgExp.OllamaHostExplicit = true
	err = cfgExp.Validate()
	require.Error(t, err)
	require.Contains(t, err.Error(), "--ollama-host cannot be used with --backend llamacpp")

	// Both --llm-host and explicit --ollama-host with ollama fails.
	cfgBoth := config.Parse(newViper())
	cfgBoth.Backend = config.BackendOllama
	cfgBoth.LLMHost = "http://localhost:11434"
	cfgBoth.OllamaHost = "http://gpu:11434"
	cfgBoth.OllamaHostExplicit = true
	err = cfgBoth.Validate()
	require.Error(t, err)
	require.Contains(t, err.Error(), "--llm-host and --ollama-host cannot both be set")

	// Untouched default ollama-host with vllm succeeds.
	vu := newViper()
	vu.Set("backend", "vllm")
	_, err = config.Load(vu)
	require.NoError(t, err)
}

func TestConfig_LLMAPIKeySecretRedactionAndSecretsFile(t *testing.T) {
	config.ExportResetOverriddenSecrets()
	t.Cleanup(config.ExportResetOverriddenSecrets)

	require.True(t, config.IsSecret("llm-api-key"))

	tmpDir := t.TempDir()
	secretsPath := filepath.Join(tmpDir, "secrets.env")
	require.NoError(t, os.WriteFile(secretsPath, []byte("LLM_API_KEY=sk-local-secret-42\n"), 0o600))

	v := newViper()
	v.Set("secrets-file", secretsPath)
	require.NoError(t, config.ApplySecrets(v))

	cfg := config.Parse(v)
	require.Equal(t, "sk-local-secret-42", cfg.LLMAPIKey)
	require.True(t, config.OverriddenSecrets["llm-api-key"])

	rs := config.ResolveAll(v, nil, nil)
	resolved := resolvedByKey(rs, "llm-api-key")
	require.Equal(t, "[REDACTED]", resolved.Value)
	require.Equal(t, config.SourceSecretsFile, resolved.Source)
}
