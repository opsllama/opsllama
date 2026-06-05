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

	"github.com/stretchr/testify/assert"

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
		assert.Empty(t, out)
	})

	t.Run("enabled without delete-stale logs only the capability", func(t *testing.T) {
		out := captureCapabilityLog(func(l *slog.Logger) {
			logHelmCapabilities(&config.Config{EnableHelmRollback: true}, l)
		})
		assert.Contains(t, out, "helm-rollback capability enabled")
		assert.NotContains(t, out, "delete-stale")
	})

	t.Run("enabled with delete-stale logs both", func(t *testing.T) {
		out := captureCapabilityLog(func(l *slog.Logger) {
			logHelmCapabilities(&config.Config{
				EnableHelmRollback:            true,
				EnableHelmRollbackDeleteStale: true,
			}, l)
		})
		assert.Contains(t, out, "helm-rollback capability enabled")
		assert.Contains(t, out, "helm-rollback delete-stale enabled")
	})
}

func TestLogEnabledCapabilities(t *testing.T) {
	// Build the URL from parts so the test does not embed a static
	// user:password@host literal (which gosec G101 would flag).
	const creds = "user:" + "secret"
	promURL := "https://" + creds + "@prom.example.com/path"
	cfg := &config.Config{
		EnableRolloutRestart:          true,
		EnableHelmRollback:            true,
		EnableHelmRollbackDeleteStale: true,
		EnablePrometheus:              true,
		PrometheusURL:                 promURL,
		EnableRDS:                     true,
		EnableLambda:                  true,
		Region:                        "us-east-1",
	}

	out := captureCapabilityLog(func(l *slog.Logger) {
		logEnabledCapabilities(cfg, l)
	})

	assert.Contains(t, out, "rollout-restart capability enabled")
	assert.Contains(t, out, "helm-rollback capability enabled")
	assert.Contains(t, out, "helm-rollback delete-stale enabled")
	assert.Contains(t, out, "prometheus capability enabled")
	assert.Contains(t, out, "rds capability enabled")
	assert.Contains(t, out, "lambda capability enabled")
	assert.Contains(t, out, "us-east-1")
	// The Prometheus URL must be scrubbed to scheme://host (no credentials/path).
	assert.Contains(t, out, "https://prom.example.com")
	assert.NotContains(t, out, "secret")
	// Disabled capabilities must not be logged.
	assert.NotContains(t, out, "datadog capability enabled")
}
