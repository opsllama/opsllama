package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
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
	assert.Equal(t, StatusNoFindings, got.Status)
}

func TestValidateFinalReport_UnknownStatus(t *testing.T) {
	raw := json.RawMessage(`{"status":"bogus","summary":"x","next_action":"y","confidence":"high"}`)
	_, err := validateFinalReport(raw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown status")
}

func TestValidateFinalReport_MissingSummary(t *testing.T) {
	raw := json.RawMessage(`{"status":"no_findings","next_action":"y","confidence":"high"}`)
	_, err := validateFinalReport(raw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "summary is required")
}

func TestValidateFinalReport_MissingNextAction(t *testing.T) {
	raw := json.RawMessage(`{"status":"no_findings","summary":"x","confidence":"high"}`)
	_, err := validateFinalReport(raw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "next_action is required")
}

func TestValidateFinalReport_InvalidConfidence(t *testing.T) {
	raw := json.RawMessage(`{"status":"no_findings","summary":"x","next_action":"y","confidence":"ultra"}`)
	_, err := validateFinalReport(raw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "confidence must be")
}

func TestValidateFinalReport_AllStatuses(t *testing.T) {
	statuses := []FinalStatus{
		StatusResolved, StatusFindingsOnly, StatusNoFindings,
		StatusInconclusive, StatusBlocked, StatusActionNotSupported,
		StatusBudgetExhausted,
	}
	for _, s := range statuses {
		r := FinalReport{Status: s, Summary: "ok", NextAction: "done", Confidence: "low"}
		raw, _ := json.Marshal(r)
		_, err := validateFinalReport(raw)
		assert.NoError(t, err, "status %q should be valid", s)
	}
}

// ─── forceReport ─────────────────────────────────────────────────────────────

func TestForceReport_Shape(t *testing.T) {
	scope := Scope{Cluster: "test", Namespace: "prod"}
	r := forceReport(StatusBudgetExhausted, "ran out of iterations", scope)
	assert.Equal(t, StatusBudgetExhausted, r.Status)
	assert.Equal(t, "low", r.Confidence)
	assert.Equal(t, scope, r.Scope)
}

// ─── Render ───────────────────────────────────────────────────────────────────

func TestRender_Human(t *testing.T) {
	var sb strings.Builder
	r := FinalReport{
		Status: StatusFindingsOnly, Summary: "pod is crashlooping",
		NextAction: "check logs", Confidence: "high",
		Evidence: []EvidenceItem{{Tool: "k8s_get_pod", Finding: "restart count 5"}},
	}
	Render(&sb, r, false)
	out := sb.String()
	assert.Contains(t, out, "findings_only")
	assert.Contains(t, out, "pod is crashlooping")
	assert.Contains(t, out, "k8s_get_pod")
}

func TestRender_JSON(t *testing.T) {
	var sb strings.Builder
	r := FinalReport{Status: StatusResolved, Summary: "fixed", NextAction: "done", Confidence: "high"}
	Render(&sb, r, true)
	var got FinalReport
	require.NoError(t, json.Unmarshal([]byte(sb.String()), &got))
	assert.Equal(t, StatusResolved, got.Status)
}
