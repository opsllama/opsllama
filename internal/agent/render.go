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
	"fmt"
	"io"
	"strings"
)

// errWriter wraps an io.Writer and accumulates the first write error,
// allowing callers to defer error checking until after a sequence of writes.
type errWriter struct {
	w   io.Writer
	err error
}

func (ew *errWriter) printf(format string, args ...any) {
	if ew.err == nil {
		_, ew.err = fmt.Fprintf(ew.w, format, args...)
	}
}

func (ew *errWriter) println(args ...any) {
	if ew.err == nil {
		_, ew.err = fmt.Fprintln(ew.w, args...)
	}
}

// normalizeFinding canonicalizes a finding for duplicate comparison: outside
// whitespace is trimmed, runs of internal whitespace collapse to one space and
// casing is ignored. The original text is never modified in the report.
func normalizeFinding(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// dedupeEvidence drops repeated observations while keeping the first entry of
// each group. A cache hit replays the same tool call and result, so repeating
// it in the report only makes the report longer. Entries are identified by the
// tool name and the normalized finding; different findings from the same tool
// are separate observations and are all kept.
func dedupeEvidence(evidence []EvidenceItem) []EvidenceItem {
	if len(evidence) < 2 {
		return evidence
	}
	seen := make(map[string]struct{}, len(evidence))
	out := make([]EvidenceItem, 0, len(evidence))
	for _, e := range evidence {
		key := e.Tool + "\x00" + normalizeFinding(e.Finding)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, e)
	}
	return out
}

// Render writes the final report to w in human or JSON format.
func Render(w io.Writer, r FinalReport, jsonMode bool) error {
	r.Evidence = dedupeEvidence(r.Evidence)
	if jsonMode {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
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
	ew := &errWriter{w: w}
	ew.printf("\n%s\n", sep)
	ew.printf("  %s  SRE Agent Report\n", emoji)
	ew.printf("%s\n\n", sep)

	ew.printf("  Status:     %s\n", r.Status)
	ew.printf("  Confidence: %s\n\n", conf)

	ew.printf("  Summary\n  %s\n  %s\n\n", strings.Repeat("·", 40), wrap(r.Summary, 56, "  "))

	if len(r.Evidence) > 0 {
		ew.printf("  Observed findings\n  %s\n", strings.Repeat("·", 40))
		for _, e := range r.Evidence {
			ew.printf("  [%s]\n    %s\n\n", e.Tool, wrap(e.Finding, 54, "    "))
		}
	}

	if len(r.Hypotheses) > 0 {
		ew.printf("  Hypotheses (unconfirmed)\n  %s\n", strings.Repeat("·", 40))
		for _, h := range r.Hypotheses {
			ew.printf("  • %s\n    Confirm by: %s\n\n", wrap(h.Claim, 54, "    "), wrap(h.ConfirmBy, 44, "    "))
		}
	}

	if len(r.ActionsTaken) > 0 {
		ew.printf("  Actions taken\n  %s\n", strings.Repeat("·", 40))
		for _, a := range r.ActionsTaken {
			ew.printf("  • %s\n", a)
		}
		ew.println()
	}

	if r.Limitations != "" {
		ew.printf("  Limitations\n  %s\n  %s\n\n", strings.Repeat("·", 40), wrap(r.Limitations, 56, "  "))
	}

	ew.printf("  Recommended next action\n  %s\n  %s\n", strings.Repeat("·", 40), wrap(r.NextAction, 56, "  "))
	ew.printf("\n%s\n", sep)
	return ew.err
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
