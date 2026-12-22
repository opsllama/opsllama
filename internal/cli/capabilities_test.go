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
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/config"
	"github.com/opsllama/opsllama/internal/telemetry"
	"github.com/opsllama/opsllama/internal/testfakes"
	"github.com/opsllama/opsllama/internal/tools/preflight"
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

func TestLogAWSStatus(t *testing.T) {
	t.Run("aws client configured logs nothing", func(t *testing.T) {
		out := captureCapabilityLog(func(l *slog.Logger) {
			logAWSStatus(&config.Config{}, &clients.AWSClients{}, l)
		})
		require.Empty(t, out)
	})

	t.Run("no client and no region logs region hint", func(t *testing.T) {
		out := captureCapabilityLog(func(l *slog.Logger) {
			logAWSStatus(&config.Config{}, nil, l)
		})
		require.Equal(t, 1, strings.Count(out, "AWS tools not configured"))
		require.Contains(t, out, preflight.AWSNoRegionHint)
	})

	t.Run("no client and whitespace region logs region hint", func(t *testing.T) {
		out := captureCapabilityLog(func(l *slog.Logger) {
			logAWSStatus(&config.Config{Region: "  "}, nil, l)
		})
		require.Equal(t, 1, strings.Count(out, "AWS tools not configured"))
		require.Contains(t, out, preflight.AWSNoRegionHint)
	})

	t.Run("no client with region logs provider hint", func(t *testing.T) {
		out := captureCapabilityLog(func(l *slog.Logger) {
			logAWSStatus(&config.Config{Region: "us-east-1"}, nil, l)
		})
		require.Equal(t, 1, strings.Count(out, "AWS tools not configured"))
		require.Contains(t, out, preflight.AWSNoClientHint)
	})
}

func TestInitRunContext_KubeconfigNoRegion_LogsAWSHintOnce(t *testing.T) {
	fakeSrv := testfakes.NewFakeOllamaServer(t, nil)
	t.Setenv("OLLAMA_HOST", fakeSrv.URL)

	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))
	t.Setenv("HOME", dir)

	cfg := &config.Config{
		Model:      "test-model",
		OllamaHost: fakeSrv.URL,
		Kubeconfig: kf,
	}
	cfg.ApplyBudgetDefaults()

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	rc, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, logger)
	require.NoError(t, err)
	require.NotNil(t, rc)
	require.Nil(t, rc.deps.AWS)
	defer rc.ollamaClient.Close()
	defer func() { _ = rc.auditWriter.Close() }()

	out := buf.String()
	require.Equal(t, 1, strings.Count(out, "AWS tools not configured"))
	require.Contains(t, out, preflight.AWSNoRegionHint)
}
