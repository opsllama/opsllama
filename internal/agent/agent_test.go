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
	// jsonschema/v6 reports enum violations as "value must be one of ..."
	assert.Contains(t, err.Error(), "status")
}

func TestValidateFinalReport_MissingSummary(t *testing.T) {
	raw := json.RawMessage(`{"status":"no_findings","next_action":"y","confidence":"high"}`)
	_, err := validateFinalReport(raw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "summary")
}

func TestValidateFinalReport_MissingNextAction(t *testing.T) {
	raw := json.RawMessage(`{"status":"no_findings","summary":"x","confidence":"high"}`)
	_, err := validateFinalReport(raw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "next_action")
}

func TestValidateFinalReport_InvalidConfidence(t *testing.T) {
	raw := json.RawMessage(`{"status":"no_findings","summary":"x","next_action":"y","confidence":"ultra"}`)
	_, err := validateFinalReport(raw)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "confidence")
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

func TestValidateFinalReport_InvalidJSON(t *testing.T) {
	_, err := validateFinalReport(json.RawMessage(`not-json`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "JSON")
}

func TestValidateFinalReport_WithEvidence(t *testing.T) {
	r := FinalReport{
		Status:     StatusFindingsOnly,
		Summary:    "pod crashlooping",
		NextAction: "check logs",
		Confidence: "high",
		Evidence: []EvidenceItem{
			{Tool: "k8s_get_pod", Finding: "restart count 10"},
		},
	}
	raw, _ := json.Marshal(r)
	got, err := validateFinalReport(raw)
	require.NoError(t, err)
	assert.Len(t, got.Evidence, 1)
	assert.Equal(t, "k8s_get_pod", got.Evidence[0].Tool)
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
	require.NoError(t, Render(&sb, r, false))
	out := sb.String()
	assert.Contains(t, out, "findings_only")
	assert.Contains(t, out, "pod is crashlooping")
	assert.Contains(t, out, "k8s_get_pod")
}

func TestRender_JSON(t *testing.T) {
	var sb strings.Builder
	r := FinalReport{Status: StatusResolved, Summary: "fixed", NextAction: "done", Confidence: "high"}
	require.NoError(t, Render(&sb, r, true))
	var got FinalReport
	require.NoError(t, json.Unmarshal([]byte(sb.String()), &got))
	assert.Equal(t, StatusResolved, got.Status)
}
