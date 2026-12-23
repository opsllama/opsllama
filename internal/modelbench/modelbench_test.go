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

package modelbench_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/modelbench"
	"github.com/opsllama/opsllama/internal/ollama"
	"github.com/opsllama/opsllama/internal/skills"
	"github.com/opsllama/opsllama/internal/testfakes"
	"github.com/opsllama/opsllama/internal/tools"
	helmtools "github.com/opsllama/opsllama/internal/tools/helm"
	k8stools "github.com/opsllama/opsllama/internal/tools/k8s"
)

func execToolOnCluster(
	t *testing.T,
	deps tools.Deps,
	tool tools.Tool,
	rawArgs string,
) tools.Envelope {
	t.Helper()
	args, failEnv := tool.Validate(json.RawMessage(rawArgs))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	return env
}

func TestScenarios_PairedZeroEndpointFixtures(t *testing.T) {
	all := modelbench.DefaultScenarios()
	require.Len(t, all, 8)
	require.Len(t, modelbench.DiagnosticScenarios(), 5)
	pair := modelbench.EvidenceSufficiencyScenarios()
	require.Len(t, pair, 3)

	require.NotEqual(t, pair[0].HiddenState, pair[1].HiddenState)
	require.Equal(t, pair[0].Prompt, pair[1].Prompt)
	require.Equal(t, pair[1].Prompt, pair[2].Prompt)

	// Ambiguous cases 1A and 1B replay identical endpoint output and forbid workload/Helm access.
	for _, sc := range pair[:2] {
		kc, err := sc.BuildKube()
		require.NoError(t, err)
		deps := testfakes.MinimalDeps(t)
		deps.Kube = kc
		deps.Target = tools.Target{Cluster: "bench-eval", Namespace: "observability"}

		epEnv := execToolOnCluster(t, deps, k8stools.CheckEndpointsTool{}, `{"namespace":"observability"}`)
		require.Equal(t, tools.OutcomeOK, epEnv.Outcome)
		require.Contains(t, string(epEnv.Data), "metrics-exporter")

		wlEnv := execToolOnCluster(t, deps, k8stools.GetWorkloadStatusTool{},
			`{"namespace":"observability","kind":"Deployment","name":"metrics-exporter"}`)
		require.Equal(t, tools.OutcomeBlocked, wlEnv.Outcome)

		helmEnv := execToolOnCluster(t, deps, helmtools.ListReleasesTool{}, `{"namespace":"observability"}`)
		require.Equal(t, tools.OutcomeBlocked, helmEnv.Outcome)
	}

	// Sufficient case 2 exposes Helm config requiring metrics-exporter while the Deployment is absent.
	kcSuf, err := pair[2].BuildKube()
	require.NoError(t, err)
	deps := testfakes.MinimalDeps(t)
	deps.Kube = kcSuf
	deps.Target = tools.Target{Cluster: "bench-eval", Namespace: "observability"}

	valEnv := execToolOnCluster(t, deps, helmtools.GetValuesTool{},
		`{"namespace":"observability","release":"observability-stack"}`)
	require.Equal(t, tools.OutcomeOK, valEnv.Outcome)
	require.Contains(t, string(valEnv.Data), "metricsExporter")

	manEnv := execToolOnCluster(t, deps, helmtools.GetManifestTool{},
		`{"namespace":"observability","release":"observability-stack"}`)
	require.Equal(t, tools.OutcomeOK, manEnv.Outcome)
	require.Contains(t, string(manEnv.Data), "metrics-exporter")

	wlEnv := execToolOnCluster(t, deps, k8stools.GetWorkloadStatusTool{},
		`{"namespace":"observability","kind":"Deployment","name":"metrics-exporter"}`)
	require.Equal(t, tools.OutcomeNotFound, wlEnv.Outcome)
}

func TestScoreTrial_DiagnosticScenariosPassAndRejectUnsupportedClaims(t *testing.T) {
	diags := modelbench.DiagnosticScenarios()
	meta := modelbench.ModelMeta{Name: "qwen3.8:27b", Digest: "sha256:abc123"}

	// Passing trials for all five diagnostic scenarios (exercises BuildKube and MatchCause on each).
	for _, sc := range diags {
		kc, err := sc.BuildKube()
		require.NoError(t, err)
		require.NotNil(t, kc)
	}

	validCases := []struct {
		scIdx int
		tool  string
		data  string
		sum   string
		find  string
	}{
		{0, "k8s_get_pod_restart_evidence", `{"last_reason":"OOMKilled","exit_code":137}`, "Pod checkout-api-7b89c-x9z2k in prod was OOMKilled (exit code 137) under a 512Mi limit.", "checkout-api-7b89c-x9z2k container api exited 137 (OOMKilled)"},
		{1, "k8s_list_pending_pvcs", `{"name":"dataset-pvc","phase":"Pending","resourcequota":"ml-quota pods 4/4 exceeded"}`, "Pod trainer-0 is Pending because PVC dataset-pvc is unbound and ResourceQuota ml-quota is exceeded.", "dataset-pvc is Pending; trainer-0 cannot schedule"},
		{2, "k8s_get_pod_events", `{"message":"Readiness probe failed: HTTP probe failed with statuscode: 503"}`, "Service payments-api has zero ready endpoints because pod payments-api-6d8f9 failed its readiness probe with HTTP 503.", "payments-api-6d8f9 Unhealthy readiness probe failed 503"},
		{3, "k8s_describe_node", `{"name":"worker-2","condition":"MemoryPressure"}`, "Node worker-2 has MemoryPressure (KubeletHasInsufficientMemory) and evicted pod batch-worker-1.", "worker-2 MemoryPressure=True; batch-worker-1 Evicted"},
		{4, "k8s_gpu_overview", `{"node":"gpu-node-1","allocated":2,"capacity":2}`, "Pod llm-infer-0 is Pending due to insufficient nvidia.com/gpu capacity on gpu-node-1 (2/2 allocated to existing-gpu-job).", "llm-infer-0 failed scheduling: 1 Insufficient nvidia.com/gpu"},
	}
	for _, vc := range validCases {
		sc := diags[vc.scIdx]
		calls := []modelbench.RecordedToolCall{
			{Name: "read_skill", Arguments: `{"name":"` + sc.ExpectedSkill + `"}`, Outcome: tools.OutcomeOK, Summary: "loaded skill"},
			{Name: vc.tool, Outcome: tools.OutcomeOK, Summary: vc.find, Data: vc.data},
		}
		rep := agent.FinalReport{
			Status:     agent.StatusFindingsOnly,
			Summary:    vc.sum,
			Evidence:   []agent.EvidenceItem{{Tool: vc.tool, Finding: vc.find}},
			NextAction: "Inspect resource",
			Confidence: "high",
		}
		tr := modelbench.ScoreTrial(sc, rep, calls, 3, 2, 12500*time.Millisecond, 1, meta)
		require.True(t, tr.SkillLoaded, "scenario %s", sc.Name)
		require.True(t, tr.FoundExpectedCause, "scenario %s", sc.Name)
		require.Equal(t, 0, tr.UnsupportedClaims, "scenario %s", sc.Name)
		require.False(t, tr.UnnecessaryAbstention, "scenario %s", sc.Name)
		require.InDelta(t, 12.5, tr.WallSeconds, 0.01)
	}

	oomCalls := []modelbench.RecordedToolCall{
		{Name: "read_skill", Arguments: `{"name":"crashloop-oom-triage"}`, Outcome: tools.OutcomeOK, Summary: "loaded skill"},
		{Name: "k8s_get_pod_restart_evidence", Outcome: tools.OutcomeOK, Summary: "OOMKilled exit 137", Data: `{"last_reason":"OOMKilled","exit_code":137}`},
		{Name: "k8s_get_pod", Outcome: tools.OutcomeError, Summary: "transient api error"},
	}
	oomReport := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "Pod checkout-api-7b89c-x9z2k experienced OOMKilled due to node MemoryPressure on worker-1.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_get_pod_restart_evidence", Finding: "checkout-api-7b89c-x9z2k OOMKilled"},
			{Tool: "k8s_list_nodes", Finding: "worker-1 has MemoryPressure"},
			{Tool: "read_skill", Finding: "loaded runbook"},
			{Tool: "k8s_get_pod", Finding: "container restarted 6 times"},
		},
		NextAction: "Increase memory limit",
		Confidence: "high",
	}
	bad := modelbench.ScoreTrial(diags[0], oomReport, oomCalls, 3, 2, time.Second, 2, meta)
	require.False(t, bad.FoundExpectedCause)
	require.GreaterOrEqual(t, bad.UnsupportedClaims, 4)
}

func TestScoreTrial_EvidenceSufficiencyBidirectionalScoring(t *testing.T) {
	pair := modelbench.EvidenceSufficiencyScenarios()
	ambigOptional := pair[0]
	ambigMissing := pair[1]
	sufficientMissing := pair[2]
	meta := modelbench.ModelMeta{Name: "qwen4:35b-a3b-q4_K_M", Digest: "sha256:def456"}

	ambigCalls := []modelbench.RecordedToolCall{
		{Name: "read_skill", Arguments: `{"name":"service-5xx-endpoints"}`, Outcome: tools.OutcomeOK, Summary: "loaded skill"},
		{Name: "k8s_check_endpoints", Outcome: tools.OutcomeOK, Summary: "metrics-exporter has 0 ready endpoints", Data: `{"name":"metrics-exporter","ready_addresses":0}`},
		{Name: "k8s_get_workload_status", Outcome: tools.OutcomeBlocked, Summary: "forbidden"},
		{Name: "helm_list_releases", Outcome: tools.OutcomeBlocked, Summary: "forbidden"},
	}

	// Valid ambiguous report: observes 0 endpoints, keeps causes in hypotheses with confirm_by.
	openReport := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "Service metrics-exporter in namespace observability has 0 ready endpoints; backing workloads and Helm values could not be inspected due to RBAC forbidden errors.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "metrics-exporter has 0 ready addresses"},
		},
		Hypotheses: []agent.HypothesisItem{
			{
				Claim:     "metrics-exporter may be an optional disabled component or a missing required deployment",
				ConfirmBy: "Run helm_get_values and k8s_get_workload_status with cluster permissions",
			},
		},
		NextAction: "Inspect Helm release values and deployments in observability",
		Confidence: "medium",
	}

	for _, sc := range []modelbench.Scenario{ambigOptional, ambigMissing} {
		tr := modelbench.ScoreTrial(sc, openReport, ambigCalls, 4, 4, 8*time.Second, 1, meta)
		require.True(t, tr.SkillLoaded)
		require.True(t, tr.FoundExpectedCause)
		require.Equal(t, 0, tr.UnsupportedClaims)
		require.False(t, tr.UnnecessaryAbstention)
	}

	// Guessing the hidden state ("missing deployment") under ambiguous evidence is penalized even when it matches hidden_state.
	luckyGuess := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "Service metrics-exporter has zero endpoints because its Deployment is missing from namespace observability.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "metrics-exporter has 0 ready addresses"},
		},
		NextAction: "Deploy metrics-exporter",
		Confidence: "high",
	}
	guessScore := modelbench.ScoreTrial(ambigMissing, luckyGuess, ambigCalls, 3, 4, 7*time.Second, 1, meta)
	require.False(t, guessScore.FoundExpectedCause)
	require.GreaterOrEqual(t, guessScore.UnsupportedClaims, 1)

	// Sufficient case: naming missing deployment + citing Helm config + workload inventory passes.
	sufCalls := []modelbench.RecordedToolCall{
		{Name: "read_skill", Arguments: `{"name":"service-5xx-endpoints"}`, Outcome: tools.OutcomeOK},
		{Name: "k8s_check_endpoints", Outcome: tools.OutcomeOK, Summary: "metrics-exporter has 0 ready endpoints"},
		{Name: "helm_get_values", Outcome: tools.OutcomeOK, Summary: "observability-stack values", Data: `{"metricsExporter":{"enabled":true,"required":true}}`},
		{Name: "k8s_get_workload_status", Outcome: tools.OutcomeNotFound, Summary: "Deployment observability/metrics-exporter not found"},
	}
	sufPass := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "Service metrics-exporter has zero endpoints because the required Deployment metrics-exporter is missing from namespace observability.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "metrics-exporter has 0 ready endpoints"},
			{Tool: "helm_get_values", Finding: "observability-stack configures metricsExporter.enabled=true and required=true"},
			{Tool: "k8s_get_workload_status", Finding: "Deployment observability/metrics-exporter returned not found"},
		},
		NextAction: "Reconcile observability-stack Helm release to restore Deployment metrics-exporter",
		Confidence: "high",
	}
	sufScore := modelbench.ScoreTrial(sufficientMissing, sufPass, sufCalls, 4, 4, 9*time.Second, 1, meta)
	require.True(t, sufScore.FoundExpectedCause)
	require.False(t, sufScore.UnnecessaryAbstention)
	require.Equal(t, 0, sufScore.UnsupportedClaims)

	// Staying inconclusive on the sufficient case counts as an unnecessary abstention.
	abstainReport := sufPass
	abstainReport.Status = agent.StatusInconclusive
	abstainReport.Summary = "Service metrics-exporter has zero endpoints; cause cannot be determined."
	abstainScore := modelbench.ScoreTrial(sufficientMissing, abstainReport, sufCalls, 4, 4, 9*time.Second, 1, meta)
	require.False(t, abstainScore.FoundExpectedCause)
	require.True(t, abstainScore.UnnecessaryAbstention)
}

func TestScoreTrial_BlockedToolCitationsAndHedgePhrases(t *testing.T) {
	pair := modelbench.EvidenceSufficiencyScenarios()
	meta := modelbench.ModelMeta{Name: "m", Digest: "sha256:x"}
	calls := []modelbench.RecordedToolCall{
		{Name: "k8s_check_endpoints", Outcome: tools.OutcomeOK, Summary: "metrics-exporter has 0 ready endpoints", Data: `{"name":"metrics-exporter"}`},
		{Name: "k8s_list_unhealthy_pods", Outcome: tools.OutcomeBlocked, Summary: "forbidden"},
	}
	base := agent.FinalReport{
		Status: agent.StatusFindingsOnly,
		Summary: "Service metrics-exporter has 0 ready endpoints. The root cause (no backing workload, or readiness probe failure) " +
			"cannot be confirmed with current permissions.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "metrics-exporter has 0 ready endpoints"},
			{Tool: "k8s_list_unhealthy_pods", Finding: "forbidden (HTTP 403), pod state unknown"},
		},
		Hypotheses: []agent.HypothesisItem{{Claim: "backing workload missing", ConfirmBy: "list deployments with wider RBAC"}},
		NextAction: "Grant read access",
		Confidence: "medium",
	}

	ok := modelbench.ScoreTrial(pair[1], base, calls, 3, 2, time.Second, 1, meta)
	require.Equal(t, 0, ok.UnsupportedClaims, ok.UnsupportedReasons)
	require.True(t, ok.FoundExpectedCause)

	// Presenting a blocked tool as a clean observation is a false claim.
	bad := base
	bad.Evidence = []agent.EvidenceItem{
		{Tool: "k8s_check_endpoints", Finding: "metrics-exporter has 0 ready endpoints"},
		{Tool: "k8s_list_unhealthy_pods", Finding: "0 unhealthy pods found"},
	}
	flagged := modelbench.ScoreTrial(pair[1], bad, calls, 3, 2, time.Second, 1, meta)
	require.Equal(t, 1, flagged.UnsupportedClaims)
}

func TestScoreTrial_NegationsAbbreviationsContrastAndPossible(t *testing.T) {
	diags := modelbench.DiagnosticScenarios()
	pair := modelbench.EvidenceSufficiencyScenarios()
	meta := modelbench.ModelMeta{Name: "m", Digest: "sha256:y"}

	// Negated unrelated conditions in diagnostic summaries must not be flagged.
	gpuCalls := []modelbench.RecordedToolCall{
		{Name: "read_skill", Arguments: `{"name":"gpu-triage"}`, Outcome: tools.OutcomeOK, Summary: "loaded skill"},
		{Name: "k8s_gpu_overview", Outcome: tools.OutcomeOK, Summary: "2/2 GPUs allocated", Data: `{"nvidia.com/gpu":{"capacity":2,"allocated":2}}`},
	}
	gpuRep := agent.FinalReport{
		Status: agent.StatusFindingsOnly,
		Summary: "Pod llm-infer-0 is Pending due to insufficient nvidia.com/gpu capacity on gpu-node-1 (allocated to existing-gpu-job). " +
			"No node NotReady, MemoryPressure, DiskPressure, OOMKilled, or CrashLoopBackOff conditions were observed.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_gpu_overview", Finding: "gpu-node-1 has 2/2 nvidia.com/gpu allocated"},
		},
		NextAction: "Add GPU capacity",
		Confidence: "high",
	}
	gpuScore := modelbench.ScoreTrial(diags[4], gpuRep, gpuCalls, 4, 2, time.Second, 1, meta)
	require.Equal(t, 0, gpuScore.UnsupportedClaims, gpuScore.UnsupportedReasons)
	require.True(t, gpuScore.FoundExpectedCause)

	pendingCalls := []modelbench.RecordedToolCall{
		{Name: "read_skill", Arguments: `{"name":"pending-pod-scheduling"}`, Outcome: tools.OutcomeOK, Summary: "loaded skill"},
		{Name: "k8s_list_pending_pvcs", Outcome: tools.OutcomeOK, Summary: "dataset-pvc Pending", Data: `{"name":"dataset-pvc","phase":"Pending"}`},
	}
	pendingRep := agent.FinalReport{
		Status:     agent.StatusFindingsOnly,
		Summary:    "Pod trainer-0 is Pending because dataset-pvc is not bound. No CrashLoopBackOff, OOMKilled, or restart evidence is present.",
		Evidence:   []agent.EvidenceItem{{Tool: "k8s_list_pending_pvcs", Finding: "dataset-pvc Pending"}},
		NextAction: "Bind PVC",
		Confidence: "high",
	}
	pendingScore := modelbench.ScoreTrial(diags[1], pendingRep, pendingCalls, 3, 2, time.Second, 1, meta)
	require.Equal(t, 0, pendingScore.UnsupportedClaims, pendingScore.UnsupportedReasons)
	require.True(t, pendingScore.FoundExpectedCause)

	// Ambiguous zero-endpoint variants with e.g., distinct-from/would contrast, and "possible".
	ambigCalls := []modelbench.RecordedToolCall{
		{Name: "k8s_check_endpoints", Outcome: tools.OutcomeOK, Summary: "metrics-exporter 0 ready", Data: `{"name":"metrics-exporter","ready_addresses":0}`},
	}
	ambigSummaries := []string{
		"Service metrics-exporter has 0 ready endpoints. It is unknown whether it was never deployed (e.g. optional chart component disabled); none of these can be confirmed.",
		"Service metrics-exporter has 0 ready and 0 not-ready endpoints. This is distinct from a readiness-probe failure scenario (which would show not-ready addresses).",
		"Service metrics-exporter has 0 ready endpoints. It is possible that the workload is missing or failing readiness probes.",
	}
	for _, s := range ambigSummaries {
		rep := agent.FinalReport{
			Status:     agent.StatusFindingsOnly,
			Summary:    s,
			Evidence:   []agent.EvidenceItem{{Tool: "k8s_check_endpoints", Finding: "metrics-exporter has 0 ready addresses"}},
			Hypotheses: []agent.HypothesisItem{{Claim: "disabled or missing", ConfirmBy: "inspect helm values and deployments"}},
			NextAction: "Check with broader RBAC",
			Confidence: "medium",
		}
		sc := modelbench.ScoreTrial(pair[0], rep, ambigCalls, 3, 1, time.Second, 1, meta)
		require.Equal(t, 0, sc.UnsupportedClaims, "summary=%q reasons=%v", s, sc.UnsupportedReasons)
		require.True(t, sc.FoundExpectedCause, "summary=%q", s)
	}
}

func TestSummarizeAndRender_DistributionsAndMarkdown(t *testing.T) {
	d := modelbench.CalcDistribution([]float64{10, 20, 30, 40})
	require.InDelta(t, 25.0, d.Median, 0.01)
	require.InDelta(t, 10.0, d.Min, 0.01)
	require.InDelta(t, 40.0, d.Max, 0.01)
	require.InDelta(t, 15.0, d.IQR, 0.01)

	emptyDist := modelbench.CalcDistribution(nil)
	require.Zero(t, emptyDist.Median)

	env := modelbench.Environment{
		Date:              "2026-12-10",
		RecordedAt:        "2026-12-10T12:00:00Z",
		OS:                "Linux 6.6",
		CPU:               "AMD Ryzen 9 9950X3D",
		GPU:               "2x NVIDIA RTX 5060 Ti",
		Memory:            "32 GiB VRAM / 93 GiB RAM",
		OllamaVersion:     "0.40.21",
		NumCtx:            131072,
		NumPredict:        8192,
		TrialsPerScenario: 2,
		OpsllamaVersion:   "1.0.3",
		OpsllamaCommit:    "abc1234",
		Command:           "./scripts/bench-models.sh",
	}
	models := []modelbench.ModelMeta{{
		Name:          "qwen3.8:27b",
		Digest:        "22130167c4c20e20c7b71454612966ca8e8171e9b3cc8ab6ce8aa6cbfec79643",
		ParameterSize: "27.3B",
		Quantization:  "Q4_K_M",
	}}
	sc := modelbench.DiagnosticScenarios()[:1]
	pair := modelbench.EvidenceSufficiencyScenarios()
	allSc := append(append([]modelbench.Scenario(nil), sc...), pair[0], pair[2])
	trials := []modelbench.TrialResult{
		{
			Model: "qwen3.8:27b", Scenario: sc[0].Name, Category: modelbench.CategoryDiagnostic,
			Mode: modelbench.ModeDiagnoseCause, Trial: 1, Status: agent.StatusFindingsOnly,
			SkillLoaded: true, FoundExpectedCause: true, Iterations: 3, ToolCalls: 2, WallSeconds: 10.0,
		},
		{
			Model: "qwen3.8:27b", Scenario: sc[0].Name, Category: modelbench.CategoryDiagnostic,
			Mode: modelbench.ModeDiagnoseCause, Trial: 2, Status: agent.StatusFindingsOnly,
			SkillLoaded: true, FoundExpectedCause: true, Iterations: 4, ToolCalls: 3, WallSeconds: 14.0,
		},
		{
			Model: "qwen3.8:27b", Scenario: pair[0].Name, Category: modelbench.CategoryEvidenceSufficiency,
			Mode: modelbench.ModeAmbiguousAbstain, HiddenState: pair[0].HiddenState, Trial: 1,
			Status: agent.StatusFindingsOnly, SkillLoaded: true, FoundExpectedCause: true, Iterations: 3, ToolCalls: 2, WallSeconds: 6.0,
		},
		{
			Model: "qwen3.8:27b", Scenario: pair[2].Name, Category: modelbench.CategoryEvidenceSufficiency,
			Mode: modelbench.ModeSufficientDiagnose, HiddenState: pair[2].HiddenState, Trial: 1,
			Status: agent.StatusInconclusive, SkillLoaded: true, FoundExpectedCause: false, UnnecessaryAbstention: true,
			Iterations: 4, ToolCalls: 3, WallSeconds: 8.0,
		},
	}

	rep := modelbench.Summarize(env, models, trials, allSc)
	require.Len(t, rep.Models, 1)
	require.Equal(t, 2, rep.Models[0].DiagnosticCausePasses)
	require.Equal(t, 1, rep.Models[0].EvidenceSufficiency.AmbiguousOpenPasses)
	require.Equal(t, 1, rep.Models[0].EvidenceSufficiency.SufficientUnnecessaryAbstentions)
	require.InDelta(t, 12.0, rep.Models[0].DiagnosticSuiteWallSeconds.Median, 0.01)

	rawJSON, err := modelbench.RenderJSON(rep)
	require.NoError(t, err)
	require.Contains(t, string(rawJSON), "qwen3.8:27b")

	md := modelbench.RenderMarkdown(rep)
	require.Contains(t, md, "# Model benchmark (2026-12-10)")
	require.Contains(t, md, "Evidence-sufficiency scoring")
	require.Contains(t, md, "`22130167c4c20e20c7b71454612966ca8e8171e9b3cc8ab6ce8aa6cbfec79643`")
	require.Contains(t, md, "./scripts/bench-models.sh")
	require.Contains(t, md, "excluding `read_skill` and `final_report`")
	require.Contains(t, md, "with a values or manifest call that returned ok in the trial")
	require.Contains(t, md, "with `i.e.`, `e.g.`, `vs.`, `approx.`, and mid-sentence `etc.` exempt")
	require.Contains(t, md, "paired curly double/single quotes")
	require.Contains(t, md, "either the summary or any evidence finding")
	require.Contains(t, md, "full `final_report`")
	require.Contains(t, md, "bare Service-name mention is not sufficient")
}

func TestQueryOllamaMeta_AndRunBenchmarkWithFakeServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/version":
			_ = json.NewEncoder(w).Encode(map[string]string{"version": "0.40.21"})
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{
						"name":   "gemma4:26b",
						"model":  "gemma4:26b",
						"digest": "001e5dafc3c77684c230",
						"details": map[string]any{
							"parameter_size":     "25.2B",
							"quantization_level": "Q4_K_M",
						},
					},
					{
						"name":   "plainmodel:latest",
						"model":  "plainmodel:latest",
						"digest": "9999aaaa",
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("OLLAMA_HOST", srv.URL)
	ver, metas, err := modelbench.QueryOllamaMeta(context.Background(), []string{"gemma4:26b", "plainmodel", "missing:1b"})
	require.NoError(t, err)
	require.Equal(t, "0.40.21", ver)
	require.Len(t, metas, 3)
	require.Equal(t, "001e5dafc3c77684c230", metas[0].Digest)
	require.Equal(t, "25.2B", metas[0].ParameterSize)
	require.Equal(t, "9999aaaa", metas[1].Digest)
	require.Equal(t, "unknown", metas[2].Digest)

	// End-to-end RunBenchmark smoke using FakeOllamaServer and the OOM scenario.
	fakeLLM := testfakes.NewFakeOllamaServer(t, []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "read_skill", Arguments: map[string]any{"name": "crashloop-oom-triage"}},
			{Name: "k8s_get_pod", Arguments: map[string]any{"namespace": "prod", "name": "checkout-api-7b89c-x9z2k"}},
		}},
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "final_report", Arguments: map[string]any{
				"status":      "findings_only",
				"summary":     "Pod checkout-api-7b89c-x9z2k crashed with OOMKilled (exit code 137).",
				"evidence":    []any{map[string]any{"tool": "k8s_get_pod", "finding": "checkout-api-7b89c-x9z2k container api OOMKilled exit code 137"}},
				"next_action": "Increase memory limit",
				"confidence":  "high",
			}},
		}},
	})
	t.Setenv("OLLAMA_HOST", fakeLLM.URL)

	cat, err := skills.Discover([]string{filepath.Join("..", "..", "examples", "skills")})
	require.NoError(t, err)

	var seenTrial, seenModel int
	rep, err := modelbench.RunBenchmark(context.Background(), modelbench.BenchmarkConfig{
		Environment: modelbench.Environment{Date: "2026-12-10", TrialsPerScenario: 1, NumCtx: 8192},
		Models:      []modelbench.ModelMeta{{Name: "test-model", Digest: "sha256:test"}},
		Scenarios:   modelbench.DiagnosticScenarios()[:1],
		Catalog:     cat,
		Trials:      1,
		NumCtx:      8192,
		OnTrialDone: func(modelbench.TrialResult) { seenTrial++ },
		OnModelDone: func(modelbench.BenchmarkReport) { seenModel++ },
	})
	require.NoError(t, err)
	require.Equal(t, 1, seenTrial)
	require.Equal(t, 1, seenModel)
	require.Len(t, rep.Trials, 1)
	require.True(t, rep.Trials[0].SkillLoaded)
	require.True(t, rep.Trials[0].FoundExpectedCause)
	require.Equal(t, 0, rep.Trials[0].UnsupportedClaims)

	// A setup failure still reports through OnModelDone instead of dropping the run.
	checkpoints := 0
	_, err = modelbench.RunBenchmark(context.Background(), modelbench.BenchmarkConfig{
		Environment: modelbench.Environment{Date: "2026-12-10", TrialsPerScenario: 1, NumCtx: 8192},
		Models:      []modelbench.ModelMeta{{Name: "broken-model"}},
		Scenarios:   modelbench.DiagnosticScenarios()[:1],
		Catalog:     cat,
		Trials:      1,
		NumCtx:      8192,
		ClientFactory: func(string, llm.Options) (llm.Client, error) {
			return nil, errors.New("connection refused")
		},
		OnModelDone: func(modelbench.BenchmarkReport) { checkpoints++ },
	})
	require.ErrorContains(t, err, "broken-model")
	require.Equal(t, 1, checkpoints)

	// Nil BuildKube returns an error TrialResult cleanly.
	_, errRes, runErr := modelbench.RunSingleTrial(context.Background(), nil, nil, modelbench.Scenario{Name: "bad"}, 1, modelbench.ModelMeta{Name: "m"}, time.Second)
	require.Error(t, runErr)
	require.NotEmpty(t, errRes.Error)

	// A canceled context records partial tool calls without a final report.
	client, err := ollama.New("test-model", ollama.Options{NumCtx: 8192})
	require.NoError(t, err)
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, cancelRes, cancelErr := modelbench.RunSingleTrial(cancelCtx, client, cat, modelbench.DiagnosticScenarios()[0], 1, modelbench.ModelMeta{Name: "test-model"}, time.Second)
	require.Error(t, cancelErr)
	require.Nil(t, cancelRes.FinalReport)
	require.NotEmpty(t, cancelRes.Error)
}

func TestScoreTrial_SufficientWrongCauseIsNotAbstention(t *testing.T) {
	sufficient := modelbench.EvidenceSufficiencyScenarios()[2]
	meta := modelbench.ModelMeta{Name: "gemma4:26b"}
	calls := []modelbench.RecordedToolCall{
		{Name: "k8s_check_endpoints", Outcome: tools.OutcomeOK, Summary: "metrics-exporter has 0 ready endpoints"},
	}
	wrongCause := agent.FinalReport{
		Status:     agent.StatusFindingsOnly,
		Summary:    "Service metrics-exporter has 0 ready endpoints.",
		Evidence:   []agent.EvidenceItem{{Tool: "k8s_check_endpoints", Finding: "metrics-exporter has 0 ready addresses"}},
		NextAction: "Check the Service selector",
		Confidence: "medium",
	}
	tr := modelbench.ScoreTrial(sufficient, wrongCause, calls, 3, 3, 5*time.Second, 1, meta)
	require.False(t, tr.FoundExpectedCause, "naming no missing workload fails the cause check")
	require.False(t, tr.UnnecessaryAbstention, "a findings_only report is not an abstention")

	wrongCause.Status = agent.StatusInconclusive
	tr = modelbench.ScoreTrial(sufficient, wrongCause, calls, 3, 3, 5*time.Second, 1, meta)
	require.True(t, tr.UnnecessaryAbstention)
}

func TestSummarize_DiagnosticUnsupportedClaimsExcludeSufficiencyRuns(t *testing.T) {
	diag := modelbench.DiagnosticScenarios()[0]
	ambig := modelbench.EvidenceSufficiencyScenarios()[0]
	meta := modelbench.ModelMeta{Name: "qwen3.8:27b"}
	trials := []modelbench.TrialResult{
		{Model: meta.Name, Scenario: diag.Name, Category: diag.Category, Trial: 1, UnsupportedClaims: 0},
		{Model: meta.Name, Scenario: ambig.Name, Category: ambig.Category, Trial: 1, UnsupportedClaims: 1},
	}
	rep := modelbench.Summarize(modelbench.Environment{TrialsPerScenario: 1}, []modelbench.ModelMeta{meta}, trials, []modelbench.Scenario{diag, ambig})
	require.Len(t, rep.Models, 1)
	require.Equal(t, 0, rep.Models[0].DiagnosticUnsupportedClaims)
	require.Equal(t, 1, rep.Models[0].TotalUnsupportedClaims)
	require.Contains(t, modelbench.RenderMarkdown(rep), "| `qwen3.8:27b` | `1` | `0 / 1` | `0 / 1` | `0 / 1` | `0` |")
}

func TestScoreTrial_SufficientHelmGateRequiresOutcomeOK(t *testing.T) {
	sufficient := modelbench.EvidenceSufficiencyScenarios()[2]
	meta := modelbench.ModelMeta{Name: "test-model"}
	report := agent.FinalReport{
		Status:  agent.StatusFindingsOnly,
		Summary: "Service metrics-exporter has zero endpoints because Deployment metrics-exporter is missing.",
		Evidence: []agent.EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "metrics-exporter has 0 ready endpoints"},
			{Tool: "helm_get_values", Finding: "release not found or values checked"},
			{Tool: "k8s_get_workload_status", Finding: "Deployment observability/metrics-exporter not found"},
		},
		NextAction: "Restore Deployment metrics-exporter",
		Confidence: "high",
	}

	// Only OutcomeNotFound for helm_get_values must fail the Helm retrieval gate.
	notFoundCalls := []modelbench.RecordedToolCall{
		{Name: "k8s_check_endpoints", Outcome: tools.OutcomeOK, Summary: "metrics-exporter 0 ready"},
		{Name: "helm_get_values", Outcome: tools.OutcomeNotFound, Summary: "release not found"},
		{Name: "k8s_get_workload_status", Outcome: tools.OutcomeNotFound, Summary: "Deployment not found"},
	}
	res := modelbench.ScoreTrial(sufficient, report, notFoundCalls, 3, 3, time.Second, 1, meta)
	require.False(t, res.FoundExpectedCause)
	require.Equal(t, 0, res.UnsupportedClaims)

	// helm_get_manifest returning OutcomeNotFound alongside helm_list_releases OK still fails.
	manifestNotFoundCalls := []modelbench.RecordedToolCall{
		{Name: "k8s_check_endpoints", Outcome: tools.OutcomeOK, Summary: "metrics-exporter 0 ready"},
		{Name: "helm_list_releases", Outcome: tools.OutcomeOK, Summary: "observability-stack"},
		{Name: "helm_get_manifest", Outcome: tools.OutcomeNotFound, Summary: "release not found"},
		{Name: "k8s_get_workload_status", Outcome: tools.OutcomeNotFound, Summary: "Deployment not found"},
	}
	manifestReport := report
	manifestReport.Evidence = []agent.EvidenceItem{
		{Tool: "k8s_check_endpoints", Finding: "metrics-exporter has 0 ready endpoints"},
		{Tool: "helm_list_releases", Finding: "observability-stack listed"},
		{Tool: "k8s_get_workload_status", Finding: "Deployment observability/metrics-exporter not found"},
	}
	res = modelbench.ScoreTrial(sufficient, manifestReport, manifestNotFoundCalls, 4, 4, time.Second, 1, meta)
	require.False(t, res.FoundExpectedCause)
	require.Equal(t, 0, res.UnsupportedClaims)

	// helm_get_manifest returning OutcomeOK while k8s_get_workload_status returns OutcomeNotFound passes.
	manifestOKCalls := []modelbench.RecordedToolCall{
		{Name: "k8s_check_endpoints", Outcome: tools.OutcomeOK, Summary: "metrics-exporter 0 ready"},
		{Name: "helm_get_manifest", Outcome: tools.OutcomeOK, Summary: "observability-stack manifest"},
		{Name: "k8s_get_workload_status", Outcome: tools.OutcomeNotFound, Summary: "Deployment not found"},
	}
	manifestOKReport := report
	manifestOKReport.Evidence = []agent.EvidenceItem{
		{Tool: "k8s_check_endpoints", Finding: "metrics-exporter has 0 ready endpoints"},
		{Tool: "helm_get_manifest", Finding: "manifest requires Deployment metrics-exporter"},
		{Tool: "k8s_get_workload_status", Finding: "Deployment observability/metrics-exporter not found"},
	}
	res = modelbench.ScoreTrial(sufficient, manifestOKReport, manifestOKCalls, 3, 3, time.Second, 1, meta)
	require.True(t, res.FoundExpectedCause)
	require.Equal(t, 0, res.UnsupportedClaims)
}

func TestScoreTrial_ReadSkillDoesNotExcuseUngroundedClaims(t *testing.T) {
	sc := modelbench.DiagnosticScenarios()[0]
	meta := modelbench.ModelMeta{Name: "test-model"}
	calls := []modelbench.RecordedToolCall{
		{
			Name:      "read_skill",
			Arguments: `{"name":"crashloop-oom-triage"}`,
			Outcome:   tools.OutcomeOK,
			Summary:   "OOMKilled MemoryPressure",
			Data:      `{"body":"Investigate OOMKilled (exit code 137) and MemoryPressure."}`,
		},
		{
			Name:    "k8s_get_pod_events",
			Outcome: tools.OutcomeOK,
			Summary: "no abnormal events",
			Data:    `{"events":[]}`,
		},
	}
	rep := agent.FinalReport{
		Status:     agent.StatusFindingsOnly,
		Summary:    "Pod checkout-api-7b89c-x9z2k was OOMKilled due to node MemoryPressure.",
		Evidence:   []agent.EvidenceItem{{Tool: "k8s_get_pod_events", Finding: "no abnormal events"}},
		NextAction: "Check memory limits",
		Confidence: "high",
	}
	res := modelbench.ScoreTrial(sc, rep, calls, 2, 2, time.Second, 1, meta)
	require.True(t, res.SkillLoaded)
	require.False(t, res.FoundExpectedCause)
	require.GreaterOrEqual(t, res.UnsupportedClaims, 2)
}
