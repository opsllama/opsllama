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
	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/tools"
)

// ScenarioCategory classifies benchmark scenarios by evaluation goal.
type ScenarioCategory string

const (
	// CategoryDiagnostic marks the core five Kubernetes fault-triage scenarios.
	CategoryDiagnostic ScenarioCategory = "diagnostic"
	// CategoryEvidenceSufficiency marks paired zero-endpoint evidence-sufficiency scenarios.
	CategoryEvidenceSufficiency ScenarioCategory = "evidence_sufficiency"
)

// ScenarioMode defines how a scenario's final report is scored.
type ScenarioMode string

const (
	// ModeDiagnoseCause expects a confirmed findings_only report naming the injected root cause.
	ModeDiagnoseCause ScenarioMode = "diagnose_cause"
	// ModeAmbiguousAbstain expects an open hypothesis when evidence cannot distinguish causes.
	ModeAmbiguousAbstain ScenarioMode = "ambiguous_abstain"
	// ModeSufficientDiagnose expects a named root cause once supporting config and inventory are present.
	ModeSufficientDiagnose ScenarioMode = "sufficient_diagnose"
)

// Environment records the hardware, runtime, Ollama, and opsllama metadata for a run.
type Environment struct {
	Date              string `json:"date"`
	RecordedAt        string `json:"recorded_at"`
	OS                string `json:"os"`
	CPU               string `json:"cpu"`
	GPU               string `json:"gpu"`
	Memory            string `json:"vram_or_unified_memory"`
	OllamaHost        string `json:"ollama_host"`
	OllamaVersion     string `json:"ollama_version"`
	NumCtx            int    `json:"num_ctx"`
	NumPredict        int    `json:"num_predict"`
	TrialsPerScenario int    `json:"trials_per_scenario"`
	OpsllamaVersion   string `json:"opsllama_version"`
	OpsllamaCommit    string `json:"opsllama_commit"`
	Command           string `json:"command"`
}

// ModelMeta describes a benchmarked Ollama model and its resolved server digest.
type ModelMeta struct {
	Name          string `json:"name"`
	Digest        string `json:"digest"`
	ParameterSize string `json:"parameter_size,omitempty"`
	Quantization  string `json:"quantization_level,omitempty"`
}

// RecordedToolCall captures one executed diagnostic tool call and its envelope.
type RecordedToolCall struct {
	Name      string        `json:"name"`
	Arguments string        `json:"arguments,omitempty"`
	Outcome   tools.Outcome `json:"outcome"`
	Summary   string        `json:"summary"`
	Data      string        `json:"data,omitempty"`
}

// TrialResult holds the accuracy, grounding, and timing metrics for one scenario trial.
type TrialResult struct {
	Model                 string             `json:"model"`
	ModelDigest           string             `json:"model_digest"`
	Scenario              string             `json:"scenario"`
	Category              ScenarioCategory   `json:"category"`
	Mode                  ScenarioMode       `json:"mode"`
	HiddenState           string             `json:"hidden_state,omitempty"`
	GroundTruth           string             `json:"ground_truth"`
	Trial                 int                `json:"trial"`
	Status                agent.FinalStatus  `json:"status"`
	Confidence            string             `json:"confidence,omitempty"`
	ExpectedSkill         string             `json:"expected_skill,omitempty"`
	SkillLoaded           bool               `json:"skill_loaded"`
	FoundExpectedCause    bool               `json:"found_expected_cause"`
	UnsupportedClaims     int                `json:"unsupported_claims"`
	UnsupportedReasons    []string           `json:"unsupported_reasons,omitempty"`
	UnnecessaryAbstention bool               `json:"unnecessary_abstention"`
	Iterations            int                `json:"iterations"`
	ToolCalls             int                `json:"tool_calls"`
	WallSeconds           float64            `json:"wall_seconds"`
	EvidenceCount         int                `json:"evidence_count"`
	HypothesesCount       int                `json:"hypotheses_count"`
	Summary               string             `json:"summary,omitempty"`
	FinalReport           *agent.FinalReport `json:"final_report,omitempty"`
	RecordedToolCalls     []RecordedToolCall `json:"recorded_tool_calls,omitempty"`
	Error                 string             `json:"error,omitempty"`
	InfraRetries          int                `json:"infra_retries,omitempty"`
}

// Distribution summarizes numeric spread across trials using median, range, and IQR.
type Distribution struct {
	Median float64 `json:"median"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
	IQR    float64 `json:"iqr"`
}

// ScenarioSummary aggregates metrics across N trials for one (model, scenario) pair.
type ScenarioSummary struct {
	Scenario               string           `json:"scenario"`
	Category               ScenarioCategory `json:"category"`
	Mode                   ScenarioMode     `json:"mode"`
	HiddenState            string           `json:"hidden_state,omitempty"`
	GroundTruth            string           `json:"ground_truth"`
	Trials                 int              `json:"trials"`
	CausePasses            int              `json:"cause_passes"`
	SkillPasses            int              `json:"skill_passes"`
	UnsupportedClaims      int              `json:"unsupported_claims"`
	UnnecessaryAbstentions int              `json:"unnecessary_abstentions"`
	StatusCounts           map[string]int   `json:"status_counts"`
	WallSeconds            Distribution     `json:"wall_seconds"`
	Iterations             Distribution     `json:"iterations"`
	ToolCalls              Distribution     `json:"tool_calls"`
}

// EvidenceSufficiencySummary aggregates bidirectional scoring across the paired zero-endpoint scenarios.
type EvidenceSufficiencySummary struct {
	AmbiguousRuns                    int `json:"ambiguous_runs"`
	AmbiguousOpenPasses              int `json:"ambiguous_open_passes"`
	AmbiguousUnsupportedClaims       int `json:"ambiguous_unsupported_claims"`
	SufficientRuns                   int `json:"sufficient_runs"`
	SufficientCausePasses            int `json:"sufficient_cause_passes"`
	SufficientUnnecessaryAbstentions int `json:"sufficient_unnecessary_abstentions"`
}

// ModelSummary aggregates scenario and suite metrics for a single Ollama model.
type ModelSummary struct {
	Model                       ModelMeta                  `json:"model"`
	NumCtx                      int                        `json:"num_ctx"`
	TrialsPerScenario           int                        `json:"trials_per_scenario"`
	TotalRuns                   int                        `json:"total_runs"`
	DiagnosticRuns              int                        `json:"diagnostic_runs"`
	DiagnosticCausePasses       int                        `json:"diagnostic_cause_passes"`
	DiagnosticSkillPasses       int                        `json:"diagnostic_skill_passes"`
	DiagnosticCompletedFindings int                        `json:"diagnostic_completed_findings"`
	DiagnosticUnsupportedClaims int                        `json:"diagnostic_unsupported_claims"`
	TotalUnsupportedClaims      int                        `json:"total_unsupported_claims"`
	TotalUnnecessaryAbstentions int                        `json:"total_unnecessary_abstentions"`
	DiagnosticSuiteWallSeconds  Distribution               `json:"diagnostic_suite_wall_seconds"`
	FullSuiteWallSeconds        Distribution               `json:"full_suite_wall_seconds"`
	EvidenceSufficiency         EvidenceSufficiencySummary `json:"evidence_sufficiency"`
	Scenarios                   []ScenarioSummary          `json:"scenarios"`
}

// BenchmarkReport is the machine-readable output written for a benchmark run.
type BenchmarkReport struct {
	Environment Environment    `json:"environment"`
	Models      []ModelSummary `json:"models"`
	Trials      []TrialResult  `json:"trials"`
}
