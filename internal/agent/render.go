package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Render writes the final report to w in human or JSON format.
func Render(w io.Writer, r FinalReport, jsonMode bool) {
	if jsonMode {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(r)
		return
	}

	statusEmoji := map[FinalStatus]string{
		StatusResolved:           "✅",
		StatusFindingsOnly:       "🔍",
		StatusNoFindings:         "✓",
		StatusInconclusive:       "⚠️",
		StatusBlocked:            "🚫",
		StatusActionNotSupported: "ℹ️",
		StatusBudgetExhausted:    "⏱",
	}
	confidenceEmoji := map[string]string{"high": "●●●", "medium": "●●○", "low": "●○○"}

	emoji := statusEmoji[r.Status]
	if emoji == "" {
		emoji = "•"
	}
	conf := confidenceEmoji[r.Confidence]
	if conf == "" {
		conf = r.Confidence
	}

	sep := strings.Repeat("─", 60)
	fmt.Fprintf(w, "\n%s\n", sep)
	fmt.Fprintf(w, "  %s  SRE Agent Report\n", emoji)
	fmt.Fprintf(w, "%s\n\n", sep)

	fmt.Fprintf(w, "  Status:     %s\n", r.Status)
	fmt.Fprintf(w, "  Confidence: %s\n\n", conf)

	fmt.Fprintf(w, "  Summary\n  %s\n  %s\n\n", strings.Repeat("·", 40), wrap(r.Summary, 56, "  "))

	if len(r.Evidence) > 0 {
		fmt.Fprintf(w, "  Evidence\n  %s\n", strings.Repeat("·", 40))
		for _, e := range r.Evidence {
			fmt.Fprintf(w, "  [%s]\n    %s\n\n", e.Tool, wrap(e.Finding, 54, "    "))
		}
	}

	if len(r.ActionsTaken) > 0 {
		fmt.Fprintf(w, "  Actions taken\n  %s\n", strings.Repeat("·", 40))
		for _, a := range r.ActionsTaken {
			fmt.Fprintf(w, "  • %s\n", a)
		}
		fmt.Fprintln(w)
	}

	if r.Limitations != "" {
		fmt.Fprintf(w, "  Limitations\n  %s\n  %s\n\n", strings.Repeat("·", 40), wrap(r.Limitations, 56, "  "))
	}

	fmt.Fprintf(w, "  Recommended next action\n  %s\n  %s\n", strings.Repeat("·", 40), wrap(r.NextAction, 56, "  "))
	fmt.Fprintf(w, "\n%s\n", sep)
}

func wrap(s string, width int, indent string) string {
	if len(s) <= width {
		return s
	}
	words := strings.Fields(s)
	var sb strings.Builder
	col := 0
	for i, w := range words {
		if col+len(w)+1 > width && col > 0 {
			sb.WriteString("\n" + indent)
			col = 0
		} else if i > 0 {
			sb.WriteByte(' ')
			col++
		}
		sb.WriteString(w)
		col += len(w)
	}
	return sb.String()
}
