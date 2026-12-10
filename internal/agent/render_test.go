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

package agent

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// cachedEvidenceReport models a run where a cached tool result was cited twice:
// the endpoint check and the unhealthy-pod listing each appear again with only
// formatting differences, while distinct findings from the same tool are kept.
func cachedEvidenceReport() FinalReport {
	return FinalReport{
		Status:  StatusFindingsOnly,
		Summary: "checkout-api is crash-looping and its Service has no endpoints",
		Evidence: []EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "checkout-api: 0 endpoints"},
			{Tool: "k8s_list_unhealthy_pods", Finding: "checkout-api-7d9f: CrashLoopBackOff, exit 1"},
			// cache_hit replays: same tool and finding, only formatting differs.
			{Tool: "k8s_check_endpoints", Finding: "  checkout-api:   0  endpoints "},
			{Tool: "k8s_list_failing_workloads", Finding: "checkout-api: rollout degraded"},
			// Same tool, different finding: must stay.
			{Tool: "k8s_check_endpoints", Finding: "checkout-api: 3 endpoints in default"},
			{Tool: "k8s_list_unhealthy_pods", Finding: "CHECKOUT-API-7D9F:   CrashLoopBackOff, exit 1"},
		},
		Hypotheses: []HypothesisItem{
			{Claim: "The rollout is blocked by an unavailable image", ConfirmBy: "Inspect the deployment events"},
		},
		NextAction: "Inspect the endpoints and the failing rollout.",
		Confidence: "high",
	}
}

func expectedDeduplicatedEvidence() []EvidenceItem {
	return []EvidenceItem{
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 0 endpoints"},
		{Tool: "k8s_list_unhealthy_pods", Finding: "checkout-api-7d9f: CrashLoopBackOff, exit 1"},
		{Tool: "k8s_list_failing_workloads", Finding: "checkout-api: rollout degraded"},
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 3 endpoints in default"},
	}
}

func TestRender_JSONDeduplicatesEvidence(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, Render(&buf, cachedEvidenceReport(), true))

	var got FinalReport
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	// First-seen evidence text is kept, not the normalized replay text.
	require.Equal(t, expectedDeduplicatedEvidence(), got.Evidence)
	require.Equal(t, StatusFindingsOnly, got.Status)
	require.Equal(t, "high", got.Confidence)
	require.Equal(t, cachedEvidenceReport().Hypotheses, got.Hypotheses)
	require.NotContains(t, buf.String(), "0  endpoints")
}

func TestRender_TextDeduplicatesEvidence(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, Render(&buf, cachedEvidenceReport(), false))
	out := buf.String()

	// The two normalized cache_hit replays are gone; the distinct finding stays.
	require.Equal(t, 1, strings.Count(out, "checkout-api: 0 endpoints"))
	require.Equal(t, 1, strings.Count(out, "CrashLoopBackOff"))
	require.Equal(t, 1, strings.Count(out, "rollout degraded"))
	require.NotContains(t, out, "0  endpoints")
	require.Contains(t, out, "Hypotheses (unconfirmed)")
	require.Contains(t, out, "The rollout is blocked by an unavailable image")

	// Unique entries keep their original order.
	first := strings.Index(out, "checkout-api: 0 endpoints")
	second := strings.Index(out, "checkout-api-7d9f: CrashLoopBackOff")
	third := strings.Index(out, "checkout-api: rollout degraded")
	fourth := strings.Index(out, "checkout-api: 3 endpoints in default")
	require.NotEqual(t, -1, first)
	require.Less(t, first, second)
	require.Less(t, second, third)
	require.Less(t, third, fourth)
}

func TestRender_DifferentFindingsFromOneToolAreKept(t *testing.T) {
	// Two different findings from one tool are separate observations and must
	// both survive rendering; only the repeated observation is removed.
	report := FinalReport{
		Status:  StatusFindingsOnly,
		Summary: "two pods restarted",
		Evidence: []EvidenceItem{
			{Tool: "k8s_get_pod", Finding: "api-0 restarted 3 times"},
			{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"},
			{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"}, // cache_hit replay
		},
		NextAction: "Inspect both pods.",
		Confidence: "high",
	}

	var jsonBuf bytes.Buffer
	require.NoError(t, Render(&jsonBuf, report, true))
	var gotJSON FinalReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &gotJSON))
	require.Equal(t, []EvidenceItem{
		{Tool: "k8s_get_pod", Finding: "api-0 restarted 3 times"},
		{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"},
	}, gotJSON.Evidence)

	var textBuf bytes.Buffer
	require.NoError(t, Render(&textBuf, report, false))
	require.Equal(t, 1, strings.Count(textBuf.String(), "api-0 restarted 3 times"))
	require.Equal(t, 1, strings.Count(textBuf.String(), "api-1 restarted 5 times"))
}

func TestRender_NormalizedFindingsAreDeduplicated(t *testing.T) {
	// A replay can differ in surrounding whitespace, internal whitespace and
	// case; all three differences must still be recognized as one observation.
	report := FinalReport{
		Status:  StatusFindingsOnly,
		Summary: "one repeated observation",
		Evidence: []EvidenceItem{
			{Tool: "k8s_get_pod", Finding: "api-0 restarted 3 times"},
			{Tool: "k8s_get_pod", Finding: "  API-0   restarted   3 TIMES "},
			{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"},
		},
		NextAction: "Inspect both pods.",
		Confidence: "high",
	}

	var jsonBuf bytes.Buffer
	require.NoError(t, Render(&jsonBuf, report, true))
	var gotJSON FinalReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &gotJSON))
	require.Equal(t, []EvidenceItem{
		{Tool: "k8s_get_pod", Finding: "api-0 restarted 3 times"},
		{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"},
	}, gotJSON.Evidence)
}

func TestFinalReport_RealPathDedup(t *testing.T) {
	// The schema and prompt only allow "tool" and "finding". Feed a
	// schema-valid payload through the real validation and both renderers.
	raw := json.RawMessage(`{
		"status": "findings_only",
		"summary": "checkout-api has no endpoints",
		"next_action": "Inspect the endpoints",
		"confidence": "high",
		"evidence": [
			{"tool": "k8s_check_endpoints", "finding": "checkout-api: 0 endpoints"},
			{"tool": "k8s_check_endpoints", "finding": "  checkout-api:   0  ENDPOINTS "},
			{"tool": "k8s_check_endpoints", "finding": "checkout-api: 0 endpoints (cache_hit)"},
			{"tool": "k8s_check_endpoints", "finding": "checkout-api: 3 endpoints in default"}
		]
	}`)
	report, err := validateFinalReport(raw)
	require.NoError(t, err)
	require.Len(t, report.Evidence, 4)

	want := []EvidenceItem{
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 0 endpoints"},
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 0 endpoints (cache_hit)"},
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 3 endpoints in default"},
	}

	var jsonBuf bytes.Buffer
	require.NoError(t, Render(&jsonBuf, report, true))
	var gotJSON FinalReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &gotJSON))
	require.Equal(t, want, gotJSON.Evidence)

	var textBuf bytes.Buffer
	require.NoError(t, Render(&textBuf, report, false))
	out := textBuf.String()
	require.Equal(t, 1, strings.Count(out, "checkout-api: 0 endpoints\n"))
	require.Less(t, strings.Index(out, "checkout-api: 0 endpoints\n"), strings.Index(out, "checkout-api: 0 endpoints (cache_hit)"))
	require.Less(t, strings.Index(out, "checkout-api: 0 endpoints (cache_hit)"), strings.Index(out, "checkout-api: 3 endpoints in default"))
}
