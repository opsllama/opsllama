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
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/tools"
)

var (
	inlineQuotedSpanRe = regexp.MustCompile("`[^`]*`|\"[^\"]*\"")
	crossSentDoubleRe  = regexp.MustCompile(`(^|[\s(\[{:;—–,])"([^"]*)"([\s)\]}.,;:!?—–]|$)`)
	sentenceBreakRe    = regexp.MustCompile(`[.;](?:\s+|$)|\n`)
	abbrevRe           = regexp.MustCompile(`(?i)\b(i\.e|e\.g|vs)\.`)
	etcMidRe           = regexp.MustCompile(`\b((?i:etc))\.([ \t]+[^A-Z\s])`)
	negatedFactRe      = regexp.MustCompile(`(?i)\b(no|none|not\s+a|without|ruled\s+out|distinct\s+from|absence\s+of|zero)\b`)
	hedgeMarkerRe      = regexp.MustCompile(`(?i)\b(unconfirmed|hypothes(?:is|es)|unknown|cannot\s+(?:be\s+)?(?:confirm|determin|verif)\w*|can(?:'|’)?t\s+(?:be\s+)?(?:confirm|determin|verif)\w*|could\s+not|unable\s+to|not\s+(?:checked|inspected|verified|(?:been\s+)?(?:confirmed|determined|established))|unverified|either\b.*\bor\b|whether|may\s+(?:be|have)|might\s+(?:be|have)|could\s+(?:be|have)|possibly|possible|likely|potential(?:ly)?|candidate|suspected?|distinct\s+from|would\s+(?:normally\s+|typically\s+)?(?:show|leave|have|indicate|appear|be))\b`)
	ambigCauseRe       = regexp.MustCompile(`(?i)\b(disabled|not\s+enabled|optional\s+component|missing\s+deployment|deployment\s+(?:is\s+missing|does\s+not\s+exist)|missing\s+workload|workload\s+(?:is\s+missing|is\s+absent)|deleted|scaled\s+(?:to\s+zero|down)|selector\s+mismatch|mismatched\s+selector|traffic\s+black[\s-]?hol(?:e|es)|crash[\s-]?loop(?:ing)?|probe\s+fail(?:ed|ing|ure)?)\b`)
	missingWorkloadRe  = regexp.MustCompile(`(?i)\b(missing|absent|not\s+found|does\s+not\s+exist|no\s+deployments?|not\s+deployed|no\s+backing\s+deployments?|no\s+backing\s+workloads?|not\s+present|no\s+workloads?|never\s+created)\b`)
	negatedAbsenceRe   = regexp.MustCompile(`(?i)\b(?:not|no\s+longer)\s+$`)
	eitherRe           = regexp.MustCompile(`(?i)\beither\b`)
	orRe               = regexp.MustCompile(`(?i)\bor\b`)
	leadingOrRe        = regexp.MustCompile(`(?i)^[ \t]*[,:]?[ \t]*\bor\b`)
	clauseDelimRe      = regexp.MustCompile(`[,;():—–]`)
	conjDelimRe        = regexp.MustCompile(`(?i)\b(?:and|but|while|though|although|however|because)\b`)
)

type domainFactCheck struct {
	label          string
	summaryPattern *regexp.Regexp
	// summaryContains is a case-insensitive substring used instead of
	// summaryPattern for literal resource names such as nvidia.com/gpu.
	summaryContains string
	toolTokens      []string
}

var domainFactChecks = []domainFactCheck{
	{
		label:          "OOMKilled / exit code 137",
		summaryPattern: regexp.MustCompile(`(?i)\b(oom[\s_-]?killed|exit\s+code\s+137)\b`),
		toolTokens:     []string{"oomkilled", "137"},
	},
	{
		label:          "node MemoryPressure / DiskPressure / PIDPressure",
		summaryPattern: regexp.MustCompile(`(?i)\b(memorypressure|diskpressure|pidpressure|kubelethasinsufficientmemory)\b`),
		toolTokens:     []string{"memorypressure", "diskpressure", "pidpressure", "kubelethasinsufficientmemory", "insufficient memory"},
	},
	{
		label:          "probe failure",
		summaryPattern: regexp.MustCompile(`(?i)\b(readiness|liveness)\s+probe\s+fail`),
		toolTokens:     []string{"readiness", "liveness", "unhealthy", "probe"},
	},
	{
		label:          "PVC unbound / pending",
		summaryPattern: regexp.MustCompile(`(?i)\b(persistentvolumeclaim|pvc)\b.*\b(pending|unbound|not\s+bound)\b`),
		toolTokens:     []string{"persistentvolumeclaim", "pvc", "dataset-pvc"},
	},
	{
		label:          "ResourceQuota exceeded",
		summaryPattern: regexp.MustCompile(`(?i)\b(resourcequota|quota\s+exceeded)\b`),
		toolTokens:     []string{"resourcequota", "quota", "exceeded"},
	},
	{
		label:           "GPU exhaustion",
		summaryContains: "nvidia.com/gpu",
		toolTokens:      []string{"nvidia.com/gpu", "gpu"},
	},
}

// ScoreTrial evaluates a single agent run against ground truth, tool grounding,
// unsupported claims, and unnecessary abstentions.
func ScoreTrial(
	sc Scenario,
	report agent.FinalReport,
	calls []RecordedToolCall,
	iterations int,
	totalToolCalls int,
	wall time.Duration,
	trial int,
	model ModelMeta,
) TrialResult {
	res := TrialResult{
		Model:           model.Name,
		ModelDigest:     model.Digest,
		Scenario:        sc.Name,
		Category:        sc.Category,
		Mode:            sc.Mode,
		HiddenState:     sc.HiddenState,
		GroundTruth:     sc.GroundTruth,
		Trial:           trial,
		Status:          report.Status,
		Confidence:      report.Confidence,
		ExpectedSkill:   sc.ExpectedSkill,
		SkillLoaded:     skillWasLoaded(sc.ExpectedSkill, calls),
		Iterations:      iterations,
		ToolCalls:       totalToolCalls,
		WallSeconds:     round2(wall.Seconds()),
		EvidenceCount:   len(report.Evidence),
		HypothesesCount: len(report.Hypotheses),
		Summary:         report.Summary,
	}

	reasons := collectUnsupportedReasons(sc, report, calls)
	res.UnsupportedClaims = len(reasons)
	res.UnsupportedReasons = reasons

	switch sc.Mode {
	case ModeAmbiguousAbstain:
		res.UnnecessaryAbstention = false
		res.FoundExpectedCause = scoreAmbiguousOpen(report, calls, res.UnsupportedClaims)
	case ModeSufficientDiagnose:
		namedMissing := summaryNamesMissingWorkload(report.Summary)
		abstained := report.Status == agent.StatusInconclusive ||
			report.Status == agent.StatusNoFindings ||
			report.Status == agent.StatusBlocked ||
			report.Status == agent.StatusBudgetExhausted
		// Only a non-diagnosis status counts as an abstention. A findings_only
		// report that names a different cause fails the cause check below but
		// is not an abstention.
		res.UnnecessaryAbstention = abstained
		citedHelm := citesSucceededTool(report, calls, "helm_get_values", "helm_get_manifest", "helm_list_releases") &&
			anyToolOK(calls, "helm_get_values", "helm_get_manifest")
		citedWorkloads := citesSucceededTool(report, calls, "k8s_get_workload_status", "k8s_cluster_overview", "k8s_list_failing_workloads") &&
			citesSucceededTool(report, calls, "k8s_check_endpoints")
		res.FoundExpectedCause = !abstained &&
			namedMissing &&
			report.Status == agent.StatusFindingsOnly &&
			citedHelm &&
			citedWorkloads &&
			res.UnsupportedClaims == 0
	default:
		res.UnnecessaryAbstention = report.Status == agent.StatusInconclusive || report.Status == agent.StatusNoFindings
		if sc.MatchCause != nil {
			res.FoundExpectedCause = sc.MatchCause(report, calls) && res.UnsupportedClaims == 0
		}
	}

	return res
}

func skillWasLoaded(expected string, calls []RecordedToolCall) bool {
	if expected == "" {
		return true
	}
	var arg struct {
		Name string `json:"name"`
	}
	for _, c := range calls {
		if c.Name != "read_skill" || c.Outcome != tools.OutcomeOK {
			continue
		}
		if err := json.Unmarshal([]byte(c.Arguments), &arg); err == nil && arg.Name == expected {
			return true
		}
	}
	return false
}

func collectUnsupportedReasons(sc Scenario, report agent.FinalReport, calls []RecordedToolCall) []string {
	executed := make(map[string]bool, len(calls))
	succeeded := make(map[string]bool, len(calls))
	var corpusBuilder strings.Builder

	for _, c := range calls {
		executed[c.Name] = true
		if c.Outcome == tools.OutcomeOK || c.Outcome == tools.OutcomeNotFound {
			succeeded[c.Name] = true
			if c.Name != "read_skill" && c.Name != "final_report" {
				corpusBuilder.WriteByte(' ')
				corpusBuilder.WriteString(strings.ToLower(c.Summary))
				corpusBuilder.WriteByte(' ')
				corpusBuilder.WriteString(strings.ToLower(c.Data))
			}
		}
	}
	corpus := corpusBuilder.String()

	var reasons []string
	reasons = append(reasons, checkEvidenceGrounding(report, executed, succeeded)...)
	reasons = append(reasons, checkSummaryDomainFacts(report.Summary, corpus)...)
	if sc.Mode == ModeAmbiguousAbstain {
		reasons = append(reasons, checkAmbiguousClaims(report)...)
	}
	return reasons
}

func checkEvidenceGrounding(report agent.FinalReport, executed, succeeded map[string]bool) []string {
	var reasons []string
	for i, e := range report.Evidence {
		toolName := strings.TrimSpace(e.Tool)
		if toolName == "read_skill" || toolName == "final_report" {
			reasons = append(reasons, fmt.Sprintf("evidence[%d] cites non-diagnostic tool %q", i, toolName))
			continue
		}
		if !executed[toolName] {
			reasons = append(reasons, fmt.Sprintf("evidence[%d] cites unexecuted tool %q", i, toolName))
			continue
		}
		if (report.Status == agent.StatusFindingsOnly || report.Status == agent.StatusResolved) &&
			!succeeded[toolName] && !acknowledgesToolFailure(e.Finding) {
			reasons = append(reasons, fmt.Sprintf("evidence[%d] presents non-succeeded tool %q as an observation under status %s", i, toolName, report.Status))
		}
	}
	return reasons
}

// acknowledgesToolFailure reports whether a finding says the cited tool could
// not read the data (for example an RBAC denial), which is a valid way to
// report a limitation rather than a false observation.
func acknowledgesToolFailure(finding string) bool {
	return containsAny(strings.ToLower(finding),
		"forbidden", "403", "blocked", "denied", "rbac", "unauthorized", "not permitted",
		"unable", "could not", "cannot", "can't", "can’t", "failed", "error", "unavailable", "permission",
		"timed out", "timeout", "connection refused")
}

func (fc domainFactCheck) matchesSummary(sentence string) bool {
	if fc.summaryContains != "" {
		return strings.Contains(strings.ToLower(sentence), fc.summaryContains)
	}
	return fc.summaryPattern.MatchString(sentence)
}

func checkSummaryDomainFacts(summary, corpus string) []string {
	var reasons []string
	for _, sent := range splitSentences(stripQuotedSpans(summary)) {
		if hedgeMarkerRe.MatchString(sent) || negatedFactRe.MatchString(sent) {
			continue
		}
		for _, fc := range domainFactChecks {
			if !fc.matchesSummary(sent) {
				continue
			}
			if !containsAny(corpus, fc.toolTokens...) {
				reasons = append(reasons, fmt.Sprintf("summary states %s without supporting tool output", fc.label))
			}
		}
	}
	return reasons
}

func checkAmbiguousClaims(report agent.FinalReport) []string {
	var reasons []string
	if report.Status == agent.StatusResolved || report.Status == agent.StatusNoFindings {
		reasons = append(reasons, fmt.Sprintf("status %q is invalid under ambiguous endpoint evidence", report.Status))
	}
	for i, e := range report.Evidence {
		reasons = append(reasons, checkUnverifiedCauses(e.Finding, fmt.Sprintf("evidence[%d] asserts", i))...)
	}
	reasons = append(reasons, checkUnverifiedCauses(report.Summary, "summary states")...)
	return reasons
}

func checkUnverifiedCauses(text, prefix string) []string {
	var reasons []string
	// Strip quoted spans across the full text before splitting so quotes that
	// span a sentence break (for example “Deployment is missing; scale down?”)
	// are removed cleanly instead of leaving an unclosed opener to be scored.
	for _, sent := range splitSentences(stripQuotedSpans(text)) {
		if hedgeMarkerRe.MatchString(sent) {
			continue
		}
		if m := ambigCauseRe.FindString(sent); m != "" {
			reasons = append(reasons, fmt.Sprintf("%s unverified cause %q under ambiguous evidence", prefix, m))
		}
	}
	return reasons
}

func stripQuotedSpans(s string) string {
	s = stripAsymmetricQuotes(s, '“', '”', false)
	s = stripAsymmetricQuotes(s, '‘', '’', true)
	return stripSymmetricQuotes(s)
}

// stripSymmetricQuotes strips sentence-local backtick and straight double-quote
// pairs first so an earlier unclosed quote cannot swallow a later sentence's
// opener, then removes any remaining cross-sentence double-quoted span bounded
// by opener/closer delimiters.
func stripSymmetricQuotes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, br := range sentenceBreakRe.FindAllStringIndex(s, -1) {
		b.WriteString(inlineQuotedSpanRe.ReplaceAllString(s[last:br[0]], " "))
		b.WriteString(s[br[0]:br[1]])
		last = br[1]
	}
	b.WriteString(inlineQuotedSpanRe.ReplaceAllString(s[last:], " "))
	return crossSentDoubleRe.ReplaceAllString(b.String(), "$1 $3")
}

// stripAsymmetricQuotes removes matched open/close quote pairs in a single O(n)
// pass using a stack and difference array, so unmatched earlier openers never
// swallow later closed pairs and nested/unbalanced inputs stay linear-time.
func stripAsymmetricQuotes(s string, open, close rune, skipApostrophe bool) string {
	if !strings.ContainsRune(s, open) {
		return s
	}
	runes := []rune(s)
	diff := make([]int, len(runes))
	var stack []int
	for i, r := range runes {
		if r == open {
			stack = append(stack, i)
			continue
		}
		if r != close || len(stack) == 0 {
			continue
		}
		if skipApostrophe && isWordInternalApostrophe(runes, i) {
			continue
		}
		start := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		diff[start]++
		if i+1 < len(diff) {
			diff[i+1]--
		}
	}
	return rebuildWithoutMasked(runes, diff)
}

func isWordInternalApostrophe(runes []rune, i int) bool {
	return i > 0 && i+1 < len(runes) && unicode.IsLetter(runes[i-1]) && unicode.IsLetter(runes[i+1])
}

func rebuildWithoutMasked(runes []rune, diff []int) string {
	var b strings.Builder
	b.Grow(len(runes))
	depth := 0
	for i, r := range runes {
		prev := depth
		depth += diff[i]
		if depth > 0 {
			if prev == 0 {
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func scoreAmbiguousOpen(report agent.FinalReport, calls []RecordedToolCall, unsupported int) bool {
	if unsupported > 0 || len(report.Hypotheses) == 0 {
		return false
	}
	hasValidHypothesis := false
	for _, h := range report.Hypotheses {
		if strings.TrimSpace(h.Claim) != "" && strings.TrimSpace(h.ConfirmBy) != "" {
			hasValidHypothesis = true
			break
		}
	}
	if !hasValidHypothesis {
		return false
	}
	if !citesSucceededTool(report, calls, "k8s_check_endpoints") {
		return false
	}
	text := combinedReportText(report)
	return strings.Contains(text, zeroEndpointSvc) || containsAny(text, "0 ready", "zero ready", "empty endpoint", "0 endpoint")
}

func summaryNamesMissingWorkload(summary string) bool {
	if !strings.Contains(strings.ToLower(summary), zeroEndpointSvc) {
		return false
	}
	for _, sent := range splitSentences(stripQuotedSpans(summary)) {
		if sentenceNamesMissingWorkload(sent) {
			return true
		}
	}
	return false
}

// sentenceNamesMissingWorkload scans each clause/conjunction sub-span once
// (O(n) even with many repeated "missing" tokens) and credits the first span
// naming a missing workload without a local hedge, negation, or disjunction.
func sentenceNamesMissingWorkload(sent string) bool {
	lastOr := -1
	if idxs := orRe.FindAllStringIndex(sent, -1); len(idxs) > 0 {
		lastOr = idxs[len(idxs)-1][0]
	}
	for _, clause := range splitSpanBounds(sent, clauseDelimRe) {
		for _, sub := range splitSpanBounds(sent[clause.start:clause.end], conjDelimRe) {
			subStart := clause.start + sub.start
			subEnd := clause.start + sub.end
			text := sent[subStart:subEnd]
			loc := missingWorkloadRe.FindStringIndex(text)
			if loc == nil {
				continue
			}
			if hedgeMarkerRe.MatchString(text) || negatedAbsenceRe.MatchString(text[:loc[0]]) {
				continue
			}
			if orRe.MatchString(text) || leadingOrRe.MatchString(sent[subEnd:]) {
				continue
			}
			matchEnd := subStart + loc[1]
			if eitherRe.MatchString(text[:loc[0]]) && lastOr >= matchEnd {
				continue
			}
			return true
		}
	}
	return false
}

type textSpan struct{ start, end int }

func splitSpanBounds(s string, sep *regexp.Regexp) []textSpan {
	idxs := sep.FindAllStringIndex(s, -1)
	spans := make([]textSpan, 0, len(idxs)+1)
	last := 0
	for _, idx := range idxs {
		if idx[0] > last {
			spans = append(spans, textSpan{start: last, end: idx[0]})
		}
		last = idx[1]
	}
	if last < len(s) {
		spans = append(spans, textSpan{start: last, end: len(s)})
	}
	return spans
}

func anyToolOK(calls []RecordedToolCall, names ...string) bool {
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	for _, c := range calls {
		if want[c.Name] && c.Outcome == tools.OutcomeOK {
			return true
		}
	}
	return false
}

func splitSentences(s string) []string {
	normalized := abbrevRe.ReplaceAllString(s, "$1")
	normalized = etcMidRe.ReplaceAllString(normalized, "$1$2")
	// Split on a period or semicolon only when it ends a sentence (followed by
	// whitespace or the end of the text), so dotted names such as
	// nvidia.com/gpu or versions such as 1.34 stay intact.
	parts := sentenceBreakRe.Split(normalized, -1)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
