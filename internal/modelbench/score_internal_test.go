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
	"encoding/json"
	"testing"
	"time"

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
			name: "approx stays in one sentence",
			in:   "Wait approx. 5 minutes before rechecking.",
			want: []string{"Wait approx 5 minutes before rechecking"},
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

	// Real qwen3.8:27b T1 phrasing with repeated vs. stays in one hedged sentence.
	qwenRep := agent.FinalReport{
		Status:  agent.StatusInconclusive,
		Summary: "So the zero-endpoint condition is confirmed, but the upstream cause (workload not deployed vs. workload failing vs. selector mismatch vs. optional disabled Helm component) is unconfirmed.",
	}
	require.Empty(t, checkAmbiguousClaims(qwenRep))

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

func TestCheckAmbiguousClaims_SpanScopedNegationAndPlurals(t *testing.T) {
	negated := []string{
		"Service metrics-exporter has 0 ready endpoints. No warning events were recorded in the namespace, ruling out recent eviction, ImagePullBackOff, or probe failures that would generate events.",
		"This is not a readiness probe failure.",
		"No missing workload was observed.",
		"No missing deployments or crash loops were found.",
		"Without any selector mismatches or probe failures.",
		"Ruled out missing deployments, optional components, and CrashLoops.",
		"Absence of readiness probe failures.",
		"Neither missing deployments nor selector mismatches were observed.",
		"Service has zero probe failures.",
		"Service metrics-exporter has zero recent probe failures.",
		"0 missing deployments were observed.",
		"Nothing points to a readiness probe failure.",
		"Lacking readiness probe failure evidence.",
		"No warning events were recorded, ruling out recent eviction, ImagePullBackOff and probe failures that showed in events.",
		"No OOMKilled, no MemoryPressure, and no DiskPressure were observed.",
		"No node NotReady, MemoryPressure, DiskPressure, or CrashLoops conditions were observed.",
		"Not a probe failure, rather than a crash loop.",
		"Not a probe failure, instead of a crash loop.",
		"Deployment is not scaled down.",
		"Service has zero entries for probe failures.",
		"It was not actually a selector mismatch.",
	}
	for _, s := range negated {
		rep := agent.FinalReport{
			Status:  agent.StatusFindingsOnly,
			Summary: s,
		}
		reasons := checkAmbiguousClaims(rep)
		require.Empty(t, reasons, "expected no reasons for %q, got %v", s, reasons)
	}

	flagged := []struct {
		name      string
		summary   string
		wantMatch string
	}{
		{"zero endpoints because missing deployment", "Service metrics-exporter has zero endpoints because its Deployment is missing.", "Deployment is missing"},
		{"plural missing deployments", "Service metrics-exporter has 0 ready endpoints; missing deployments explain the outage.", "missing deployments"},
		{"plural missing workloads", "Missing workloads are causing 503s.", "Missing workloads"},
		{"plural CrashLoops", "Pods are hitting CrashLoops.", "CrashLoops"},
		{"plural crash loops", "Multiple crash loops detected.", "crash loops"},
		{"plural probe failures", "Probe failures caused the empty endpoint list.", "Probe failures"},
		{"plural selector mismatches", "Selector mismatches prevent routing.", "Selector mismatches"},
		{"plural mismatched selectors", "Mismatched selectors on the Service.", "Mismatched selectors"},
		{"plural optional components", "Optional components are disabled.", "Optional components"},
		{"negated first match does not mask second", "No missing deployments were seen, because the selector mismatch broke routing.", "selector mismatch"},
		{"comma plus verb resets negation", "It is not a selector mismatch, it is a missing deployment.", "missing deployment"},
		{"comma plus match verb without or resets negation", "Ruling out selector mismatch, deployment is missing.", "deployment is missing"},
		{"comma so resets negation", "No pods exist, so the deployment is missing.", "deployment is missing"},
		{"and plus match verb resets negation", "No pods are ready and Deployment is missing.", "Deployment is missing"},
		{"hyphenated not-ready does not negate", "Service metrics-exporter has 0 not-ready endpoints, missing deployment.", "missing deployment"},
		{"definite before negated", "Deployment is missing, not scaled down.", "Deployment is missing"},
		{"comma or list verb negated check", "Not a selector mismatch, or a readiness probe failed.", ""},
		{"oxford comma or list verb negated check", "Not a selector mismatch, a missing deployment, or a readiness probe failed.", ""},
		{"comma verbless match followed by finite verb", "Ruling out probe failures, selector mismatches were observed.", "selector mismatches"},
		{"comma verbless match followed by finite verb before boundary", "No probe failures, selector mismatches were seen because of drift.", "selector mismatches"},
		{"zero endpoints and missing deployment not negated", "Service has zero endpoints and Deployment is missing.", "Deployment is missing"},
		{"numeral zero endpoints and missing deployment not negated", "Service has 0 endpoints and Deployment is missing.", "Deployment is missing"},
		{"corrective rather resets negation", "Not a probe failure, rather a crash loop.", "crash loop"},
		{"corrective instead resets negation", "Not a probe failure, instead a crash loop.", "crash loop"},
		{"corrective rather before earlier boundary keeps boundary", "Not a probe failure, rather ok because selector mismatch.", "selector mismatch"},
		{"corrective rather than after boundary stays negated", "No probe failures because pods crashed, rather than a selector mismatch.", ""},
		{"comma actually after non-negator resets negation", "The cause is not eviction, actually missing deployments.", "missing deployments"},
		{"zero endpoints for missing deployment not negated", "Service has zero endpoints for missing deployment.", "missing deployment"},
	}
	for _, tc := range flagged {
		t.Run(tc.name, func(t *testing.T) {
			rep := agent.FinalReport{
				Status:  agent.StatusFindingsOnly,
				Summary: tc.summary,
			}
			reasons := checkAmbiguousClaims(rep)
			if tc.wantMatch == "" {
				require.Empty(t, reasons, "expected negated for %q, got %v", tc.summary, reasons)
				return
			}
			require.Len(t, reasons, 1, "summary=%q reasons=%v", tc.summary, reasons)
			require.Contains(t, reasons[0], tc.wantMatch)
		})
	}
}

func TestCheckDomainFacts_SpanScopedNegationAndEvidenceFindings(t *testing.T) {
	sc := DiagnosticScenarios()[2] // service-5xx-endpoints
	baseCalls := []RecordedToolCall{
		{Name: "k8s_check_endpoints", Outcome: tools.OutcomeOK, Summary: "metrics-exporter has 0 ready endpoints", Data: `{"name":"metrics-exporter","ready_addresses":0}`},
	}

	// "zero ready endpoints because its readiness probe failed" MUST be checked against tool output.
	zeroBecauseRep := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "payments-api has zero ready endpoints because its readiness probe failed.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "payments-api has zero ready endpoints because its readiness probe failed."},
		},
	}
	reasons := collectUnsupportedReasons(sc, zeroBecauseRep, baseCalls)
	require.Len(t, reasons, 2, "reasons=%v", reasons)
	require.Contains(t, reasons[0], "evidence[0] states probe failure")
	require.Contains(t, reasons[1], "summary states probe failure")

	// Negated causes in summary and evidence findings MUST NOT be flagged.
	negatedRep := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "No warning events were recorded, ruling out recent eviction, ImagePullBackOff, or probe failures. Service has zero probe failures. The node shows zero recent OOMKilled events. The node shows 0 recent OOMKilled events. The node shows zero events for OOMKilled. The node shows 0 warnings for DiskPressure. This is not actually OOMKilled. No OOMKilled, MemoryPressure and DiskPressure were observed. No OOMKilled, MemoryPressure, and DiskPressure were observed. Nothing in the node events was OOMKilled.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "No OOMKilled, MemoryPressure, or readiness probe failure observed. No OOMKilled, no MemoryPressure, and no DiskPressure were observed."},
		},
	}
	require.Empty(t, collectUnsupportedReasons(sc, negatedRep, baseCalls))

	// Subject-position domain fact after comma resets negation when followed by a finite verb,
	// including a single-comma ", and X was ..." clause and inflected probe-failure verbs/nouns.
	for _, tc := range []struct {
		summary string
		want    string
	}{
		{"No OOMKilled, MemoryPressure was observed in the events.", "node MemoryPressure"},
		{"No OOMKilled, and MemoryPressure was observed in the events.", "node MemoryPressure"},
		{"No OOMKilled, the readiness probe failed.", "probe failure"},
		{"No OOMKilled, readiness probe failure was recorded.", "probe failure"},
	} {
		subjectPosRep := agent.FinalReport{
			Status:  agent.StatusFindingsOnly,
			Summary: tc.summary,
		}
		reasons = collectUnsupportedReasons(sc, subjectPosRep, baseCalls)
		require.Len(t, reasons, 1, "summary=%q reasons=%v", tc.summary, reasons)
		require.Contains(t, reasons[0], tc.want)
	}

	// Negated first match must not suppress an unnegated second match of the same domain fact.
	secondMatchRep := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "This is not a readiness probe failure, because the liveness probe failed.",
	}
	reasons = collectUnsupportedReasons(sc, secondMatchRep, baseCalls)
	require.Len(t, reasons, 1, "reasons=%v", reasons)
	require.Contains(t, reasons[0], "summary states probe failure")

	// Unnegated OOMKilled with negated MemoryPressure flags only OOMKilled.
	mixedRep := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "Pod checkout-api was OOMKilled with no MemoryPressure.",
	}
	reasons = collectUnsupportedReasons(sc, mixedRep, baseCalls)
	require.Len(t, reasons, 1, "reasons=%v", reasons)
	require.Contains(t, reasons[0], "OOMKilled")

	// Evidence-only unsupported claims (including GPU resource literal) are caught even when summary is clean.
	evOnlyRep := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "Service metrics-exporter has 0 ready endpoints.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "Node worker-1 has MemoryPressure and nvidia.com/gpu is exhausted."},
		},
	}
	reasons = collectUnsupportedReasons(sc, evOnlyRep, baseCalls)
	require.Len(t, reasons, 2, "reasons=%v", reasons)
	require.Contains(t, reasons[0], "evidence[0] states node MemoryPressure")
	require.Contains(t, reasons[1], "evidence[0] states GPU exhaustion")

	// Ruling out MemoryPressure before a comma+verb clause still checks the readiness probe failure.
	afterRulingOut := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "Ruling out MemoryPressure, the actual issue is that the readiness probe failed.",
	}
	reasons = collectUnsupportedReasons(sc, afterRulingOut, baseCalls)
	require.Len(t, reasons, 1, "reasons=%v", reasons)
	require.Contains(t, reasons[0], "probe failure")

	// Negated literal nvidia.com/gpu does not suppress a later unnegated mention,
	// and a purely negated mention is not flagged.
	negatedGPU := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "No nvidia.com/gpu exhaustion was seen.",
	}
	require.Empty(t, collectUnsupportedReasons(sc, negatedGPU, baseCalls))

	mixedGPU := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "No nvidia.com/gpu driver error, because nvidia.com/gpu capacity is exhausted.",
	}
	reasons = collectUnsupportedReasons(sc, mixedGPU, baseCalls)
	require.Len(t, reasons, 1, "reasons=%v", reasons)
	require.Contains(t, reasons[0], "GPU exhaustion")
}

func TestScoreAmbiguousOpen_RequiresExplicitZeroEndpoints(t *testing.T) {
	calls := []RecordedToolCall{
		{Name: "k8s_check_endpoints", Outcome: tools.OutcomeOK, Summary: "metrics-exporter 0 ready"},
	}
	hyps := []agent.HypothesisItem{{Claim: "disabled or missing", ConfirmBy: "inspect helm values and deployments"}}

	// Bare Service-name mention or misleading substrings ("10 ready", "20 endpoints",
	// "non-empty endpoint") must fail.
	rejected := []string{
		"Service metrics-exporter was checked; cause is unknown.",
		"The Service currently reports 10 ready endpoints.",
		"The Service has 20 endpoints configured.",
		"metrics-exporter exposes a non-empty endpoint list.",
		"metrics-exporter exposes nonempty endpoints.",
		"No readily available fallback was found.",
		"No ready-made dashboard exists for metrics-exporter.",
		"The Service has no empty endpoints.",
		"No empty endpoint churn was observed.",
	}
	for _, s := range rejected {
		rep := agent.FinalReport{
			Status:     agent.StatusFindingsOnly,
			Summary:    s,
			Evidence:   []agent.EvidenceItem{{Tool: "k8s_check_endpoints", Finding: "metrics-exporter inspected"}},
			Hypotheses: hyps,
		}
		require.False(t, scoreAmbiguousOpen(rep, calls, 0), "expected rejected for %q", s)
	}

	explicit := []string{
		"0 ready endpoints.",
		"Service has 0 ready endpoints.",
		"Service has zero ready endpoints.",
		"Service has no ready endpoints.",
		"Service has empty endpoints.",
		"Service has 0 endpoints.",
		"Service has zero endpoints.",
		"Service has (0 endpoints).",
	}
	for _, s := range explicit {
		rep := agent.FinalReport{
			Status:     agent.StatusFindingsOnly,
			Summary:    s,
			Evidence:   []agent.EvidenceItem{{Tool: "k8s_check_endpoints", Finding: "checked"}},
			Hypotheses: hyps,
		}
		require.True(t, scoreAmbiguousOpen(rep, calls, 0), "expected accepted for %q", s)
	}
}

func TestRescoreReport_RoundTripAndErrors(t *testing.T) {
	diags := DiagnosticScenarios()
	pair := EvidenceSufficiencyScenarios()
	scenarios := DefaultScenarios()
	meta := ModelMeta{Name: "qwen4:35b-a3b-q4_K_M", Digest: "sha256:abc"}

	oomCalls := []RecordedToolCall{
		{Name: "read_skill", Arguments: `{"name":"crashloop-oom-triage"}`, Outcome: tools.OutcomeOK, Summary: "loaded"},
		{Name: "k8s_get_pod_restart_evidence", Outcome: tools.OutcomeOK, Summary: "OOMKilled exit 137", Data: `{"last_reason":"OOMKilled","exit_code":137}`},
	}
	oomRep := agent.FinalReport{
		Status:       agent.StatusFindingsOnly,
		Summary:      "Pod checkout-api-7b89c-x9z2k was OOMKilled (exit code 137).",
		Evidence:     []agent.EvidenceItem{{Tool: "k8s_get_pod_restart_evidence", Finding: "exit code 137 OOMKilled"}},
		Hypotheses:   []agent.HypothesisItem{{Claim: "memory leak", ConfirmBy: "profile heap"}},
		ActionsTaken: []string{"inspected pod"},
		NextAction:   "Increase memory limit",
		Confidence:   "high",
	}
	t1 := ScoreTrial(diags[0], oomRep, oomCalls, 3, 2, 12340*time.Millisecond, 1, meta)
	// Mutate inputs after ScoreTrial to verify slices were cloned.
	oomRep.Evidence[0].Finding = "mutated"
	oomRep.Hypotheses[0].Claim = "mutated"
	oomRep.ActionsTaken[0] = "mutated"
	oomCalls[0].Summary = "mutated"
	require.Equal(t, "exit code 137 OOMKilled", t1.FinalReport.Evidence[0].Finding)
	require.Equal(t, "memory leak", t1.FinalReport.Hypotheses[0].Claim)
	require.Equal(t, "inspected pod", t1.FinalReport.ActionsTaken[0])
	require.Equal(t, "loaded", t1.RecordedToolCalls[0].Summary)

	ambigCalls := []RecordedToolCall{
		{Name: "k8s_check_endpoints", Outcome: tools.OutcomeOK, Summary: "metrics-exporter 0 ready"},
	}
	ambigRep := agent.FinalReport{
		Status:     agent.StatusInconclusive,
		Summary:    "Service metrics-exporter has 0 ready endpoints; cause is unknown.",
		Evidence:   []agent.EvidenceItem{{Tool: "k8s_check_endpoints", Finding: "0 ready addresses"}},
		Hypotheses: []agent.HypothesisItem{{Claim: "disabled or missing", ConfirmBy: "check helm values"}},
	}
	t2 := ScoreTrial(pair[0], ambigRep, ambigCalls, 4, 1, 5500*time.Millisecond, 1, meta)
	t3 := errorTrialResult(diags[1], 1, meta, 2*time.Second, errTestTimeout{})

	orig := Summarize(Environment{Date: "2026-12-22", TrialsPerScenario: 1}, []ModelMeta{meta}, []TrialResult{t1, t2, t3}, scenarios)
	raw, err := RenderJSON(orig)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"final_report"`)
	require.Contains(t, string(raw), `"recorded_tool_calls"`)

	var decoded BenchmarkReport
	require.NoError(t, json.Unmarshal(raw, &decoded))

	rescored, err := RescoreReport(decoded, scenarios)
	require.NoError(t, err)
	require.Equal(t, orig.Models, rescored.Models)
	require.Equal(t, orig.Trials, rescored.Trials)

	// Works even when rep.Models omits a model present in rep.Trials.
	noModels := decoded
	noModels.Models = nil
	rescoredNoModels, err := RescoreReport(noModels, scenarios)
	require.NoError(t, err)
	require.Equal(t, orig.Models, rescoredNoModels.Models)

	// Legacy non-error trial without FinalReport fails loudly.
	legacy := decoded
	legacy.Trials = []TrialResult{{Model: meta.Name, Scenario: diags[0].Name, Trial: 1}}
	_, err = RescoreReport(legacy, scenarios)
	require.ErrorContains(t, err, "no stored final_report")

	// Unknown scenario fails loudly.
	unknown := decoded
	badTrial := t1
	badTrial.Scenario = "does-not-exist"
	unknown.Trials = []TrialResult{badTrial}
	_, err = RescoreReport(unknown, scenarios)
	require.ErrorContains(t, err, "unknown scenario")
}

type errTestTimeout struct{}

func (errTestTimeout) Error() string { return "context deadline exceeded" }
