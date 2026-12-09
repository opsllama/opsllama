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
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// ─── validateFinalReport ──────────────────────────────────────────────────────

func TestValidateFinalReport_Valid(t *testing.T) {
	r := FinalReport{
		Status:     StatusNoFindings,
		Summary:    "No issues found",
		NextAction: "Re-run with a wider scope",
		Confidence: "high",
	}
	raw, _ := json.Marshal(r)
	got, err := validateFinalReport(raw)
	require.NoError(t, err)
	require.Equal(t, StatusNoFindings, got.Status)
}

func TestValidateFinalReport_UnknownStatus(t *testing.T) {
	raw := json.RawMessage(`{"status":"bogus","summary":"x","next_action":"y","confidence":"high"}`)
	_, err := validateFinalReport(raw)
	require.Error(t, err)
	// jsonschema/v6 reports enum violations as "value must be one of ..."
	require.Contains(t, err.Error(), "status")
}

func TestValidateFinalReport_MissingSummary(t *testing.T) {
	raw := json.RawMessage(`{"status":"no_findings","next_action":"y","confidence":"high"}`)
	_, err := validateFinalReport(raw)
	require.Error(t, err)
	require.Contains(t, err.Error(), "summary")
}

func TestValidateFinalReport_MissingNextAction(t *testing.T) {
	raw := json.RawMessage(`{"status":"no_findings","summary":"x","confidence":"high"}`)
	_, err := validateFinalReport(raw)
	require.Error(t, err)
	require.Contains(t, err.Error(), "next_action")
}

func TestValidateFinalReport_InvalidConfidence(t *testing.T) {
	raw := json.RawMessage(`{"status":"no_findings","summary":"x","next_action":"y","confidence":"ultra"}`)
	_, err := validateFinalReport(raw)
	require.Error(t, err)
	require.Contains(t, err.Error(), "confidence")
}

func TestValidateFinalReport_AllStatuses(t *testing.T) {
	statuses := []FinalStatus{
		StatusResolved, StatusFindingsOnly, StatusNoFindings,
		StatusInconclusive, StatusBlocked, StatusActionNotSupported,
		StatusBudgetExhausted,
	}
	for _, s := range statuses {
		r := FinalReport{Status: s, Summary: "ok", NextAction: "done", Confidence: "low"}
		if s == StatusResolved || s == StatusFindingsOnly {
			r.Evidence = []EvidenceItem{{Tool: "k8s_get_pod", Finding: "Container exited with code 137"}}
		}
		raw, _ := json.Marshal(r)
		_, err := validateFinalReport(raw)
		require.NoError(t, err, "status %q should be valid", s)
	}
}

func TestValidateFinalReport_InvalidJSON(t *testing.T) {
	_, err := validateFinalReport(json.RawMessage(`not-json`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "JSON")
}

func TestValidateFinalReport_WithEvidenceAndHypotheses(t *testing.T) {
	r := FinalReport{
		Status:     StatusFindingsOnly,
		Summary:    "pod crashlooping",
		NextAction: "check logs",
		Confidence: "high",
		Evidence: []EvidenceItem{
			{Tool: "k8s_get_pod", Finding: "restart count 10"},
		},
		Hypotheses: []HypothesisItem{
			{Claim: "ConfigMap key missing in prod", ConfirmBy: "Inspect mounted env vars and ConfigMap keys"},
		},
	}
	raw, _ := json.Marshal(r)
	got, err := validateFinalReport(raw)
	require.NoError(t, err)
	require.Len(t, got.Evidence, 1)
	require.Equal(t, "k8s_get_pod", got.Evidence[0].Tool)
	require.Len(t, got.Hypotheses, 1)
	require.Equal(t, "ConfigMap key missing in prod", got.Hypotheses[0].Claim)
}

func TestValidateFinalReport_RejectsMissingEvidenceForFindings(t *testing.T) {
	for _, s := range []FinalStatus{StatusFindingsOnly, StatusResolved} {
		raw, _ := json.Marshal(FinalReport{
			Status:     s,
			Summary:    "pod failing",
			NextAction: "check pod",
			Confidence: "medium",
		})
		_, err := validateFinalReport(raw)
		require.Error(t, err)
		require.Contains(t, err.Error(), "evidence")
	}
}

func TestValidateFinalReport_RejectsSpeculativeEvidence(t *testing.T) {
	cases := []string{
		"Liveness probe failed, likely a version mismatch with Kubernetes 1.34",
		"Pod restarted, probably out of memory",
		"Traffic error may be caused by missing Helm value",
		"503 errors could be upstream timeout",
		"Queue spike appears to be throttled",
		"metrics-svc has 0 endpoints, maybe a broken selector",
		"0 ready endpoints, I suspect a disabled optional component",
		"Probe failing, seems like an image tag mismatch",
		"Pod pending, might have hit a quota limit",
		"Workload degraded, perhaps a bad config",
		"the selector appears to exclude the metrics pods",
		"the selector seems broken after the rollout",
		"pod logs suggest an OOM kill",
		"I believe the image tag is wrong",
		"pod looked like it ran out of memory",
		"selector looks to be misaligned",
		"I would guess a missing secret",
		"the deployment appeared to fail after the sync",
		"the service apparently lost endpoints",
		"the rollout might explain why the Service has no endpoints",
		"the probe may follow the connection reset",
		"the crash could coincide with the rollout",
	}
	for _, finding := range cases {
		raw, _ := json.Marshal(FinalReport{
			Status:     StatusFindingsOnly,
			Summary:    "pod unhealthy",
			NextAction: "check",
			Confidence: "medium",
			Evidence:   []EvidenceItem{{Tool: "k8s_get_pod", Finding: finding}},
		})
		_, err := validateFinalReport(raw)
		require.Error(t, err, "finding %q must be rejected as speculative", finding)
		require.Contains(t, err.Error(), "hypotheses")
	}
}

func TestValidateFinalReport_AllowsQuotedSpeculativeWordsInLogs(t *testing.T) {
	raw, _ := json.Marshal(FinalReport{
		Status:     StatusFindingsOnly,
		Summary:    "pod logged configuration warning",
		NextAction: "inspect app config",
		Confidence: "high",
		Evidence: []EvidenceItem{
			{Tool: " k8s_get_pod_logs ", Finding: `app logs show: "WARN: configuration may be stale"`},
			{Tool: "k8s_get_pod_events", Finding: "event message: `upstream connection might have been reset`"},
			{Tool: "k8s_get_pod_events", Finding: `event message: "Back-off restarting failed container due to OOM"`},
			{Tool: "k8s_get_pod_logs", Finding: `app logs show (truncated): "WARN: configuration may be stale`},
			{Tool: "k8s_get_pod_events", Finding: "event excerpt (truncated): `connection might have been reset"},
			{Tool: "k8s_check_endpoints", Finding: "results from the endpoint check show 0 ready endpoints"},
			{Tool: "prometheus_query", Finding: "the check returned 0 results in namespace prod"},
			{Tool: "k8s_get_pod_events", Finding: "events and logs checked; no root cause found"},
			{Tool: "k8s_get_pod_events", Finding: "no root cause visible in the k8s_get_pod_events output"},
			{Tool: "k8s_check_endpoints", Finding: "the result in the endpoint slice was 0 ready endpoints"},
			{Tool: "prometheus_query", Finding: "the results in namespace prod were empty"},
			{Tool: "k8s_get_pod_logs", Finding: "logs do not show a root cause"},
			{Tool: "k8s_get_pod_events", Finding: "the root cause is not the cluster version"},
			{Tool: "k8s_get_pod_events", Finding: "the error appeared twice in the events"},
			{Tool: "k8s_get_pod", Finding: "pod could not be read"},
			{Tool: "k8s_get_pod_events", Finding: "the pod restarted on May 3"},
			{Tool: "prometheus_query", Finding: "the query returned no results in namespace prod"},
			{Tool: "k8s_get_pod_logs", Finding: "logs (truncated): \"connection may be reset; retrying"},
			{Tool: "k8s_get_pod_logs", Finding: "logs (truncated): `upstream might be down — retry 3"},
		},
	})
	got, err := validateFinalReport(raw)
	require.NoError(t, err)
	require.Equal(t, "k8s_get_pod_logs", got.Evidence[0].Tool)
}

func TestValidateFinalReport_RejectsUnhedgedCausalEvidence(t *testing.T) {
	cases := []string{
		"metrics-svc has 0 endpoints; traffic blackhole caused by a broken selector",
		"probe failure due to a cluster version mismatch",
		"metrics-svc has 0 endpoints because of a broken selector",
		"pod failed because the selector is wrong",
		"service error is the result of a missing pod",
		"timeout results from a stalled downstream pod",
		"probe failures resulting from the bad image tag",
		"the broken selector caused the zero endpoints",
		"the timeout resulted in a 503 from the service",
		"the cause of the zero endpoints is a selector mismatch in the deployment",
		"the pod restarts stem from OOMKills in the container",
		"the 503s are triggered by the failed readiness probe",
		"the errors are attributable to the stale image tag",
		"the selector mismatch causes the 503s",
		"the rollout led to zero endpoints",
		"the quota exhaustion results in pending pods",
		"the failure is attributed to the stale image tag",
		"empty services are traffic blackholes",
		"logs show: \"Back-off restarting failed container (truncated) — the root cause is the memory limit exceeded",
		"logs show: \"WARN: config (truncated) — likely from missing secret",
		"root cause is container memory limit 512Mi",
		"the readiness probe results in repeated container restarts",
		"the check results in a restart",
		"the query results from a stale cache",
		"timeout results from a stalled downstream pod and events show backoff",
		"the restarts result in 503s and the logs contain timeouts",
		"metrics-svc is a traffic black hole",
		"traffic is being blackholed by metrics-svc",
		"traffic black-holed at metrics-svc",
		"logs (truncated): \"connection reset; likely a bad upstream",
		"logs (truncated): \"connection reset — the root cause is the upstream",
	}
	for _, finding := range cases {
		raw, _ := json.Marshal(FinalReport{
			Status:     StatusFindingsOnly,
			Summary:    "service unhealthy",
			NextAction: "inspect",
			Confidence: "medium",
			Evidence:   []EvidenceItem{{Tool: "k8s_check_endpoints", Finding: finding}},
		})
		_, err := validateFinalReport(raw)
		require.Error(t, err, "finding %q must be rejected as an unquoted causal assertion", finding)
		require.Contains(t, err.Error(), "hypotheses")
	}

	t.Run("allows_confirmed_cause_in_summary_when_evidence_is_observational", func(t *testing.T) {
		raw, _ := json.Marshal(FinalReport{
			Status:     StatusResolved,
			Summary:    "Resolved 503 outage caused by broken selector on api-svc after rollout undo",
			NextAction: "monitor endpoints",
			Confidence: "high",
			Evidence: []EvidenceItem{
				{Tool: "k8s_check_endpoints", Finding: "api-svc had 0 ready endpoints before rollback and 3 ready endpoints after rollback"},
			},
		})
		_, err := validateFinalReport(raw)
		require.NoError(t, err)
	})
}

func TestValidateFinalReport_SummarySpeculationRequiresHypotheses(t *testing.T) {
	t.Run("rejects_speculative_summary_without_hypotheses", func(t *testing.T) {
		raw, _ := json.Marshal(FinalReport{
			Status:     StatusFindingsOnly,
			Summary:    "api-0 liveness probes failing; likely a version mismatch with the cluster's Kubernetes version",
			NextAction: "check helm chart version",
			Confidence: "medium",
			Evidence: []EvidenceItem{
				{Tool: "k8s_get_pod", Finding: `liveness probe failed: "no such file or directory"`},
			},
		})
		_, err := validateFinalReport(raw)
		require.Error(t, err)
		require.Contains(t, err.Error(), "hypotheses")
	})

	t.Run("accepts_speculative_summary_when_hypotheses_are_listed", func(t *testing.T) {
		raw, _ := json.Marshal(FinalReport{
			Status:     StatusFindingsOnly,
			Summary:    "api-0 liveness probes failing; unconfirmed hypothesis: likely a version mismatch with the cluster's Kubernetes version",
			NextAction: "check helm release version",
			Confidence: "medium",
			Evidence: []EvidenceItem{
				{Tool: "k8s_get_pod", Finding: `liveness probe failed: "no such file or directory"`},
			},
			Hypotheses: []HypothesisItem{
				{
					Claim:     "Chart version differs from cluster Kubernetes version",
					ConfirmBy: "Run helm_get_release on the namespace to inspect chart appVersion",
				},
			},
		})
		_, err := validateFinalReport(raw)
		require.NoError(t, err)
	})
}

func TestValidateFinalReport_RejectsInvalidEvidenceOrHypotheses(t *testing.T) {
	t.Run("non_diagnostic_tool_read_skill", func(t *testing.T) {
		raw, _ := json.Marshal(FinalReport{
			Status:     StatusFindingsOnly,
			Summary:    "pod unhealthy",
			NextAction: "check",
			Confidence: "medium",
			Evidence:   []EvidenceItem{{Tool: "read_skill", Finding: "read checklist"}},
		})
		_, err := validateFinalReport(raw)
		require.Error(t, err)
		require.Contains(t, err.Error(), "read_skill")
	})

	t.Run("whitespace_evidence", func(t *testing.T) {
		raw, _ := json.Marshal(FinalReport{
			Status:     StatusFindingsOnly,
			Summary:    "pod unhealthy",
			NextAction: "check",
			Confidence: "medium",
			Evidence:   []EvidenceItem{{Tool: "   ", Finding: "exit 1"}},
		})
		_, err := validateFinalReport(raw)
		require.Error(t, err)
	})

	t.Run("hypothesis_missing_confirm_by", func(t *testing.T) {
		raw := json.RawMessage(`{
			"status": "inconclusive",
			"summary": "No direct cause found",
			"hypotheses": [{"claim": "version mismatch"}],
			"next_action": "check chart version",
			"confidence": "low"
		}`)
		_, err := validateFinalReport(raw)
		require.Error(t, err)
		require.Contains(t, err.Error(), "confirm_by")
	})

	t.Run("whitespace_summary", func(t *testing.T) {
		raw := json.RawMessage(`{"status":"no_findings","summary":"   ","next_action":"none","confidence":"high"}`)
		_, err := validateFinalReport(raw)
		require.Error(t, err)
		require.Contains(t, err.Error(), "summary")
	})
}

func TestFinalReportTool_SchemaValidAndHasHypotheses(t *testing.T) {
	schema := string(FinalReportTool{}.Schema())
	require.Contains(t, schema, `"hypotheses"`)
	require.Contains(t, schema, `"confirm_by"`)
	require.Contains(t, FinalReportTool{}.Description(), "hypotheses")
}

// ─── forceReport ─────────────────────────────────────────────────────────────

func TestForceReport_Shape(t *testing.T) {
	scope := Scope{Cluster: "test", Namespace: "prod"}
	r := forceReport(StatusBudgetExhausted, "ran out of iterations", scope)
	require.Equal(t, StatusBudgetExhausted, r.Status)
	require.Equal(t, "low", r.Confidence)
	require.Equal(t, scope, r.Scope)
}

// ─── Render ───────────────────────────────────────────────────────────────────

func TestRender_Human(t *testing.T) {
	var sb strings.Builder
	r := FinalReport{
		Status: StatusFindingsOnly, Summary: "pod is crashlooping",
		NextAction: "check logs", Confidence: "high",
		Evidence: []EvidenceItem{{Tool: "k8s_get_pod", Finding: "restart count 5"}},
		Hypotheses: []HypothesisItem{
			{Claim: "Helm chart version differs from baseline", ConfirmBy: "Run helm_get_release on namespace"},
		},
	}
	require.NoError(t, Render(&sb, r, false))
	out := sb.String()
	require.Contains(t, out, "findings_only")
	require.Contains(t, out, "Observed findings")
	require.Contains(t, out, "pod is crashlooping")
	require.Contains(t, out, "k8s_get_pod")
	require.Contains(t, out, "Hypotheses (unconfirmed)")
	require.Contains(t, out, "Confirm by:")
	require.Contains(t, out, "helm_get_release")
}

func TestRender_JSON(t *testing.T) {
	var sb strings.Builder
	r := FinalReport{
		Status:     StatusInconclusive,
		Summary:    "unconfirmed",
		Hypotheses: []HypothesisItem{{Claim: "optional component disabled", ConfirmBy: "Check Helm values"}},
		NextAction: "inspect values",
		Confidence: "low",
	}
	require.NoError(t, Render(&sb, r, true))
	var got FinalReport
	require.NoError(t, json.Unmarshal([]byte(sb.String()), &got))
	require.Equal(t, StatusInconclusive, got.Status)
	require.Len(t, got.Hypotheses, 1)
	require.Equal(t, "Check Helm values", got.Hypotheses[0].ConfirmBy)
}

func TestTrafficBlackholeRe_MatchesSpellings(t *testing.T) {
	for _, summary := range []string{
		"metrics-svc is a traffic blackhole",
		"empty services are traffic blackholes",
		"metrics-svc is a traffic black hole with 0 ready endpoints",
		"traffic is being blackholed by metrics-svc",
		"traffic black-holed at metrics-svc",
	} {
		require.True(t, trafficBlackholeRe.MatchString(summary), "summary %q must trigger the workload/Helm check", summary)
	}
	require.False(t, trafficBlackholeRe.MatchString("metrics-svc reports 0 ready endpoints"))
}
