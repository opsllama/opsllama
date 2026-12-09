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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/testfakes"
	"github.com/opsllama/opsllama/internal/tools"
)

func TestLoop_RejectsEvidenceForUnexecutedTool_ThenAcceptsGroundedRetry(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("k8s_get_pod"))
	reg.Register(agent.FinalReportTool{})

	turns := []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "k8s_get_pod", Arguments: map[string]any{"name": "api-0"}},
		}},
		// First final_report cites helm_get_release which was never called.
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
			"status":      "findings_only",
			"summary":     "api-0 probe failing due to version mismatch",
			"evidence":    []any{map[string]any{"tool": "helm_get_release", "finding": "chart version mismatch"}},
			"next_action": "check chart",
			"confidence":  "medium",
		}}}},
		// Retry cites only the executed tool and moves unconfirmed cause to hypotheses.
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
			"status":   "findings_only",
			"summary":  "api-0 liveness probe returned no such file or directory",
			"evidence": []any{map[string]any{"tool": "k8s_get_pod", "finding": "liveness probe failed: no such file or directory"}},
			"hypotheses": []any{map[string]any{
				"claim":      "Chart version differs from cluster version",
				"confirm_by": "Run helm_get_release on the namespace",
			}},
			"next_action": "Inspect helm release version",
			"confidence":  "medium",
		}}}},
	}

	report, err := runLoop(t, turns, reg, buildDeps(), minBudget())
	require.NoError(t, err)
	require.Equal(t, agent.StatusFindingsOnly, report.Status)
	require.Len(t, report.Evidence, 1)
	require.Equal(t, "k8s_get_pod", report.Evidence[0].Tool)
	require.Len(t, report.Hypotheses, 1)
}

func TestLoop_RefusesRepeatedlyUngroundedReport(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(agent.FinalReportTool{})

	ungrounded := testfakes.OllamaTurn{ToolCalls: []testfakes.OllamaToolCall{{
		Name: "final_report",
		Arguments: map[string]any{
			"status":      "findings_only",
			"summary":     "Service has 0 endpoints",
			"evidence":    []any{map[string]any{"tool": "k8s_check_endpoints", "finding": "0 ready endpoints"}},
			"next_action": "check deployment",
			"confidence":  "high",
		},
	}}}

	report, err := runLoop(t, []testfakes.OllamaTurn{ungrounded, ungrounded}, reg, buildDeps(), minBudget())
	require.NoError(t, err)
	require.Equal(t, agent.StatusInconclusive, report.Status)
	require.Contains(t, report.Summary, "was not executed")
}

func TestLoop_RejectsFindingsOnlyWhenCitedToolErrored(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(stubTool{
		name: "k8s_get_pod",
		execute: func(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
			return tools.Envelope{Outcome: tools.OutcomeError, Summary: "RBAC forbidden", Error: "forbidden"}, nil
		},
	})
	reg.Register(agent.FinalReportTool{})

	turns := []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "k8s_get_pod", Arguments: map[string]any{}},
		}},
		// Citing an errored tool with findings_only should be rejected.
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
			"status":      "findings_only",
			"summary":     "pod crashed",
			"evidence":    []any{map[string]any{"tool": "k8s_get_pod", "finding": "pod could not be read"}},
			"next_action": "grant RBAC",
			"confidence":  "low",
		}}}},
		// Retry uses blocked status honestly.
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
			"status":      "blocked",
			"summary":     "Pod check failed with RBAC error",
			"evidence":    []any{map[string]any{"tool": "k8s_get_pod", "finding": "RBAC forbidden"}},
			"next_action": "grant RBAC read permissions",
			"confidence":  "high",
		}}}},
	}

	report, err := runLoop(t, turns, reg, buildDeps(), minBudget())
	require.NoError(t, err)
	require.Equal(t, agent.StatusBlocked, report.Status)
}

func TestLoop_RejectsSpeculativeEvidence_MovesToHypotheses(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("k8s_check_endpoints"))
	reg.Register(agent.FinalReportTool{})

	turns := []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "k8s_check_endpoints", Arguments: map[string]any{"namespace": "prod"}},
		}},
		// Speculative cause inside evidence must be rejected.
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
			"status":      "findings_only",
			"summary":     "metrics-svc has no endpoints",
			"evidence":    []any{map[string]any{"tool": "k8s_check_endpoints", "finding": "metrics-svc has 0 endpoints, likely a broken selector"}},
			"next_action": "check deployment",
			"confidence":  "medium",
		}}}},
		// Retried report states the observation in evidence and hypothesis separately.
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
			"status":   "findings_only",
			"summary":  "metrics-svc has 0 ready endpoints; backing component check needed",
			"evidence": []any{map[string]any{"tool": "k8s_check_endpoints", "finding": "service metrics-svc has 0 ready endpoints"}},
			"hypotheses": []any{map[string]any{
				"claim":      "Optional chart component is disabled or selector mismatches pods",
				"confirm_by": "Inspect owning Deployment/StatefulSet and Helm chart values",
			}},
			"next_action": "Verify whether metrics component is enabled",
			"confidence":  "medium",
		}}}},
	}

	report, err := runLoop(t, turns, reg, buildDeps(), minBudget())
	require.NoError(t, err)
	require.Equal(t, agent.StatusFindingsOnly, report.Status)
	require.Len(t, report.Hypotheses, 1)
}

func TestLoop_AcceptsWhitespacePaddedExecutedToolName(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("k8s_get_pod"))
	reg.Register(agent.FinalReportTool{})

	turns := []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "k8s_get_pod", Arguments: map[string]any{"name": "api-0"}},
		}},
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
			"status":      "findings_only",
			"summary":     "api-0 crashed",
			"evidence":    []any{map[string]any{"tool": " k8s_get_pod ", "finding": "exit code 137"}},
			"next_action": "check memory limit",
			"confidence":  "high",
		}}}},
	}

	report, err := runLoop(t, turns, reg, buildDeps(), minBudget())
	require.NoError(t, err)
	require.Equal(t, agent.StatusFindingsOnly, report.Status)
	require.Equal(t, "k8s_get_pod", report.Evidence[0].Tool)
}

func TestLoop_RejectsUnhedgedCausalEvidence_ThenAcceptsRetry(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("k8s_check_endpoints"))
	reg.Register(agent.FinalReportTool{})

	turns := []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "k8s_check_endpoints", Arguments: map[string]any{"namespace": "prod"}},
		}},
		// Unhedged causal assertion in evidence must be rejected even though k8s_check_endpoints succeeded.
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
			"status":      "findings_only",
			"summary":     "metrics-svc has 0 endpoints",
			"evidence":    []any{map[string]any{"tool": "k8s_check_endpoints", "finding": "metrics-svc has 0 endpoints; traffic blackhole caused by a broken selector"}},
			"next_action": "check deployment",
			"confidence":  "medium",
		}}}},
		// Retry keeps evidence purely observational and moves the candidate cause into hypotheses.
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
			"status":   "findings_only",
			"summary":  "metrics-svc has 0 ready endpoints",
			"evidence": []any{map[string]any{"tool": "k8s_check_endpoints", "finding": "metrics-svc has 0 ready endpoints"}},
			"hypotheses": []any{map[string]any{
				"claim":      "Service selector does not match running pods or component is disabled",
				"confirm_by": "Call k8s_get_workload_status and helm_get_release",
			}},
			"next_action": "Verify owning workload or chart values",
			"confidence":  "medium",
		}}}},
	}

	report, err := runLoop(t, turns, reg, buildDeps(), minBudget())
	require.NoError(t, err)
	require.Equal(t, agent.StatusFindingsOnly, report.Status)
	require.Len(t, report.Evidence, 1)
	require.Len(t, report.Hypotheses, 1)
}

func TestLoop_RejectsTrafficBlackholeSummaryWithoutWorkloadOrHelmCheck(t *testing.T) {
	t.Run("rejected_without_workload_or_helm_check", func(t *testing.T) {
		reg := tools.NewRegistry()
		reg.Register(newEchoTool("k8s_check_endpoints"))
		reg.Register(agent.FinalReportTool{})

		turns := []testfakes.OllamaTurn{
			{ToolCalls: []testfakes.OllamaToolCall{
				{Name: "k8s_check_endpoints", Arguments: map[string]any{"namespace": "prod"}},
			}},
			{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
				"status":      "findings_only",
				"summary":     "metrics-svc is a traffic blackhole with 0 endpoints",
				"evidence":    []any{map[string]any{"tool": "k8s_check_endpoints", "finding": "metrics-svc has 0 ready endpoints"}},
				"next_action": "check deployment",
				"confidence":  "medium",
			}}}},
			{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
				"status":   "findings_only",
				"summary":  "metrics-svc reports 0 ready endpoints; backing workload not inspected",
				"evidence": []any{map[string]any{"tool": "k8s_check_endpoints", "finding": "metrics-svc has 0 ready endpoints"}},
				"hypotheses": []any{map[string]any{
					"claim":      "Optional component disabled or selector mismatch creating a traffic blackhole",
					"confirm_by": "Inspect owning workload via k8s_get_workload_status or helm_get_release",
				}},
				"next_action": "Check owning workload",
				"confidence":  "medium",
			}}}},
		}

		report, err := runLoop(t, turns, reg, buildDeps(), minBudget())
		require.NoError(t, err)
		require.Equal(t, agent.StatusFindingsOnly, report.Status)
		require.Len(t, report.Hypotheses, 1)
	})

	t.Run("accepted_when_workload_status_was_checked", func(t *testing.T) {
		reg := tools.NewRegistry()
		reg.Register(newEchoTool("k8s_check_endpoints"))
		reg.Register(newEchoTool("k8s_get_workload_status"))
		reg.Register(agent.FinalReportTool{})

		turns := []testfakes.OllamaTurn{
			{ToolCalls: []testfakes.OllamaToolCall{
				{Name: "k8s_check_endpoints", Arguments: map[string]any{"namespace": "prod"}},
				{Name: "k8s_get_workload_status", Arguments: map[string]any{"namespace": "prod", "name": "metrics"}},
			}},
			{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
				"status":  "findings_only",
				"summary": "metrics-svc is a traffic blackhole with 0 endpoints while deployment metrics has 2 desired replicas",
				"evidence": []any{
					map[string]any{"tool": "k8s_check_endpoints", "finding": "metrics-svc has 0 ready endpoints"},
					map[string]any{"tool": "k8s_get_workload_status", "finding": "deployment metrics has 2 desired and 0 ready replicas"},
				},
				"next_action": "fix readiness probes on metrics deployment",
				"confidence":  "high",
			}}}},
		}

		report, err := runLoop(t, turns, reg, buildDeps(), minBudget())
		require.NoError(t, err)
		require.Equal(t, agent.StatusFindingsOnly, report.Status)
		require.Contains(t, report.Summary, "traffic blackhole")
	})

	t.Run("accepted_when_failing_workloads_was_checked", func(t *testing.T) {
		reg := tools.NewRegistry()
		reg.Register(newEchoTool("k8s_check_endpoints"))
		reg.Register(newEchoTool("k8s_list_failing_workloads"))
		reg.Register(agent.FinalReportTool{})

		turns := []testfakes.OllamaTurn{
			{ToolCalls: []testfakes.OllamaToolCall{
				{Name: "k8s_check_endpoints", Arguments: map[string]any{"namespace": "prod"}},
				{Name: "k8s_list_failing_workloads", Arguments: map[string]any{"namespace": "prod"}},
			}},
			{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
				"status":  "findings_only",
				"summary": "metrics-svc is a traffic blackhole with 0 endpoints while deployment metrics is degraded",
				"evidence": []any{
					map[string]any{"tool": "k8s_check_endpoints", "finding": "metrics-svc has 0 ready endpoints"},
					map[string]any{"tool": "k8s_list_failing_workloads", "finding": "deployment metrics has 2 desired and 0 ready replicas"},
				},
				"next_action": "fix readiness probes on metrics deployment",
				"confidence":  "high",
			}}}},
		}

		report, err := runLoop(t, turns, reg, buildDeps(), minBudget())
		require.NoError(t, err)
		require.Equal(t, agent.StatusFindingsOnly, report.Status)
		require.Contains(t, report.Summary, "traffic blackhole")
	})

	t.Run("rejected_plural_blackholes_without_workload_or_helm_check", func(t *testing.T) {
		reg := tools.NewRegistry()
		reg.Register(newEchoTool("k8s_check_endpoints"))
		reg.Register(agent.FinalReportTool{})

		turns := []testfakes.OllamaTurn{
			{ToolCalls: []testfakes.OllamaToolCall{
				{Name: "k8s_check_endpoints", Arguments: map[string]any{"namespace": "prod"}},
			}},
			{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
				"status":      "findings_only",
				"summary":     "empty services in prod are traffic blackholes",
				"evidence":    []any{map[string]any{"tool": "k8s_check_endpoints", "finding": "metrics-svc and debug-svc have 0 ready endpoints"}},
				"next_action": "check deployment",
				"confidence":  "medium",
			}}}},
			{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
				"status":   "findings_only",
				"summary":  "metrics-svc and debug-svc report 0 ready endpoints; backing workloads not inspected",
				"evidence": []any{map[string]any{"tool": "k8s_check_endpoints", "finding": "metrics-svc and debug-svc have 0 ready endpoints"}},
				"hypotheses": []any{map[string]any{
					"claim":      "Optional chart components disabled or selector mismatch creating traffic blackholes",
					"confirm_by": "Inspect owning workloads via k8s_get_workload_status or helm_list_releases",
				}},
				"next_action": "Check owning workloads",
				"confidence":  "medium",
			}}}},
		}

		report, err := runLoop(t, turns, reg, buildDeps(), minBudget())
		require.NoError(t, err)
		require.Equal(t, agent.StatusFindingsOnly, report.Status)
		require.Len(t, report.Hypotheses, 1)
	})
}

func TestLoop_RejectsSpeculativeSummaryWithoutHypotheses_ThenAcceptsRetry(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(newEchoTool("k8s_get_pod"))
	reg.Register(agent.FinalReportTool{})

	turns := []testfakes.OllamaTurn{
		{ToolCalls: []testfakes.OllamaToolCall{
			{Name: "k8s_get_pod", Arguments: map[string]any{"name": "api-0"}},
		}},
		// Summary asserts an unconfirmed guess ("likely a version mismatch") without listing hypotheses.
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
			"status":      "findings_only",
			"summary":     "api-0 liveness probes failing; likely a version mismatch with the cluster's Kubernetes version",
			"evidence":    []any{map[string]any{"tool": "k8s_get_pod", "finding": `liveness probe failed: "no such file or directory"`}},
			"next_action": "check chart version",
			"confidence":  "medium",
		}}}},
		// Retry lists the candidate cause in hypotheses with confirm_by.
		{ToolCalls: []testfakes.OllamaToolCall{{Name: "final_report", Arguments: map[string]any{
			"status":   "findings_only",
			"summary":  "api-0 liveness probes failing (unconfirmed: likely a chart/cluster version mismatch)",
			"evidence": []any{map[string]any{"tool": "k8s_get_pod", "finding": `liveness probe failed: "no such file or directory"`}},
			"hypotheses": []any{map[string]any{
				"claim":      "Chart version differs from cluster Kubernetes version",
				"confirm_by": "Inspect helm_get_release appVersion and deployment probe path",
			}},
			"next_action": "Inspect helm release and deployment probe command",
			"confidence":  "medium",
		}}}},
	}

	report, err := runLoop(t, turns, reg, buildDeps(), minBudget())
	require.NoError(t, err)
	require.Equal(t, agent.StatusFindingsOnly, report.Status)
	require.Len(t, report.Hypotheses, 1)
}
