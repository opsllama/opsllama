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

func TestLoad_InvalidMaxIterations(t *testing.T) {
	v := newViper()
	v.Set("max-iterations", -1)
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max-iterations")
}

func TestLoad_InvalidMaxToolCalls(t *testing.T) {
	v := newViper()
	v.Set("max-tool-calls", -1)
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max-tool-calls")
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
	assert.Equal(t, "", cfg.LogFile, "LogFile must default to empty")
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

func TestLoad_InvalidLogLevel(t *testing.T) {
	v := newViper()
	v.Set("log-level", "debgu")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "log-level")
}

func TestLoad_InvalidLogFormat(t *testing.T) {
	v := newViper()
	v.Set("log-format", "xml")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "log-format")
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

func TestLoad_InvalidRepeatedCalls(t *testing.T) {
	v := newViper()
	v.Set("max-repeated-calls", -1)
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max-repeated-calls")
}

func TestLoad_InvalidDuration(t *testing.T) {
	v := newViper()
	v.Set("max-duration", -time.Second)
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max-duration")
}

func TestLoad_InvalidToolBytes(t *testing.T) {
	v := newViper()
	v.Set("max-tool-bytes", -1)
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max-tool-bytes")
}

func TestLoad_InvalidContextTokens(t *testing.T) {
	v := newViper()
	v.Set("max-context-tokens", -1)
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max-context-tokens")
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

func TestLoad_PrometheusURLValidation(t *testing.T) {
	// 1. Missing URL when enable-prometheus is true
	v := newViper()
	v.Set("enable-prometheus", true)
	v.Set("prometheus-url", "")
	_, err := config.Load(v)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--prometheus-url is required")

	// 2. Invalid URL scheme (non-http/https)
	v2 := newViper()
	v2.Set("enable-prometheus", true)
	v2.Set("prometheus-url", "ftp://localhost:9090")
	_, err = config.Load(v2)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must use http or https scheme")

	// 3. Unparseable URL
	v3 := newViper()
	v3.Set("enable-prometheus", true)
	v3.Set("prometheus-url", "::invalid-url::")
	_, err = config.Load(v3)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --prometheus-url")

	// 4. Missing Host in URL
	v4 := newViper()
	v4.Set("enable-prometheus", true)
	v4.Set("prometheus-url", "http://")
	_, err = config.Load(v4)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing host")
}
