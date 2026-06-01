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

package integration

import (
	"strings"
	"testing"

	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

// metricsUnavailableMsg is the substring k8s_top_nodes reports when the
// metrics-server API is not installed.
const metricsUnavailableMsg = "metrics-server is not available"

// TestMetricsServerUnavailable verifies the metrics path degrades gracefully:
// when metrics-server is absent (the default for a fresh kind cluster),
// k8s_top_nodes returns OutcomeOK with an explanatory summary instead of an
// error. If the target cluster does happen to have metrics-server installed,
// the test skips because the unavailable scenario is not reproducible there.
func TestMetricsServerUnavailable(t *testing.T) {
	requireEnabled(t)

	out := runTool(t, k8stools.TopNodesTool{}, map[string]any{})
	if out.Outcome != "ok" {
		t.Fatalf("top_nodes outcome=%s summary=%s error=%s", out.Outcome, out.Summary, out.Error)
	}
	if !strings.Contains(out.Summary, metricsUnavailableMsg) {
		t.Skipf("metrics-server appears installed (summary=%q); unavailable scenario not applicable", out.Summary)
	}
}
