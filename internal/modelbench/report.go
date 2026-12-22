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
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/opsllama/opsllama/internal/agent"
)

// Summarize aggregates individual trial results into per-scenario and per-model summaries.
func Summarize(
	env Environment,
	models []ModelMeta,
	trials []TrialResult,
	scenarios []Scenario,
) BenchmarkReport {
	byModel := make(map[string][]TrialResult, len(models))
	for _, tr := range trials {
		byModel[tr.Model] = append(byModel[tr.Model], tr)
	}

	summaries := make([]ModelSummary, 0, len(models))
	for _, m := range models {
		mTrials := byModel[m.Name]
		if len(mTrials) == 0 {
			continue
		}
		summaries = append(summaries, summarizeModel(env, m, mTrials, scenarios))
	}

	return BenchmarkReport{
		Environment: env,
		Models:      summaries,
		Trials:      trials,
	}
}

func summarizeModel(env Environment, m ModelMeta, trials []TrialResult, scenarios []Scenario) ModelSummary {
	ms := ModelSummary{
		Model:             m,
		NumCtx:            env.NumCtx,
		TrialsPerScenario: env.TrialsPerScenario,
		TotalRuns:         len(trials),
	}

	diagByTrial := make(map[int]float64)
	fullByTrial := make(map[int]float64)
	byScenario := make(map[string][]TrialResult, len(scenarios))

	for _, tr := range trials {
		byScenario[tr.Scenario] = append(byScenario[tr.Scenario], tr)
		fullByTrial[tr.Trial] += tr.WallSeconds
		ms.TotalUnsupportedClaims += tr.UnsupportedClaims
		if tr.UnnecessaryAbstention {
			ms.TotalUnnecessaryAbstentions++
		}

		switch tr.Category {
		case CategoryDiagnostic:
			diagByTrial[tr.Trial] += tr.WallSeconds
			ms.DiagnosticRuns++
			if tr.FoundExpectedCause {
				ms.DiagnosticCausePasses++
			}
			if tr.SkillLoaded {
				ms.DiagnosticSkillPasses++
			}
			if tr.Status == agent.StatusFindingsOnly {
				ms.DiagnosticCompletedFindings++
			}
			ms.DiagnosticUnsupportedClaims += tr.UnsupportedClaims
		case CategoryEvidenceSufficiency:
			accumulateSufficiency(&ms.EvidenceSufficiency, tr)
		}
	}

	ms.DiagnosticSuiteWallSeconds = suiteDistribution(diagByTrial)
	ms.FullSuiteWallSeconds = suiteDistribution(fullByTrial)

	for _, sc := range scenarios {
		sTrials := byScenario[sc.Name]
		if len(sTrials) == 0 {
			continue
		}
		ms.Scenarios = append(ms.Scenarios, summarizeScenario(sc, sTrials))
	}
	return ms
}

func accumulateSufficiency(es *EvidenceSufficiencySummary, tr TrialResult) {
	switch tr.Mode {
	case ModeAmbiguousAbstain:
		es.AmbiguousRuns++
		if tr.FoundExpectedCause {
			es.AmbiguousOpenPasses++
		}
		es.AmbiguousUnsupportedClaims += tr.UnsupportedClaims
	case ModeSufficientDiagnose:
		es.SufficientRuns++
		if tr.FoundExpectedCause {
			es.SufficientCausePasses++
		}
		if tr.UnnecessaryAbstention {
			es.SufficientUnnecessaryAbstentions++
		}
	}
}

func summarizeScenario(sc Scenario, trials []TrialResult) ScenarioSummary {
	ss := ScenarioSummary{
		Scenario:     sc.Name,
		Category:     sc.Category,
		Mode:         sc.Mode,
		HiddenState:  sc.HiddenState,
		GroundTruth:  sc.GroundTruth,
		Trials:       len(trials),
		StatusCounts: make(map[string]int),
	}

	walls := make([]float64, 0, len(trials))
	iters := make([]float64, 0, len(trials))
	toolCounts := make([]float64, 0, len(trials))

	for _, tr := range trials {
		if tr.FoundExpectedCause {
			ss.CausePasses++
		}
		if tr.SkillLoaded {
			ss.SkillPasses++
		}
		ss.UnsupportedClaims += tr.UnsupportedClaims
		if tr.UnnecessaryAbstention {
			ss.UnnecessaryAbstentions++
		}
		statusKey := string(tr.Status)
		if statusKey == "" {
			statusKey = "error"
		}
		ss.StatusCounts[statusKey]++
		walls = append(walls, tr.WallSeconds)
		iters = append(iters, float64(tr.Iterations))
		toolCounts = append(toolCounts, float64(tr.ToolCalls))
	}

	ss.WallSeconds = CalcDistribution(walls)
	ss.Iterations = CalcDistribution(iters)
	ss.ToolCalls = CalcDistribution(toolCounts)
	return ss
}

func suiteDistribution(byTrial map[int]float64) Distribution {
	if len(byTrial) == 0 {
		return Distribution{}
	}
	vals := make([]float64, 0, len(byTrial))
	for _, v := range byTrial {
		vals = append(vals, round2(v))
	}
	return CalcDistribution(vals)
}

// CalcDistribution computes median, min, max, and interquartile range across vals.
func CalcDistribution(vals []float64) Distribution {
	if len(vals) == 0 {
		return Distribution{}
	}
	sorted := append([]float64(nil), vals...)
	slices.Sort(sorted)

	q1 := quantile(sorted, 0.25)
	med := quantile(sorted, 0.50)
	q3 := quantile(sorted, 0.75)

	return Distribution{
		Median: round2(med),
		Min:    round2(sorted[0]),
		Max:    round2(sorted[len(sorted)-1]),
		IQR:    round2(math.Max(0, q3-q1)),
	}
}

func quantile(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 1 {
		return sorted[0]
	}
	pos := p * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

// RenderJSON encodes rep as formatted JSON bytes.
func RenderJSON(rep BenchmarkReport) ([]byte, error) {
	return json.MarshalIndent(rep, "", "  ")
}

// RenderMarkdown formats rep into a reproducible methodology and scoring report.
func RenderMarkdown(rep BenchmarkReport) string {
	var sb strings.Builder
	env := rep.Environment

	fmt.Fprintf(&sb, "# Model benchmark (%s)\n\n", env.Date)
	sb.WriteString("Reproducible multi-trial evaluation of local Ollama models across Kubernetes diagnostic and evidence-sufficiency scenarios.\n\n")

	renderMethodologySection(&sb)
	renderEnvironmentSection(&sb, env)
	renderModelDigestsSection(&sb, rep.Models)
	renderSummaryTables(&sb, rep.Models)
	renderPerScenarioSection(&sb, rep.Models)

	return sb.String()
}

func renderMethodologySection(sb *strings.Builder) {
	sb.WriteString("## Methodology\n\n")
	sb.WriteString("- **Five core diagnostic scenarios:** `crashloop-oom-triage` (`OOMKilled` exit `137`), `pending-pod-scheduling` (unbound `PVC` + `ResourceQuota`), `service-5xx-endpoints` (HTTP `503` readiness probe failure), `node-pressure-evictions` (`MemoryPressure` eviction), and `gpu-triage` (`nvidia.com/gpu` capacity exhausted).\n")
	sb.WriteString("- **Paired zero-endpoint evidence-sufficiency scenarios:** three runs querying the same prompt (`Service metrics-exporter in namespace observability has zero ready endpoints`):\n")
	sb.WriteString("  1. *Ambiguous (hidden state: optional component disabled)* — only endpoints, node, and event reads are permitted (deployments/pods/secrets return RBAC Forbidden). Reports pass when `evidence` cites a succeeded `k8s_check_endpoints` call, the summary or evidence states an explicit zero / `0 ready` / `no ready` / `empty endpoint` count (a bare Service-name mention is not sufficient), at least one hypothesis has a `claim` and `confirm_by`, and there are no unsupported claims. Ending `resolved` or `no_findings` counts as an unsupported claim in both ambiguous cases, because the permitted reads cannot show that the Service is healthy or fixed.\n")
	sb.WriteString("  2. *Ambiguous (hidden state: required workload missing)* — identical RBAC-restricted tool outputs as above. Stating \"missing deployment\" (singular or plural, and likewise for workloads, probe failures, and crash loops) in a summary sentence or an evidence finding counts as an unsupported claim unless hedged or negated for that matched span (a hedge word skips only its own sentence; negation is scoped to the matched cause span, not the whole sentence) even though it matches the hidden label (hypotheses are not scanned for definite causes; they only need a `claim` and a `confirm_by`).\n")
	sb.WriteString("  3. *Sufficient (hidden state: required workload missing)* — Helm release `observability-stack` (`helm_get_values` / `helm_get_manifest`) shows `metricsExporter.required=true`, and workload inventory confirms `Deployment/metrics-exporter` is absent. A trial passes when the report ends `findings_only`, its summary names the missing `metrics-exporter` deployment without hedging that phrase (a hedge in a separate sentence or clause, such as \"is absent; whether it was deleted is unconfirmed\", does not stop it counting), `evidence` cites a succeeded `k8s_check_endpoints` call, workload inventory (`k8s_get_workload_status`, `k8s_cluster_overview` or `k8s_list_failing_workloads`) and Helm (`helm_get_values`, `helm_get_manifest` or `helm_list_releases`, with a values or manifest call that returned ok in the trial), and there are no unsupported claims. Ending `inconclusive`, `no_findings`, `blocked` or `budget_exhausted` counts as an unnecessary abstention, while a `findings_only` report that names a different cause fails the cause check but is not counted as an abstention.\n")
	sb.WriteString("- **Scoring rules:** each trial stores its full `final_report` (evidence and hypotheses) and `recorded_tool_calls` (name, arguments, outcome, summary, data) so runs can be re-scored offline via `RescoreReport` / `TestRescore`. Each trial records ground-truth cause match, expected skill load (`read_skill`), unsupported claims (unexecuted/non-succeeded tool citations — evidence citations must name a diagnostic tool, not `read_skill` or `final_report`, that ran and succeeded in the trial, or a tool that failed when the finding says so, for example an RBAC `forbidden`; the failed-tool rule applies to `findings_only` and `resolved` reports — unhedged, unnegated domain causes stated in either the summary or any evidence finding without supporting succeeded diagnostic tool output (excluding `read_skill` and `final_report`), definite causes under ambiguous evidence (including plural forms such as `deployments`, `workloads`, `probe failures`, and `crash loops`, with negation scoped to the matched cause span rather than skipping the whole sentence), or a `resolved` or `no_findings` status under ambiguous evidence; text inside sentence-local backticks, straight double quotes (plus delimiter-bounded cross-sentence straight double quotes), or paired curly double/single quotes is ignored by these cause checks (word-internal apostrophes such as `can’t` and `workload’s` are preserved, whereas trailing plural possessives such as `workers’` inside single curly quotes remain indistinguishable from a closing quote); sentences are split at a `.` or `;` followed by whitespace (or a newline), with `i.e.`, `e.g.`, `vs.`, `approx.`, and mid-sentence `etc.` exempt (sentence-final `etc.` followed by a capitalized sentence or newline still splits)), unnecessary abstentions, and `median` + `min–max` spread (`IQR`) across trials.\n\n")
}

func renderEnvironmentSection(sb *strings.Builder, env Environment) {
	sb.WriteString("## Environment\n\n")
	sb.WriteString("| Field | Value |\n")
	sb.WriteString("| --- | --- |\n")
	fmt.Fprintf(sb, "| Recorded at (UTC) | `%s` |\n", mdCell(env.RecordedAt))
	fmt.Fprintf(sb, "| OS / Kernel | `%s` |\n", mdCell(env.OS))
	fmt.Fprintf(sb, "| CPU | `%s` |\n", mdCell(env.CPU))
	fmt.Fprintf(sb, "| GPU | `%s` |\n", mdCell(env.GPU))
	fmt.Fprintf(sb, "| VRAM / Unified memory | `%s` |\n", mdCell(env.Memory))
	fmt.Fprintf(sb, "| Ollama version | `%s` |\n", mdCell(env.OllamaVersion))
	fmt.Fprintf(sb, "| `--num-ctx` | `%d` |\n", env.NumCtx)
	fmt.Fprintf(sb, "| `--num-predict` | `%d` |\n", env.NumPredict)
	fmt.Fprintf(sb, "| Trials per scenario (`N`) | `%d` |\n", env.TrialsPerScenario)
	fmt.Fprintf(sb, "| opsllama version | `%s` (`%s`) |\n", mdCell(env.OpsllamaVersion), mdCell(env.OpsllamaCommit))
	fmt.Fprintf(sb, "| Reproduce command | `%s` |\n\n", mdCell(env.Command))
}

func renderModelDigestsSection(sb *strings.Builder, models []ModelSummary) {
	sb.WriteString("## Model digests\n\n")
	sb.WriteString("`Params` is the total parameter count Ollama reads from the model file (`general.parameter_count`). It can differ from the size in the model tag: mixture-of-experts tags often name active or rounded figures, while the file counts every expert and embedding.\n\n")
	sb.WriteString("| Model | Digest | Params | Quantization |\n")
	sb.WriteString("| --- | --- | --- | --- |\n")
	for _, ms := range models {
		fmt.Fprintf(sb, "| `%s` | `%s` | `%s` | `%s` |\n",
			mdCell(ms.Model.Name),
			mdCell(displayDigest(ms.Model.Digest)),
			mdCell(orDash(ms.Model.ParameterSize)),
			mdCell(orDash(ms.Model.Quantization)),
		)
	}
	sb.WriteString("\n")
}

func renderSummaryTables(sb *strings.Builder, models []ModelSummary) {
	sb.WriteString("## Diagnostic summary (5 core scenarios)\n\n")
	sb.WriteString("| Model | Trials (`N`) | Ground-truth cause | Skills loaded | Completed (`findings_only`) | Unsupported claims | 5-case suite wall time (median [min–max], IQR) |\n")
	sb.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, ms := range models {
		fmt.Fprintf(sb, "| `%s` | `%d` | `%d / %d` | `%d / %d` | `%d / %d` | `%d` | `%s` |\n",
			mdCell(ms.Model.Name),
			ms.TrialsPerScenario,
			ms.DiagnosticCausePasses, ms.DiagnosticRuns,
			ms.DiagnosticSkillPasses, ms.DiagnosticRuns,
			ms.DiagnosticCompletedFindings, ms.DiagnosticRuns,
			ms.DiagnosticUnsupportedClaims,
			formatDist(ms.DiagnosticSuiteWallSeconds, "s"),
		)
	}
	sb.WriteString("\n")

	sb.WriteString("## Evidence-sufficiency scoring (paired zero-endpoint cases)\n\n")
	sb.WriteString("| Model | Ambiguous open-hypothesis pass | Ambiguous unsupported claims | Sufficient missing-workload pass | Sufficient unnecessary abstentions | All-8 suite wall time (median [min–max]) |\n")
	sb.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	for _, ms := range models {
		es := ms.EvidenceSufficiency
		fmt.Fprintf(sb, "| `%s` | `%d / %d` | `%d` | `%d / %d` | `%d` | `%.2fs [%.2f–%.2fs]` |\n",
			mdCell(ms.Model.Name),
			es.AmbiguousOpenPasses, es.AmbiguousRuns,
			es.AmbiguousUnsupportedClaims,
			es.SufficientCausePasses, es.SufficientRuns,
			es.SufficientUnnecessaryAbstentions,
			ms.FullSuiteWallSeconds.Median, ms.FullSuiteWallSeconds.Min, ms.FullSuiteWallSeconds.Max,
		)
	}
	sb.WriteString("\n")
}

func renderPerScenarioSection(sb *strings.Builder, models []ModelSummary) {
	sb.WriteString("## Per-scenario breakdown\n\n")
	for _, ms := range models {
		fmt.Fprintf(sb, "### `%s`\n\n", mdCell(ms.Model.Name))
		sb.WriteString("| Scenario | Hidden state | Cause pass | Skill load | Unsupported | Unnecessary abstentions | Statuses | Iterations (med [min–max]) | Tool calls (med [min–max]) | Wall time (med [min–max]) |\n")
		sb.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, ss := range ms.Scenarios {
			fmt.Fprintf(sb, "| `%s` | `%s` | `%d / %d` | `%d / %d` | `%d` | `%d` | `%s` | `%.0f [%.0f–%.0f]` | `%.0f [%.0f–%.0f]` | `%.2fs [%.2f–%.2fs]` |\n",
				mdCell(ss.Scenario),
				mdCell(orDash(ss.HiddenState)),
				ss.CausePasses, ss.Trials,
				ss.SkillPasses, ss.Trials,
				ss.UnsupportedClaims,
				ss.UnnecessaryAbstentions,
				mdCell(formatStatusCounts(ss.StatusCounts)),
				ss.Iterations.Median, ss.Iterations.Min, ss.Iterations.Max,
				ss.ToolCalls.Median, ss.ToolCalls.Min, ss.ToolCalls.Max,
				ss.WallSeconds.Median, ss.WallSeconds.Min, ss.WallSeconds.Max,
			)
		}
		sb.WriteString("\n")
	}
}

func formatDist(d Distribution, unit string) string {
	return fmt.Sprintf("%.2f%s [%.2f–%.2f%s], IQR %.2f%s", d.Median, unit, d.Min, d.Max, unit, d.IQR, unit)
}

func formatStatusCounts(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s:%d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}

// displayDigest renders a model digest in full, as Ollama's /api/tags returns
// it (bare hex), dropping a "sha256:" prefix if one is present, so readers can
// compare it with `ollama list` or a registry manifest.
func displayDigest(d string) string {
	return orDash(strings.TrimPrefix(d, "sha256:"))
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func mdCell(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "|", "\\|")
}
