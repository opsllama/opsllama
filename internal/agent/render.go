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
	mdHeadingRe = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.*?)(?:[ \t]+#+)?[ \t]*$`)
	mdFenceRe   = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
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
// plain-text Summary matches other report fields without altering fenced code
// blocks, identifiers, paths, inline code spans, globs, or bullets. Bold pairs
// are matched across contiguous non-blank paragraph lines (matching CommonMark
// soft breaks) without crossing blank lines, headings, or fenced code blocks.
func normalizePlainText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	var out []string
	var para []string
	flushPara := func() {
		if len(para) == 0 {
			return
		}
		out = append(out, stripBoldOutsideCode(strings.Join(para, "\n")))
		para = para[:0]
	}
	var fenceChar byte
	var fenceLen int
	for _, line := range lines {
		if fenceChar != 0 {
			if isClosingFence(line, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
			}
			out = append(out, line)
			continue
		}
		if ch, n := openingFence(line); ch != 0 {
			flushPara()
			fenceChar = ch
			fenceLen = n
			out = append(out, line)
			continue
		}
		if strings.TrimSpace(line) == "" {
			flushPara()
			out = append(out, line)
			continue
		}
		if m := mdHeadingRe.FindStringSubmatch(line); m != nil {
			flushPara()
			out = append(out, stripBoldOutsideCode(strings.TrimSpace(m[1])))
			continue
		}
		para = append(para, line)
	}
	flushPara()
	return strings.Join(out, "\n")
}

func openingFence(line string) (byte, int) {
	m := mdFenceRe.FindStringSubmatch(line)
	if m == nil {
		return 0, 0
	}
	marker := m[1]
	if marker[0] == '`' && strings.ContainsRune(line[len(m[0]):], '`') {
		return 0, 0
	}
	return marker[0], len(marker)
}

func isClosingFence(line string, ch byte, minLen int) bool {
	m := mdFenceRe.FindStringSubmatch(line)
	if m == nil || m[1][0] != ch || len(m[1]) < minLen {
		return false
	}
	return strings.TrimSpace(line[len(m[0]):]) == ""
}

func stripBoldOutsideCode(line string) string {
	if !strings.Contains(line, "**") {
		return line
	}
	runs := indexBacktickRuns(line)
	var drop []int
	openIdx := -1
	for i := 0; i < len(line); {
		if line[i] == '`' {
			end := i
			for end < len(line) && line[end] == '`' {
				end++
			}
			if closeEnd := nextClosingBacktickRun(runs, end-i, end); closeEnd > 0 {
				i = closeEnd
			} else {
				i = end
			}
			continue
		}
		if line[i] == '*' && i+1 < len(line) && line[i+1] == '*' {
			if openIdx >= 0 && i > openIdx+2 && !isSpaceByte(line[i-1]) {
				drop = append(drop, openIdx, i)
				openIdx = -1
				i += 2
				continue
			}
			if i+2 < len(line) && !isSpaceByte(line[i+2]) {
				openIdx = i
			}
			i += 2
			continue
		}
		i++
	}
	if len(drop) == 0 {
		return line
	}
	var sb strings.Builder
	pos := 0
	for _, idx := range drop {
		sb.WriteString(line[pos:idx])
		pos = idx + 2
	}
	sb.WriteString(line[pos:])
	return sb.String()
}

// indexBacktickRuns maps each backtick run length to its ordered start offsets
// in s so code-span matching runs in O(n) total time even with unmatched runs.
func indexBacktickRuns(s string) map[int][]int {
	var runs map[int][]int
	for i := 0; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		end := i
		for end < len(s) && s[end] == '`' {
			end++
		}
		if runs == nil {
			runs = make(map[int][]int)
		}
		runs[end-i] = append(runs[end-i], i)
		i = end
	}
	return runs
}

func nextClosingBacktickRun(runs map[int][]int, tickLen, after int) int {
	list := runs[tickLen]
	for len(list) > 0 && list[0] < after {
		list = list[1:]
	}
	runs[tickLen] = list
	if len(list) == 0 {
		return 0
	}
	return list[0] + tickLen
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n'
}

func wrap(s string, width int, indent string) string {
	lines := strings.Split(s, "\n")
	if width <= 0 {
		return indentContinuation(lines, indent)
	}

	out := make([]string, 0, len(lines))
	var fenceChar byte
	var fenceLen int
	for _, line := range lines {
		if fenceChar != 0 {
			if isClosingFence(line, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
			}
			out = append(out, line)
			continue
		}
		if ch, n := openingFence(line); ch != 0 {
			fenceChar = ch
			fenceLen = n
			out = append(out, line)
			continue
		}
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
