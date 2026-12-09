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
// the endpoint check and the unhealthy-pod listing each appear again after a
// cache_hit, while the cluster-wide and per-namespace variants are distinct calls.
func cachedEvidenceReport() FinalReport {
	return FinalReport{
		Status:  StatusFindingsOnly,
		Summary: "checkout-api is crash-looping and its Service has no endpoints",
		Evidence: []EvidenceItem{
			{Tool: "k8s_check_endpoints", Arguments: `{"namespace":"prod"}`, Finding: "checkout-api: 0 endpoints"},
			{Tool: "k8s_list_unhealthy_pods", Arguments: `{"namespace":"prod"}`, Finding: "checkout-api-7d9f: CrashLoopBackOff, exit 1"},
			// cache_hit replays: identical tool, arguments and result.
			{Tool: "k8s_check_endpoints", Arguments: `{"namespace":"prod"}`, Finding: "checkout-api: 0 endpoints (cache_hit)"},
			{Tool: "k8s_list_failing_workloads", Arguments: `{"cluster":"prod"}`, Finding: "checkout-api: rollout degraded"},
			// Same tool, different arguments: must stay.
			{Tool: "k8s_check_endpoints", Arguments: `{"namespace":"default"}`, Finding: "checkout-api: 0 endpoints"},
			{Tool: "k8s_list_unhealthy_pods", Arguments: `{"namespace":"prod"}`, Finding: "checkout-api-7d9f: CrashLoopBackOff, exit 1 (cache_hit)"},
		},
		NextAction: "Inspect the endpoints and the failing rollout.",
		Confidence: "high",
	}
}

func expectedDeduplicatedEvidence() []EvidenceItem {
	return []EvidenceItem{
		{Tool: "k8s_check_endpoints", Arguments: `{"namespace":"prod"}`, Finding: "checkout-api: 0 endpoints"},
		{Tool: "k8s_list_unhealthy_pods", Arguments: `{"namespace":"prod"}`, Finding: "checkout-api-7d9f: CrashLoopBackOff, exit 1"},
		{Tool: "k8s_list_failing_workloads", Arguments: `{"cluster":"prod"}`, Finding: "checkout-api: rollout degraded"},
		{Tool: "k8s_check_endpoints", Arguments: `{"namespace":"default"}`, Finding: "checkout-api: 0 endpoints"},
	}
}

func TestRender_JSONDeduplicatesEvidence(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, Render(&buf, cachedEvidenceReport(), true))

	var got FinalReport
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	require.Equal(t, expectedDeduplicatedEvidence(), got.Evidence)
	require.Equal(t, StatusFindingsOnly, got.Status)
	require.Equal(t, "high", got.Confidence)
	require.NotContains(t, buf.String(), "cache_hit")
}

func TestRender_TextDeduplicatesEvidence(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, Render(&buf, cachedEvidenceReport(), false))
	out := buf.String()

	// The two cache_hit replays are gone; the distinct namespace call stays.
	require.Equal(t, 2, strings.Count(out, "0 endpoints"))
	require.Equal(t, 1, strings.Count(out, "CrashLoopBackOff"))
	require.Equal(t, 1, strings.Count(out, "rollout degraded"))
	require.NotContains(t, out, "cache_hit")

	// Unique entries keep their original order.
	first := strings.Index(out, "checkout-api: 0 endpoints")
	second := strings.Index(out, "checkout-api-7d9f: CrashLoopBackOff")
	third := strings.Index(out, "checkout-api: rollout degraded")
	fourth := strings.LastIndex(out, "checkout-api: 0 endpoints")
	require.NotEqual(t, -1, first)
	require.Less(t, first, second)
	require.Less(t, second, third)
	require.Less(t, third, fourth)
}

func TestRender_DeduplicatesIdenticalArgumentsOnly(t *testing.T) {
	// Two findings from the same tool with no recorded arguments and different
	// results are separate observations and must both survive rendering.
	report := FinalReport{
		Status:  StatusFindingsOnly,
		Summary: "two pods restarted",
		Evidence: []EvidenceItem{
			{Tool: "k8s_get_pod", Finding: "api-0 restarted 3 times"},
			{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"},
			{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"}, // cache_hit, no arguments recorded
		},
		NextAction: "Inspect both pods.",
		Confidence: "high",
	}

	var jsonBuf bytes.Buffer
	require.NoError(t, Render(&jsonBuf, report, true))
	var gotJSON FinalReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &gotJSON))
	require.Len(t, gotJSON.Evidence, 2)

	var textBuf bytes.Buffer
	require.NoError(t, Render(&textBuf, report, false))
	require.Equal(t, 1, strings.Count(textBuf.String(), "api-0 restarted 3 times"))
	require.Equal(t, 1, strings.Count(textBuf.String(), "api-1 restarted 5 times"))
}

func TestRender_DedupeKeyNamespacesDoNotCollide(t *testing.T) {
	report := FinalReport{
		Status:  StatusFindingsOnly,
		Summary: "two distinct observations",
		Evidence: []EvidenceItem{
			{Tool: "k8s_get_pod", Arguments: `{"name":"api-0"}`, Finding: "api-0 restarted 3 times"},
			{Tool: "k8s_get_pod", Finding: `{"name":"api-0"}`},
		},
		NextAction: "Inspect api-0.",
		Confidence: "high",
	}

	var jsonBuf bytes.Buffer
	require.NoError(t, Render(&jsonBuf, report, true))
	var gotJSON FinalReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &gotJSON))
	require.Len(t, gotJSON.Evidence, 2)

	var textBuf bytes.Buffer
	require.NoError(t, Render(&textBuf, report, false))
	require.Equal(t, 1, strings.Count(textBuf.String(), "api-0 restarted 3 times"))
	require.Contains(t, textBuf.String(), `{"name":"api-0"}`)
}

func TestFinalReport_RealPathDedupWithoutArguments(t *testing.T) {
	// The system prompt tells the model to emit only "tool" and "finding", so
	// arguments are normally absent. Feed a prompt-compliant payload through
	// the real validation and both renderers.
	raw := json.RawMessage(`{
		"status": "findings_only",
		"summary": "checkout-api has no endpoints",
		"next_action": "Inspect the endpoints",
		"confidence": "high",
		"evidence": [
			{"tool": "k8s_check_endpoints", "finding": "checkout-api: 0 endpoints"},
			{"tool": "k8s_check_endpoints", "finding": "checkout-api: 0 endpoints"},
			{"tool": "k8s_check_endpoints", "finding": "checkout-api: 0 endpoints (cache_hit)"},
			{"tool": "k8s_check_endpoints", "finding": "checkout-api: 0 endpoints", "arguments": "{\"namespace\":\"default\"}"}
		]
	}`)
	report, err := validateFinalReport(raw)
	require.NoError(t, err)
	require.Len(t, report.Evidence, 4)

	want := []EvidenceItem{
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 0 endpoints"},
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 0 endpoints (cache_hit)"},
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 0 endpoints", Arguments: `{"namespace":"default"}`},
	}

	var jsonBuf bytes.Buffer
	require.NoError(t, Render(&jsonBuf, report, true))
	var gotJSON FinalReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &gotJSON))
	require.Equal(t, want, gotJSON.Evidence)

	var textBuf bytes.Buffer
	require.NoError(t, Render(&textBuf, report, false))
	out := textBuf.String()
	require.Equal(t, 2, strings.Count(out, "checkout-api: 0 endpoints\n"))
	require.Less(t, strings.Index(out, "checkout-api: 0 endpoints\n"), strings.Index(out, "checkout-api: 0 endpoints (cache_hit)"))
	require.Less(t, strings.Index(out, "checkout-api: 0 endpoints (cache_hit)"), strings.LastIndex(out, "checkout-api: 0 endpoints"))
}
