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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/config"
	"github.com/devops-thiago/opsllama/internal/guard"
)

func newViper() *viper.Viper {
	v := viper.New()
	config.SetDefaults(v)
	return v
}

func TestLoad_DefaultsAreValid(t *testing.T) {
	cfg, err := config.Load(newViper())
	require.NoError(t, err)
	assert.Equal(t, config.DefaultModel, cfg.Model)
	assert.NotZero(t, cfg.Budget.MaxIterations)
	assert.NotZero(t, cfg.Budget.MaxToolCalls)
	assert.NotZero(t, cfg.Budget.MaxRepeatedKey)
	assert.NotZero(t, cfg.Budget.MaxWallClock)
	assert.NotZero(t, cfg.Budget.MaxToolBytes)
	assert.NotZero(t, cfg.Budget.MaxContextTokens)
}

func TestLoad_CustomModel(t *testing.T) {
	v := newViper()
	v.Set("model", "llama3:8b")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.Equal(t, "llama3:8b", cfg.Model)
}

func TestLoad_EmptyModelFallsBackToDefault(t *testing.T) {
	v := newViper()
	v.Set("model", "")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.Equal(t, config.DefaultModel, cfg.Model)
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
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := newViper()
			v.Set(tt.key, tt.value)
			_, err := config.Load(v)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errSubstr)
		})
	}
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
	assert.Equal(t, def.MaxIterations, cfg.Budget.MaxIterations)
	assert.Equal(t, def.MaxToolCalls, cfg.Budget.MaxToolCalls)
	assert.Equal(t, def.MaxRepeatedKey, cfg.Budget.MaxRepeatedKey)
	assert.Equal(t, def.MaxWallClock, cfg.Budget.MaxWallClock)
	assert.Equal(t, def.MaxToolBytes, cfg.Budget.MaxToolBytes)
	assert.Equal(t, def.MaxContextTokens, cfg.Budget.MaxContextTokens)
}

func TestLoad_BudgetOverrides(t *testing.T) {
	v := newViper()
	v.Set("max-iterations", 5)
	v.Set("max-tool-calls", 10)
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.Equal(t, 5, cfg.Budget.MaxIterations)
	assert.Equal(t, 10, cfg.Budget.MaxToolCalls)
}

func TestLoad_JSONOutput(t *testing.T) {
	v := newViper()
	v.Set("json", true)
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.True(t, cfg.JSONOutput)
}

func TestLoad_Target(t *testing.T) {
	v := newViper()
	v.Set("cluster", "my-cluster")
	v.Set("region", "eu-west-1")
	v.Set("namespace", "production")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.Equal(t, "my-cluster", cfg.Cluster)
	assert.Equal(t, "eu-west-1", cfg.Region)
	assert.Equal(t, "production", cfg.Namespace)
}

func TestLoad_LoggingFlags(t *testing.T) {
	cfg, err := config.Load(newViper())
	require.NoError(t, err)
	assert.Equal(t, "info", cfg.LogLevel, "LogLevel must default to info")
	assert.Empty(t, cfg.LogFile, "LogFile must default to empty")
	assert.False(t, cfg.LogToolBodies, "LogToolBodies must default to false")

	v := newViper()
	v.Set("log-level", "debug")
	v.Set("log-file", "/tmp/test.log")
	v.Set("log-tool-bodies", true)
	cfg, err = config.Load(v)
	require.NoError(t, err)
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.Equal(t, "/tmp/test.log", cfg.LogFile)
	assert.True(t, cfg.LogToolBodies)
}

func TestLoad_ValidOTelProtocol(t *testing.T) {
	v := newViper()
	v.Set("otel-protocol", "Http/Protobuf")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.Equal(t, "http/protobuf", cfg.OTelProtocol)

	v = newViper()
	v.Set("otel-protocol", "GRPC")
	cfg, err = config.Load(v)
	require.NoError(t, err)
	assert.Equal(t, "grpc", cfg.OTelProtocol)
}

func TestSetDefaults_RegistersAllBudgetFields(t *testing.T) {
	v := viper.New()
	config.SetDefaults(v)
	assert.NotZero(t, v.GetInt("max-iterations"))
	assert.NotZero(t, v.GetInt("max-tool-calls"))
	assert.NotZero(t, v.GetInt("max-repeated-calls"))
	assert.NotZero(t, v.GetDuration("max-duration"))
	assert.NotZero(t, v.GetInt("max-tool-bytes"))
	assert.NotZero(t, v.GetInt("max-context-tokens"))
}

func TestLoad_MultiCluster_CommaList(t *testing.T) {
	v := newViper()
	v.Set("cluster", "prod-us-east-1,prod-eu-west-1")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.Equal(t, []string{"prod-us-east-1", "prod-eu-west-1"}, cfg.Clusters)
}

func TestLoad_MultiCluster_Whitespace(t *testing.T) {
	v := newViper()
	v.Set("cluster", " prod-us-east-1 , prod-eu-west-1 ")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.Equal(t, []string{"prod-us-east-1", "prod-eu-west-1"}, cfg.Clusters)
}

func TestLoad_MultiCluster_Dedup(t *testing.T) {
	v := newViper()
	v.Set("cluster", "prod,staging,prod")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.Equal(t, []string{"prod", "staging"}, cfg.Clusters)
}

func TestLoad_MultiCluster_Empty(t *testing.T) {
	v := newViper()
	v.Set("cluster", "")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.Empty(t, cfg.Clusters)
}

func TestLoad_MultiCluster_Single(t *testing.T) {
	v := newViper()
	v.Set("cluster", "my-cluster")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.Equal(t, []string{"my-cluster"}, cfg.Clusters)
}

func TestLoad_DeleteStaleRequiresHelmRollback(t *testing.T) {
	v := newViper()
	v.Set("enable-helm-rollback-delete-stale", true)
	// enable-helm-rollback intentionally left false.
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--enable-helm-rollback-delete-stale requires --enable-helm-rollback")
}

func TestLoad_DeleteStaleWithHelmRollback_OK(t *testing.T) {
	v := newViper()
	v.Set("enable-helm-rollback", true)
	v.Set("enable-helm-rollback-delete-stale", true)
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.True(t, cfg.EnableHelmRollback)
	assert.True(t, cfg.EnableHelmRollbackDeleteStale)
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
	assert.Contains(t, err.Error(), fmt.Sprintf("--%s is required", urlFlag))

	// 2. Invalid URL scheme (non-http/https)
	v2 := setupViper()
	v2.Set(enableFlag, true)
	v2.Set(urlFlag, "ftp://localhost")
	_, err = config.Load(v2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must use http or https scheme")

	// 3. Unparseable URL
	v3 := setupViper()
	v3.Set(enableFlag, true)
	v3.Set(urlFlag, "::invalid-url::")
	_, err = config.Load(v3)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --"+urlFlag)

	// 4. Missing Host in URL
	v4 := setupViper()
	v4.Set(enableFlag, true)
	v4.Set(urlFlag, "http://")
	_, err = config.Load(v4)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing host")

	// 5. Userinfo in URL (only for Datadog and NewRelic)
	if urlFlag == "datadog-url" || urlFlag == "newrelic-url" {
		v5 := setupViper()
		v5.Set(enableFlag, true)
		v5.Set(urlFlag, "https://user:pass@localhost")
		_, err = config.Load(v5)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must not contain userinfo/credentials")

		// 6. Query parameter in URL
		v6 := setupViper()
		v6.Set(enableFlag, true)
		v6.Set(urlFlag, "https://localhost/?token=secret")
		_, err = config.Load(v6)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must not contain query parameters or fragments")

		// 7. Fragment in URL
		v7 := setupViper()
		v7.Set(enableFlag, true)
		v7.Set(urlFlag, "https://localhost/#secret")
		_, err = config.Load(v7)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must not contain query parameters or fragments")
	}
}

func TestLoad_DatadogMissingHeaders(t *testing.T) {
	v := newViper()
	v.Set("enable-datadog", true)
	v.Set("datadog-headers", "")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--datadog-headers is required")
}

func TestLoad_NewRelicMissingHeaders(t *testing.T) {
	v := newViper()
	v.Set("enable-newrelic", true)
	v.Set("newrelic-headers", "")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--newrelic-headers is required")
}

func TestLoad_CloudWatchMissingRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-cloudwatch", true)
	v.Set("region", "")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--region is required when --enable-cloudwatch is set")
}

func TestLoad_CloudWatchWithRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-cloudwatch", true)
	v.Set("region", "us-east-1")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.True(t, cfg.EnableCloudWatch)
	assert.Equal(t, "us-east-1", cfg.Region)
}

func TestLoad_RDSMissingRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-rds", true)
	v.Set("region", "")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--region is required when --enable-rds is set")
}

func TestLoad_RDSWithRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-rds", true)
	v.Set("region", "us-east-1")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.True(t, cfg.EnableRDS)
	assert.Equal(t, "us-east-1", cfg.Region)
}

func TestLoad_SQSMissingRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-sqs", true)
	v.Set("region", "")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--region is required when --enable-sqs is set")
}

func TestLoad_SQSWithRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-sqs", true)
	v.Set("region", "us-east-1")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.True(t, cfg.EnableSQS)
	assert.Equal(t, "us-east-1", cfg.Region)
}

func TestLoad_ElastiCacheMissingRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-elasticache", true)
	v.Set("region", "")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--region is required when --enable-elasticache is set")
}

func TestLoad_ElastiCacheWithRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-elasticache", true)
	v.Set("region", "us-east-1")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.True(t, cfg.EnableElastiCache)
	assert.Equal(t, "us-east-1", cfg.Region)
}

func TestLoad_EC2MissingRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-ec2", true)
	v.Set("region", "")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--region is required when --enable-ec2 is set")
}

func TestLoad_EC2WithRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-ec2", true)
	v.Set("region", "us-east-1")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.True(t, cfg.EnableEC2)
	assert.Equal(t, "us-east-1", cfg.Region)
}

func TestLoad_ECSMissingRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-ecs", true)
	v.Set("region", "")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--region is required when --enable-ecs is set")
}

func TestLoad_ECSWithRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-ecs", true)
	v.Set("region", "us-east-1")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.True(t, cfg.EnableECS)
	assert.Equal(t, "us-east-1", cfg.Region)
}

func TestLoad_OpenSearchMissingRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-opensearch", true)
	v.Set("region", "")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--region is required when --enable-opensearch is set")
}

func TestLoad_OpenSearchWithRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-opensearch", true)
	v.Set("region", "us-east-1")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.True(t, cfg.EnableOpenSearch)
	assert.Equal(t, "us-east-1", cfg.Region)
}

func TestLoad_LambdaMissingRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-lambda", true)
	v.Set("region", "")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--region is required when --enable-lambda is set")
}

func TestLoad_LambdaWithRegion(t *testing.T) {
	v := newViper()
	v.Set("enable-lambda", true)
	v.Set("region", "us-east-1")
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.True(t, cfg.EnableLambda)
	assert.Equal(t, "us-east-1", cfg.Region)
}

func TestLoad_DatadogMalformedHeaders(t *testing.T) {
	v := newViper()
	v.Set("enable-datadog", true)
	v.Set("datadog-headers", "badpair") // no "=" → ParseHeaders returns nil
	v.Set("datadog-url", "https://api.datadoghq.com")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--datadog-headers contains no valid key=value pairs")
}

func TestLoad_NewRelicMalformedHeaders(t *testing.T) {
	v := newViper()
	v.Set("enable-newrelic", true)
	v.Set("newrelic-headers", "badpair") // no "=" → ParseHeaders returns nil
	v.Set("newrelic-url", "https://api.newrelic.com")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--newrelic-headers contains no valid key=value pairs")
}

// ─── Inference parameters ─────────────────────────────────────────────────────

func TestLoad_DefaultInferenceParams(t *testing.T) {
	cfg, err := config.Load(newViper())
	require.NoError(t, err)
	assert.Equal(t, config.DefaultNumCtx, cfg.NumCtx)
	assert.InDelta(t, config.DefaultTemperature, cfg.Temperature, 0.0001)
	assert.Equal(t, config.DefaultTopK, cfg.TopK)
	assert.InDelta(t, config.DefaultTopP, cfg.TopP, 0.0001)
	assert.InDelta(t, config.DefaultRepeatPenalty, cfg.RepeatPenalty, 0.0001)
	assert.Equal(t, 0, cfg.Seed)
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
	assert.Equal(t, 8192, cfg.NumCtx)
	assert.InDelta(t, 0.2, cfg.Temperature, 0.0001)
	assert.Equal(t, 20, cfg.TopK)
	assert.InDelta(t, 0.8, cfg.TopP, 0.0001)
	assert.InDelta(t, 1.3, cfg.RepeatPenalty, 0.0001)
	assert.Equal(t, 42, cfg.Seed)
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
	assert.Equal(t, config.DefaultNumCtx, v.GetInt("num-ctx"))
	assert.InDelta(t, config.DefaultTemperature, v.GetFloat64("temperature"), 0.0001)
	assert.Equal(t, config.DefaultTopK, v.GetInt("top-k"))
	assert.InDelta(t, config.DefaultTopP, v.GetFloat64("top-p"), 0.0001)
	assert.InDelta(t, config.DefaultRepeatPenalty, v.GetFloat64("repeat-penalty"), 0.0001)
	assert.Equal(t, 0, v.GetInt("seed"))
}

func TestLoad_ContextSummarizationThreshold_Default(t *testing.T) {
	v := newViper()
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.InDelta(t, 0.8, cfg.ContextSummarizationThreshold, 0.0001)
}

func TestLoad_ContextSummarizationThreshold_Valid(t *testing.T) {
	v := newViper()
	v.Set("context-summarization-threshold", 0.5)
	cfg, err := config.Load(v)
	require.NoError(t, err)
	assert.InDelta(t, 0.5, cfg.ContextSummarizationThreshold, 0.0001)

	v.Set("context-summarization-threshold", 1.0)
	cfg, err = config.Load(v)
	require.NoError(t, err)
	assert.InDelta(t, 1.0, cfg.ContextSummarizationThreshold, 0.0001)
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
	assert.Equal(t, 4096, cfg.Budget.MaxContextTokens)
	assert.Contains(t, buf.String(), "WARNING: --max-context-tokens (8192) exceeds --num-ctx (4096)")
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
	assert.Equal(t, 8192, cfg.Budget.MaxContextTokens)
	assert.Empty(t, buf.String())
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
	assert.Contains(t, err.Error(), "num-ctx")
	assert.Empty(t, buf.String())
}

func TestLoad_ClampMaxContextTokensDefaults(t *testing.T) {
	var buf bytes.Buffer
	oldWriter := config.WarningWriter()
	config.SetWarningWriter(&buf)

	v := newViper()
	cfg, err := config.Load(v)
	config.SetWarningWriter(oldWriter)

	require.NoError(t, err)
	assert.Equal(t, config.DefaultNumCtx, cfg.Budget.MaxContextTokens)

	defaultMaxTokens := guard.DefaultBudget().MaxContextTokens
	assert.Contains(t, buf.String(), fmt.Sprintf("WARNING: --max-context-tokens (%d) exceeds --num-ctx (%d)", defaultMaxTokens, config.DefaultNumCtx))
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
	assert.Contains(t, err.Error(), "must have 0600 permissions")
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
	assert.Equal(t, "xxx", cfg.DatadogHeaders)
}

func TestLoad_SecretsFile_NotExist(t *testing.T) {
	v := newViper()
	v.Set("secrets-file", "/nonexistent/secrets.env")

	_, err := config.Load(v)
	require.Error(t, err)
}
