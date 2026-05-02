package agent

import "encoding/json"

// FinalStatus is the terminal state reported by the agent.
type FinalStatus string

const (
	StatusResolved           FinalStatus = "resolved"
	StatusFindingsOnly       FinalStatus = "findings_only"
	StatusNoFindings         FinalStatus = "no_findings"
	StatusInconclusive       FinalStatus = "inconclusive"
	StatusBlocked            FinalStatus = "blocked"
	StatusActionNotSupported FinalStatus = "action_not_supported"
	StatusBudgetExhausted    FinalStatus = "budget_exhausted"
)

// Scope describes what was inspected during the run.
type Scope struct {
	Cluster          string `json:"cluster"`
	Region           string `json:"region"`
	Namespace        string `json:"namespace"`
	Workload         string `json:"workload,omitempty"`
	Pod              string `json:"pod,omitempty"`
	TimeWindow       string `json:"time_window,omitempty"`
	MetricsAvailable bool   `json:"metrics_available"`
	LogsAvailable    bool   `json:"logs_available"`
}

// FinalReport is the structured output produced at the end of every run.
// It is produced by the model calling the special "final_report" tool.
type FinalReport struct {
	Status       FinalStatus    `json:"status"`
	Scope        Scope          `json:"scope"`
	Summary      string         `json:"summary"`
	Evidence     []EvidenceItem `json:"evidence"`
	ActionsTaken []string       `json:"actions_taken"`
	Limitations  string         `json:"limitations,omitempty"`
	NextAction   string         `json:"next_action"`
	Confidence   string         `json:"confidence"` // "high" | "medium" | "low"
}

// EvidenceItem is a single tool-backed observation.
type EvidenceItem struct {
	Tool    string `json:"tool"`
	Finding string `json:"finding"`
}

// isValidStatus returns true for recognized terminal statuses.
func isValidStatus(s FinalStatus) bool {
	switch s {
	case StatusResolved, StatusFindingsOnly, StatusNoFindings,
		StatusInconclusive, StatusBlocked, StatusActionNotSupported,
		StatusBudgetExhausted:
		return true
	}
	return false
}

// validateFinalReport deserialises and validates a raw JSON final_report.
func validateFinalReport(raw json.RawMessage) (FinalReport, error) {
	var r FinalReport
	if err := json.Unmarshal(raw, &r); err != nil {
		return FinalReport{}, err
	}
	if !isValidStatus(r.Status) {
		return FinalReport{}, &validationError{msg: "unknown status: " + string(r.Status)}
	}
	if r.Summary == "" {
		return FinalReport{}, &validationError{msg: "summary is required"}
	}
	if r.NextAction == "" {
		return FinalReport{}, &validationError{msg: "next_action is required"}
	}
	if r.Confidence != "high" && r.Confidence != "medium" && r.Confidence != "low" {
		return FinalReport{}, &validationError{msg: "confidence must be high, medium, or low"}
	}
	return r, nil
}

type validationError struct{ msg string }

func (e *validationError) Error() string { return "final_report validation: " + e.msg }

// forceReport builds an internally generated report for harness-forced close.
func forceReport(status FinalStatus, reason string, scope Scope) FinalReport {
	return FinalReport{
		Status:     status,
		Scope:      scope,
		Summary:    reason,
		NextAction: "Review agent logs and re-run with a narrower scope or additional flags.",
		Confidence: "low",
	}
}
