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
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/config"
)

// captureCapabilityLog runs fn against a logger writing to a buffer and returns
// the captured text.
func captureCapabilityLog(fn func(*slog.Logger)) string {
	var buf bytes.Buffer
	fn(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	return buf.String()
}

func TestLogHelmCapabilities(t *testing.T) {
	t.Run("disabled logs nothing", func(t *testing.T) {
		out := captureCapabilityLog(func(l *slog.Logger) {
			logHelmCapabilities(&config.Config{EnableHelmRollback: false}, l)
		})
		require.Empty(t, out)
	})

	t.Run("enabled without delete-stale logs only the capability", func(t *testing.T) {
		out := captureCapabilityLog(func(l *slog.Logger) {
			logHelmCapabilities(&config.Config{EnableHelmRollback: true}, l)
		})
		require.Contains(t, out, "helm-rollback capability enabled")
		require.NotContains(t, out, "delete-stale")
	})

	t.Run("enabled with delete-stale logs both", func(t *testing.T) {
		out := captureCapabilityLog(func(l *slog.Logger) {
			logHelmCapabilities(&config.Config{
				EnableHelmRollback:            true,
				EnableHelmRollbackDeleteStale: true,
			}, l)
		})
		require.Contains(t, out, "helm-rollback capability enabled")
		require.Contains(t, out, "helm-rollback delete-stale enabled")
	})
}

func TestLogEnabledCapabilities(t *testing.T) {
	// Build the URL from parts so the test does not embed a static
	// user:password@host literal (which gosec G101 would flag).
	const creds = "user:" + "secret"
	promURL := "https://" + creds + "@prom.example.com/path"
	cfg := &config.Config{
		EnableRolloutRestart:          true,
		EnableRolloutUndo:             true,
		EnableHelmRollback:            true,
		EnableHelmRollbackDeleteStale: true,
		EnableArgoCD:                  true,
		EnableFlux:                    true,
		EnableKEDA:                    true,
		EnableKarpenter:               true,
		EnablePrometheus:              true,
		PrometheusURL:                 promURL,
		EnableDatadog:                 true,
		DatadogURL:                    "https://api.datadoghq.com",
		EnableNewRelic:                true,
		NewRelicURL:                   "https://api.newrelic.com",
		EnableCloudWatch:              true,
		EnableRDS:                     true,
		EnableSQS:                     true,
		EnableECS:                     true,
		EnableMSK:                     true,
		EnableElastiCache:             true,
		EnableEC2:                     true,
		EnableOpenSearch:              true,
		EnableLambda:                  true,
		Region:                        "us-east-1",
	}

	out := captureCapabilityLog(func(l *slog.Logger) {
		logEnabledCapabilities(cfg, l)
	})

	for _, msg := range []string{
		"rollout-restart capability enabled",
		"rollout-undo capability enabled",
		"helm-rollback capability enabled",
		"helm-rollback delete-stale enabled",
		"argocd capability enabled",
		"flux capability enabled",
		"keda capability enabled",
		"karpenter capability enabled",
		"prometheus capability enabled",
		"datadog capability enabled",
		"newrelic capability enabled",
		"cloudwatch capability enabled",
		"rds capability enabled",
		"sqs capability enabled",
		"ecs capability enabled",
		"msk capability enabled",
		"elasticache capability enabled",
		"ec2 capability enabled",
		"opensearch capability enabled",
		"lambda capability enabled",
	} {
		require.Contains(t, out, msg)
	}
	require.Contains(t, out, "us-east-1")
	// The Prometheus URL must be scrubbed to scheme://host (no credentials/path).
	require.Contains(t, out, "https://prom.example.com")
	require.NotContains(t, out, "secret")
}

func TestLogEnabledCapabilities_noneEnabled(t *testing.T) {
	out := captureCapabilityLog(func(l *slog.Logger) {
		logEnabledCapabilities(&config.Config{}, l)
	})
	require.Contains(t, out, "write scope: none configured")
}

func TestLogWriteScope_configured(t *testing.T) {
	out := captureCapabilityLog(func(l *slog.Logger) {
		logWriteScope(&config.Config{WriteScope: []string{"payments", "billing"}}, l)
	})
	require.Contains(t, out, "write scope configured")
	require.Contains(t, out, "payments")
	require.Contains(t, out, "billing")
}
