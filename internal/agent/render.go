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
	"math"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

const (
	defaultTermWidth = 80
	minTermWidth     = 40
	maxTermWidth     = 120
	defaultSepWidth  = 60
	defaultSubSep    = 40
)

var (
	mdHeadingRe    = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.*?)(?:[ \t]+#+)?[ \t]*$`)
	mdBoldRe       = regexp.MustCompile(`\*\*([^\s*](?:[^*\n]*[^\s*])?)\*\*`)
	mdInlineCodeRe = regexp.MustCompile("`[^`\n]*`")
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
// When w is a terminal, text output wraps to the detected terminal width
// (clamped to readable bounds); when w is redirected or piped, text output is
// left unwrapped.
func Render(w io.Writer, r FinalReport, jsonMode bool) error {
	width := 0
	if !jsonMode {
		width = detectTerminalWidth(w, term.IsTerminal, term.GetSize)
	}
	return renderWithWidth(w, r, jsonMode, width)
}

func detectTerminalWidth(
	w io.Writer,
	isTerminal func(int) bool,
	getSize func(int) (int, int, error),
) int {
	f, ok := w.(*os.File)
	if !ok {
		return 0
	}
	fd := f.Fd()
	if fd > math.MaxInt || !isTerminal(int(fd)) {
		return 0
	}
	width, _, err := getSize(int(fd))
	if err != nil || width <= 0 {
		return defaultTermWidth
	}
	return width
}

func clampTermWidth(width int) int {
	if width < minTermWidth {
		return minTermWidth
	}
	if width > maxTermWidth {
		return maxTermWidth
	}
	return width
}

func renderWithWidth(w io.Writer, r FinalReport, jsonMode bool, termWidth int) error {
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

	sepWidth := defaultSepWidth
	subSepWidth := defaultSubSep
	bodyWidth := 0
	evidenceWidth := 0
	confirmWidth := 0
	if termWidth > 0 {
		tw := clampTermWidth(termWidth)
		sepWidth = tw
		subSepWidth = min(defaultSubSep, tw-4)
		bodyWidth = tw - 4
		evidenceWidth = bodyWidth - 2
		confirmWidth = bodyWidth - 12
	}

	sep := strings.Repeat("─", sepWidth)
	subSep := strings.Repeat("·", subSepWidth)
	ew := &errWriter{w: w}
	ew.printf("\n%s\n", sep)
	ew.printf("  %s  SRE Agent Report\n", emoji)
	ew.printf("%s\n\n", sep)

	ew.printf("  Status:     %s\n", r.Status)
	ew.printf("  Confidence: %s\n\n", conf)

	summary := normalizePlainText(r.Summary)
	ew.printf("  Summary\n  %s\n  %s\n\n", subSep, wrap(summary, bodyWidth, "  "))

	if len(r.Evidence) > 0 {
		ew.printf("  Observed findings\n  %s\n", subSep)
		for _, e := range r.Evidence {
			ew.printf("  [%s]\n    %s\n\n", e.Tool, wrap(e.Finding, evidenceWidth, "    "))
		}
	}

	if len(r.Hypotheses) > 0 {
		ew.printf("  Hypotheses (unconfirmed)\n  %s\n", subSep)
		for _, h := range r.Hypotheses {
			ew.printf("  • %s\n    Confirm by: %s\n\n", wrap(h.Claim, evidenceWidth, "    "), wrap(h.ConfirmBy, confirmWidth, "    "))
		}
	}

	if len(r.ActionsTaken) > 0 {
		ew.printf("  Actions taken\n  %s\n", subSep)
		for _, a := range r.ActionsTaken {
			ew.printf("  • %s\n", wrap(a, evidenceWidth, "    "))
		}
		ew.println()
	}

	if r.Limitations != "" {
		ew.printf("  Limitations\n  %s\n  %s\n\n", subSep, wrap(r.Limitations, bodyWidth, "  "))
	}

	ew.printf("  Recommended next action\n  %s\n  %s\n", subSep, wrap(r.NextAction, bodyWidth, "  "))
	ew.printf("\n%s\n", sep)
	return ew.err
}

// normalizePlainText strips common Markdown heading and bold markers so the
// plain-text Summary matches other report fields without altering identifiers,
// paths, inline code spans, globs, or bullets.
func normalizePlainText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if m := mdHeadingRe.FindStringSubmatch(line); m != nil {
			line = strings.TrimSpace(m[1])
		}
		lines[i] = stripBoldOutsideCode(line)
	}
	return strings.Join(lines, "\n")
}

func stripBoldOutsideCode(line string) string {
	if !strings.Contains(line, "**") {
		return line
	}
	if !strings.Contains(line, "`") {
		return mdBoldRe.ReplaceAllString(line, "$1")
	}
	locs := mdInlineCodeRe.FindAllStringIndex(line, -1)
	if len(locs) == 0 {
		return mdBoldRe.ReplaceAllString(line, "$1")
	}
	var sb strings.Builder
	pos := 0
	for _, loc := range locs {
		sb.WriteString(mdBoldRe.ReplaceAllString(line[pos:loc[0]], "$1"))
		sb.WriteString(line[loc[0]:loc[1]])
		pos = loc[1]
	}
	sb.WriteString(mdBoldRe.ReplaceAllString(line[pos:], "$1"))
	return sb.String()
}

func wrap(s string, width int, indent string) string {
	lines := strings.Split(s, "\n")
	if width <= 0 {
		return indentContinuation(lines, indent)
	}

	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, wrapLine(line, width)...)
	}
	return indentContinuation(out, indent)
}

func indentContinuation(lines []string, indent string) string {
	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			lines[i] = indent + lines[i]
		}
	}
	return strings.Join(lines, "\n")
}

func wrapLine(s string, width int) []string {
	if utf8.RuneCountInString(s) <= width {
		return []string{s}
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	var sb strings.Builder
	col := 0
	for i, w := range words {
		wlen := utf8.RuneCountInString(w)
		if col+wlen+1 > width && col > 0 {
			lines = append(lines, sb.String())
			sb.Reset()
			col = 0
		} else if i > 0 {
			sb.WriteByte(' ')
			col++
		}
		sb.WriteString(w)
		col += wlen
	}
	lines = append(lines, sb.String())
	return lines
}
