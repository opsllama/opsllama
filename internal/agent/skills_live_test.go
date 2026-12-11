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

package agent_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/modelbench"
	"github.com/opsllama/opsllama/internal/ollama"
	"github.com/opsllama/opsllama/internal/skills"
)

func TestLiveOllama_SkillLoading(t *testing.T) {
	if os.Getenv("OPSLLAMA_LIVE_OLLAMA_TEST") == "" {
		t.Skip("set OPSLLAMA_LIVE_OLLAMA_TEST=1 to run live Ollama skill-loading test")
	}

	model := os.Getenv("OPSLLAMA_TEST_MODEL")
	if model == "" {
		model = "qwen4:35b-a3b-q4_K_M"
	}

	cat, err := skills.Discover([]string{filepath.Join("..", "..", "examples", "skills")})
	require.NoError(t, err)
	require.Equal(t, 7, cat.Len())

	client, err := ollama.New(model, ollama.Options{
		NumCtx:     131072,
		NumPredict: 8192,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		if tr, ok := http.DefaultTransport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	})
	require.NoError(t, client.Ping(context.Background()))

	meta := modelbench.ModelMeta{Name: model}
	for _, sc := range modelbench.DiagnosticScenarios() {
		t.Run(sc.Name, func(t *testing.T) {
			report, res, runErr := modelbench.RunSingleTrial(
				context.Background(), client, cat, sc, 1, meta, 3*time.Minute,
			)
			require.NoError(t, runErr)
			t.Logf("model=%s scenario=%s skill_loaded=%v found_cause=%v unsupported=%d status=%s summary=%q",
				model, sc.Name, res.SkillLoaded, res.FoundExpectedCause, res.UnsupportedClaims, report.Status, report.Summary)
			require.True(t, res.SkillLoaded, "expected read_skill(%q) to succeed", sc.ExpectedSkill)
			require.True(t, res.FoundExpectedCause, "expected report to identify %q; status=%s summary=%q", sc.GroundTruth, report.Status, report.Summary)
			require.Zero(t, res.UnsupportedClaims, "unexpected unsupported claims: %v", res.UnsupportedReasons)
		})
	}
}
