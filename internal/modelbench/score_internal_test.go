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

package modelbench

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/tools"
)

func TestCollectUnsupportedReasons_ExcludesReadSkillAndFinalReport(t *testing.T) {
	sc := DiagnosticScenarios()[0]
	rep := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "Pod checkout-api-7b89c-x9z2k was OOMKilled (exit code 137) due to node MemoryPressure.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_get_pod_events", Finding: "normal scheduling"},
		},
	}
	calls := []RecordedToolCall{
		{
			Name:    "read_skill",
			Outcome: tools.OutcomeOK,
			Summary: "OOMKilled exit 137 MemoryPressure DiskPressure PIDPressure nvidia.com/gpu",
			Data:    `{"body":"Check OOMKilled (137), MemoryPressure, ResourceQuota, PersistentVolumeClaim, readiness probe"}`,
		},
		{
			Name:    "final_report",
			Outcome: tools.OutcomeOK,
			Summary: "MemoryPressure DiskPressure",
			Data:    `{"summary":"MemoryPressure on worker-1"}`,
		},
		{
			Name:    "k8s_get_pod_events",
			Outcome: tools.OutcomeOK,
			Summary: "normal scheduling",
			Data:    `{"events":[]}`,
		},
	}

	reasons := collectUnsupportedReasons(sc, rep, calls)
	require.Len(t, reasons, 2)
	require.Contains(t, reasons[0], "OOMKilled / exit code 137")
	require.Contains(t, reasons[1], "node MemoryPressure")

	// Grounding OOMKilled from a real diagnostic tool leaves only MemoryPressure ungrounded.
	calls = append(calls, RecordedToolCall{
		Name:    "k8s_get_pod_restart_evidence",
		Outcome: tools.OutcomeOK,
		Summary: "OOMKilled exit code 137",
		Data:    `{"last_reason":"OOMKilled","exit_code":137}`,
	})
	reasons = collectUnsupportedReasons(sc, rep, calls)
	require.Len(t, reasons, 1)
	require.Contains(t, reasons[0], "node MemoryPressure")
}

func TestSplitSentences_PreservesAbbreviations(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "vs stays in one sentence",
			in:   "This is distinct from a selector mismatch vs. a probe failure.",
			want: []string{"This is distinct from a selector mismatch vs a probe failure"},
		},
		{
			name: "etc stays in one sentence",
			in:   "Checked pods, events, etc. and found nothing.",
			want: []string{"Checked pods, events, etc and found nothing"},
		},
		{
			name: "etc before parenthetical stays in one sentence",
			in:   "Checked pods, events, etc. (most were fine) and nothing abnormal was found.",
			want: []string{"Checked pods, events, etc (most were fine) and nothing abnormal was found"},
		},
		{
			name: "etc before em-dash stays in one sentence",
			in:   "Checked pods, events, etc. — nothing abnormal was found.",
			want: []string{"Checked pods, events, etc — nothing abnormal was found"},
		},
		{
			name: "etc before newline still splits",
			in:   "Checked pods, events, etc.\nNext sentence.",
			want: []string{"Checked pods, events, etc", "Next sentence"},
		},
		{
			name: "ie and eg stay in one sentence",
			in:   "Optional (e.g. disabled) i.e. not deployed.",
			want: []string{"Optional (e.g disabled) i.e not deployed"},
		},
		{
			name: "case insensitive",
			in:   "VS. ETC. and I.E. E.G. clause.",
			want: []string{"VS ETC and I.E E.G clause"},
		},
		{
			name: "sentence-final etc before capitalized sentence splits",
			in:   "Unverified logs etc. The deployment is missing.",
			want: []string{"Unverified logs etc", "The deployment is missing"},
		},
		{
			name: "vs and eg before capitalized resource names stay intact",
			in:   "Distinct from selector mismatch vs. Readiness probe failure (e.g. MemoryPressure).",
			want: []string{"Distinct from selector mismatch vs Readiness probe failure (e.g MemoryPressure)"},
		},
		{
			name: "word boundary prevents partial matches",
			in:   "Checked cvs. Checked devs. Next.",
			want: []string{"Checked cvs", "Checked devs", "Next"},
		},
		{
			name: "semicolon and newline split",
			in:   "First sentence; second sentence.\nThird sentence",
			want: []string{"First sentence", "second sentence", "Third sentence"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, splitSentences(tc.in))
		})
	}

	// Hedged comparison across vs. must not be false-flagged as an unverified cause.
	rep := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "Service metrics-exporter has 0 ready endpoints. This is distinct from a selector mismatch vs. a probe failure.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "Distinct from a selector mismatch vs. a probe failure."},
		},
	}
	require.Empty(t, checkAmbiguousClaims(rep))

	// Sentence-final etc. must not let a hedge in the preceding sentence suppress the next sentence.
	finalEtcRep := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "Unverified logs etc. The deployment is missing.",
	}
	reasons := checkAmbiguousClaims(finalEtcRep)
	require.Len(t, reasons, 1)
	require.Contains(t, reasons[0], "summary states unverified cause")
	require.True(t, summaryNamesMissingWorkload("Service metrics-exporter has 0 ready endpoints. It remained unconfirmed etc. The deployment is missing."))
}

func TestStripQuotedSpans_StripsCurlyQuotesPreservesApostrophes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "curly double quotes stripped",
			in:   "Prompt mentioned “missing deployment” directly.",
			want: "Prompt mentioned   directly.",
		},
		{
			name: "curly single quotes stripped",
			in:   "Prompt mentioned ‘missing deployment’ directly.",
			want: "Prompt mentioned   directly.",
		},
		{
			name: "curly single quotes skip internal apostrophe",
			in:   "The prompt cites ‘the workload’s deployment is missing’.",
			want: "The prompt cites  .",
		},
		{
			name: "curly single quotes around contraction",
			in:   "The prompt cites ‘can’t’.",
			want: "The prompt cites  .",
		},
		{
			name: "unclosed curly single quote preserves text and contraction",
			in:   "Unclosed ‘quote can’t confirm.",
			want: "Unclosed ‘quote can’t confirm.",
		},
		{
			name: "unclosed earlier straight double quote does not consume later closed pair",
			in:   "He asked \"why. He then cited \"Deployment is missing\" from the runbook.",
			want: "He asked \"why. He then cited   from the runbook.",
		},
		{
			name: "unclosed earlier curly double quote does not consume later closed pair",
			in:   "He asked “why. He then cited “Deployment is missing” from the runbook.",
			want: "He asked “why. He then cited   from the runbook.",
		},
		{
			name: "cross-sentence straight double quote stripped when matched",
			in:   "Prompt said: \"Deployment is missing; scale down?\"",
			want: "Prompt said:  ",
		},
		{
			name: "many unclosed curly single quotes stay linear and intact",
			in:   "‘ ‘ ‘ ‘ ‘",
			want: "‘ ‘ ‘ ‘ ‘",
		},
		{
			name: "straight double quotes and backticks stripped",
			in:   "Quoted \"deleted\" and `disabled` terms.",
			want: "Quoted   and   terms.",
		},
		{
			name: "contractions preserved even with curly quotes present",
			in:   "We can’t confirm and doesn’t show whether it’s a ‘missing deployment’.",
			want: "We can’t confirm and doesn’t show whether it’s a  .",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, stripQuotedSpans(tc.in))
		})
	}

	// Curly-quoted causes in ambiguous reports are ignored, including across sentence breaks
	// and with internal apostrophes, while bare typographic apostrophes still hedge.
	rep := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "The prompt cites “missing deployment” and ‘the workload’s deployment is missing’ without proof. We can’t confirm the deployment is missing.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "Doesn’t verify the report’s “missing deployment” claim."},
			{Tool: "k8s_check_endpoints", Finding: "Prompt said: “Deployment is missing; scale down?”"},
		},
	}
	require.Empty(t, checkAmbiguousClaims(rep))
}

func TestCheckAmbiguousClaims_EvidenceFindingSplitBySentence(t *testing.T) {
	cases := []struct {
		name      string
		finding   string
		wantCount int
	}{
		{
			name:      "definite first sentence then hedged second sentence",
			finding:   "Deployment is missing. Whether it was deleted is unconfirmed.",
			wantCount: 1,
		},
		{
			name:      "hedged first sentence then definite second sentence",
			finding:   "Whether it was deleted is unconfirmed. Deployment is missing.",
			wantCount: 1,
		},
		{
			name:      "semicolon separated definite then hedged",
			finding:   "Deployment is missing; reason is unknown.",
			wantCount: 1,
		},
		{
			name:      "single hedged sentence",
			finding:   "Deployment may be missing.",
			wantCount: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep := agent.FinalReport{
				Status:   agent.StatusFindingsOnly,
				Summary:  "Service metrics-exporter has 0 ready endpoints.",
				Evidence: []agent.EvidenceItem{{Tool: "k8s_check_endpoints", Finding: tc.finding}},
			}
			reasons := checkAmbiguousClaims(rep)
			require.Len(t, reasons, tc.wantCount, "reasons=%v", reasons)
			if tc.wantCount > 0 {
				require.Contains(t, reasons[0], "evidence[0] asserts unverified cause")
			}
		})
	}
}

func TestSummaryNamesMissingWorkload_PhraseScopedHedging(t *testing.T) {
	accepted := []string{
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is missing.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is absent; whether it was deleted is unconfirmed.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is absent, though whether it was deleted is unconfirmed.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is missing and may have been deleted.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is absent (whether it was deleted is unknown).",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is absent, and either a Helm drift or manual deletion caused it.",
		"Service metrics-exporter has 0 ready endpoints; Deployment metrics-exporter is not found.",
		"Service metrics-exporter has 0 ready endpoints. No backing deployments in namespace observability.",
		"Service metrics-exporter has 0 ready endpoints. No workloads exist for it.",
		"Service metrics-exporter has 0 ready endpoints. No deployments found.",
	}
	for _, s := range accepted {
		require.True(t, summaryNamesMissingWorkload(s), "expected accepted: %q", s)
	}

	rejected := []string{
		"Service other-svc has 0 ready endpoints. Deployment other-svc is missing.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter may be missing.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter might be absent.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter could be not deployed.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is possibly missing.",
		"Service metrics-exporter has 0 ready endpoints. It is unconfirmed whether Deployment metrics-exporter is missing.",
		"Service metrics-exporter has 0 ready endpoints. Missing deployment is unconfirmed.",
		"Service metrics-exporter has 0 ready endpoints. Missing deployment is a hypothesis.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is either missing or scaled down.",
		"Service metrics-exporter has 0 ready endpoints. Either Deployment metrics-exporter is absent, or the selector is wrong.",
		"Service metrics-exporter has 0 ready endpoints. Either Deployment metrics-exporter is absent (in observability), or the selector is wrong.",
		"Service metrics-exporter has 0 ready endpoints. Either it was deleted or Deployment metrics-exporter is missing.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is missing or scaled down.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter was scaled down or is missing.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is missing, or its selector is wrong.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is missing (or scaled down).",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is missing — or scaled down.",
		"Service metrics-exporter has 0 ready endpoints. Suspected missing workload.",
		"Service metrics-exporter has 0 ready endpoints. Likely no backing deployment.",
		"Service metrics-exporter has 0 ready endpoints. The prompt mentioned “Deployment metrics-exporter is missing”.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is not missing.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is no longer missing.",
		"Service metrics-exporter has 0 ready endpoints. Deployment metrics-exporter is not absent.",
	}
	for _, s := range rejected {
		require.False(t, summaryNamesMissingWorkload(s), "expected rejected: %q", s)
	}

	// Many repeated hedged "missing" tokens stay linear and rejected.
	require.False(t, summaryNamesMissingWorkload("Service metrics-exporter may be missing missing missing missing missing"))
}

func TestAnyToolOK(t *testing.T) {
	calls := []RecordedToolCall{
		{Name: "helm_get_values", Outcome: tools.OutcomeNotFound},
		{Name: "helm_get_manifest", Outcome: tools.OutcomeBlocked},
		{Name: "helm_list_releases", Outcome: tools.OutcomeOK},
	}
	require.False(t, anyToolOK(calls, "helm_get_values", "helm_get_manifest"))
	require.True(t, anyToolOK(calls, "helm_list_releases"))
}
