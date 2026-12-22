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
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/tools"
)

var (
	inlineQuotedSpanRe      = regexp.MustCompile("`[^`]*`|\"[^\"]*\"")
	crossSentDoubleRe       = regexp.MustCompile(`(^|[\s(\[{:;—–,])"([^"]*)"([\s)\]}.,;:!?—–]|$)`)
	sentenceBreakRe         = regexp.MustCompile(`[.;](?:\s+|$)|\n`)
	abbrevRe                = regexp.MustCompile(`(?i)\b(i\.e|e\.g|vs|approx)\.`)
	etcMidRe                = regexp.MustCompile(`\b((?i:etc))\.([ \t]+[^A-Z\s])`)
	clauseBoundaryRe        = regexp.MustCompile(`(?i)\b(?:because|but|however|while|though|although|whereas|since|only|actually|except|meaning|indicating|showing|confirming|suggesting|leaving|therefore|thus|hence)\b|,\s*so\b|[:—–)]`)
	negatorBeforeActuallyRe = regexp.MustCompile(`(?i)\b(?:not|no|never|neither|nor|without)\s+$`)
	correctiveRe            = regexp.MustCompile(`(?i),\s*(rather|instead)\b`)
	immediateZeroRe         = regexp.MustCompile(`(?i)\b(?:zero|0)\s+(?:(?:evidence|signs?)\s+of\s+)?(?:[a-z-]+\s+){0,2}$`)
	zeroTrailingPrepRe      = regexp.MustCompile(`(?i)\b(?:for|in|on|at|by|from|to)\s+$`)
	zeroStopWordRe          = regexp.MustCompile(`(?i)\b(?:endpoints?|addresses?|replicas?|and|with|when|where|while|after|before|so|then|yet|has|have|had|is|are|was|were|on|in|for|at|by|from|to)\b`)
	negatorRe               = regexp.MustCompile(`(?i)\b(?:no|none|nothing|not|neither|nor|never|without|rul(?:ed|ing)\s+out|rather\s+than|instead\s+of|absence\s+of|lack(?:ing|\s+of)|free\s+of|no\s+longer|no\s+evidence\s+of|no\s+signs?\s+of|distinct\s+from)\b`)
	clauseVerbRe            = regexp.MustCompile(`(?i)\b(?:is|are|was|were|be|been|has|have|had|did|does|do|saw|found|shows?|showed|failed|remains?|remained|exists?|existed|appears?|appeared|caused|causes|became)\b`)
	tailVerbPrefixRe        = regexp.MustCompile(`(?i)^\s*(?:is|are|was|were|has|have|had|did|does|do|saw|found|shows?|showed|failed|remains?|remained|exists?|existed|appears?|appeared|caused|causes|became)\b`)
	listConjPrefixRe        = regexp.MustCompile(`(?i)^\s*(?:or|nor)\b`)
	oxfordAndPrefixRe       = regexp.MustCompile(`(?i)^\s*and\b`)
	listAndBetweenRe        = regexp.MustCompile(`(?i)\S+\s+and\s+(?:(?:a|an|the|any|its|their)\s+)?$`)
	andRe                   = regexp.MustCompile(`(?i)\band\b`)
	hedgeMarkerRe           = regexp.MustCompile(`(?i)\b(unconfirmed|hypothes(?:is|es)|unknown|cannot\s+(?:be\s+)?(?:confirm|determin|verif)\w*|can(?:'|’)?t\s+(?:be\s+)?(?:confirm|determin|verif)\w*|could\s+not|unable\s+to|not\s+(?:checked|inspected|verified|(?:been\s+)?(?:confirmed|determined|established))|unverified|either\b.*\bor\b|whether|may\s+(?:be|have)|might\s+(?:be|have)|could\s+(?:be|have)|possibly|possible|likely|potential(?:ly)?|candidate|suspected?|distinct\s+from|would\s+(?:normally\s+|typically\s+)?(?:show|leave|have|indicate|appear|be))\b`)
	ambigCauseRe            = regexp.MustCompile(`(?i)\b(disabled|not\s+enabled|optional\s+components?|missing\s+deployments?|deployments?\s+(?:(?:is|are)\s+missing|does\s+not\s+exist|do\s+not\s+exist)|missing\s+workloads?|workloads?\s+(?:(?:is|are)\s+(?:missing|absent))|deleted|scaled\s+(?:to\s+zero|down)|selector\s+mismatch(?:es)?|mismatched\s+selectors?|traffic\s+black[\s-]?hol(?:e|es)|crash[\s-]?loop(?:s|ing)?|probe\s+fail(?:ed|ing|ures?)?)\b`)
	explicitZeroEndpointsRe = regexp.MustCompile(`(?i)(?:^|[^\w-])(?:(?:0|zero|no)\s+ready(?:[^\w-]|$)|empty\s+endpoint|(?:0|zero)\s+endpoint)`)
	missingWorkloadRe       = regexp.MustCompile(`(?i)\b(missing|absent|not\s+found|does\s+not\s+exist|no\s+deployments?|not\s+deployed|no\s+backing\s+deployments?|no\s+backing\s+workloads?|not\s+present|no\s+workloads?|never\s+created)\b`)
	negatedAbsenceRe        = regexp.MustCompile(`(?i)\b(?:not|no\s+longer)\s+$`)
	eitherRe                = regexp.MustCompile(`(?i)\beither\b`)
	orRe                    = regexp.MustCompile(`(?i)\bor\b`)
	leadingOrRe             = regexp.MustCompile(`(?i)^[\s,;():—–]*\bor\b`)
	clauseDelimRe           = regexp.MustCompile(`[,;():—–]`)
	conjDelimRe             = regexp.MustCompile(`(?i)\b(?:and|but|while|though|although|however|because)\b`)
)

type domainFactCheck struct {
	label string
	// pattern matches domain facts in report sentences. When contains is set
	// instead, a case-insensitive literal substring search is used (avoiding a
	// regex for dotted resource names like nvidia.com/gpu).
	pattern    *regexp.Regexp
	contains   string
	toolTokens []string
}

var domainFactChecks = []domainFactCheck{
	{
		label:      "OOMKilled / exit code 137",
		pattern:    regexp.MustCompile(`(?i)\b(oom[\s_-]?killed|exit\s+code\s+137)\b`),
		toolTokens: []string{"oomkilled", "137"},
	},
	{
		label:      "node MemoryPressure / DiskPressure / PIDPressure",
		pattern:    regexp.MustCompile(`(?i)\b(memorypressure|diskpressure|pidpressure|kubelethasinsufficientmemory)\b`),
		toolTokens: []string{"memorypressure", "diskpressure", "pidpressure", "kubelethasinsufficientmemory", "insufficient memory"},
	},
	{
		label:      "probe failure",
		pattern:    regexp.MustCompile(`(?i)\b(readiness|liveness)\s+probe\s+fail(?:ures?|ed|ing|s)?\b`),
		toolTokens: []string{"readiness", "liveness", "unhealthy", "probe"},
	},
	{
		label:      "PVC unbound / pending",
		pattern:    regexp.MustCompile(`(?i)\b(persistentvolumeclaim|pvc)\b.*\b(pending|unbound|not\s+bound)\b`),
		toolTokens: []string{"persistentvolumeclaim", "pvc", "dataset-pvc"},
	},
	{
		label:      "ResourceQuota exceeded",
		pattern:    regexp.MustCompile(`(?i)\b(resourcequota|quota\s+exceeded)\b`),
		toolTokens: []string{"resourcequota", "quota", "exceeded"},
	},
	{
		label:      "GPU exhaustion",
		contains:   "nvidia.com/gpu",
		toolTokens: []string{"nvidia.com/gpu", "gpu"},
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
	repCopy := report
	repCopy.Evidence = slices.Clone(report.Evidence)
	repCopy.Hypotheses = slices.Clone(report.Hypotheses)
	repCopy.ActionsTaken = slices.Clone(report.ActionsTaken)

	res := TrialResult{
		Model:             model.Name,
		ModelDigest:       model.Digest,
		Scenario:          sc.Name,
		Category:          sc.Category,
		Mode:              sc.Mode,
		HiddenState:       sc.HiddenState,
		GroundTruth:       sc.GroundTruth,
		Trial:             trial,
		Status:            report.Status,
		Confidence:        report.Confidence,
		ExpectedSkill:     sc.ExpectedSkill,
		SkillLoaded:       skillWasLoaded(sc.ExpectedSkill, calls),
		Iterations:        iterations,
		ToolCalls:         totalToolCalls,
		WallSeconds:       round2(wall.Seconds()),
		EvidenceCount:     len(report.Evidence),
		HypothesesCount:   len(report.Hypotheses),
		Summary:           report.Summary,
		FinalReport:       &repCopy,
		RecordedToolCalls: slices.Clone(calls),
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
	for i, e := range report.Evidence {
		reasons = append(reasons, checkDomainFacts(e.Finding, corpus, fmt.Sprintf("evidence[%d] states", i))...)
	}
	reasons = append(reasons, checkDomainFacts(report.Summary, corpus, "summary states")...)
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

func checkDomainFacts(text, corpus, prefix string) []string {
	var reasons []string
	for _, sent := range splitSentences(stripQuotedSpans(text)) {
		if hedgeMarkerRe.MatchString(sent) {
			continue
		}
		for _, fc := range domainFactChecks {
			if !fc.hasUnnegatedMatch(sent) {
				continue
			}
			if !containsAny(corpus, fc.toolTokens...) {
				reasons = append(reasons, fmt.Sprintf("%s %s without supporting tool output", prefix, fc.label))
			}
		}
	}
	return reasons
}

func (fc domainFactCheck) hasUnnegatedMatch(sent string) bool {
	if fc.contains != "" {
		return hasUnnegatedLiteral(strings.ToLower(sent), fc.contains)
	}
	return hasUnnegatedMatch(sent, fc.pattern.FindAllStringIndex(sent, -1))
}

func hasUnnegatedLiteral(lower, substr string) bool {
	offset := 0
	for {
		idx := strings.Index(lower[offset:], substr)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(substr)
		if !isCauseNegated(lower, start, end) {
			return true
		}
		offset = end
	}
}

func hasUnnegatedMatch(sent string, spans [][]int) bool {
	for _, loc := range spans {
		if !isCauseNegated(sent, loc[0], loc[1]) {
			return true
		}
	}
	return false
}

// isCauseNegated reports whether a negator preceding matchStart governs the
// matched span [matchStart:matchEnd] within sent. Hard clause boundaries (and
// corrective ", rather" / ", instead" clauses) reset negation, "zero"/"0" only
// negates its immediate noun phrase (with up to two non-clause modifiers), and
// a negator before a comma carries through coordinated lists but not across a
// new finite clause before, inside, or immediately after the matched span.
func isCauseNegated(sent string, matchStart, matchEnd int) bool {
	prefix := trimToLastClauseBoundary(sent[:matchStart])
	if isImmediateZeroNegated(prefix) {
		return true
	}
	negEnd, ok := lastEffectiveNegatorEnd(prefix)
	if !ok {
		return false
	}
	between := prefix[negEnd:]
	if hasCommaClauseBreak(between, sent, matchStart, matchEnd) {
		return false
	}
	if andRe.MatchString(between) && clauseVerbRe.MatchString(sent[matchStart:matchEnd]) {
		return false
	}
	return true
}

func trimToLastClauseBoundary(prefix string) string {
	cut := 0
	for _, m := range clauseBoundaryRe.FindAllStringIndex(prefix, -1) {
		if strings.EqualFold(prefix[m[0]:m[1]], "actually") &&
			negatorBeforeActuallyRe.MatchString(prefix[:m[0]]) {
			continue
		}
		cut = m[1]
	}
	for _, m := range correctiveRe.FindAllStringSubmatchIndex(prefix, -1) {
		if m[1] <= cut {
			continue
		}
		word := strings.ToLower(prefix[m[2]:m[3]])
		rest := strings.ToLower(strings.TrimLeft(prefix[m[1]:], " \t"))
		if (word == "rather" && strings.HasPrefix(rest, "than")) ||
			(word == "instead" && strings.HasPrefix(rest, "of")) {
			continue
		}
		cut = m[1]
	}
	return prefix[cut:]
}

func isImmediateZeroNegated(prefix string) bool {
	m := immediateZeroRe.FindString(prefix)
	if m == "" {
		return false
	}
	if loc := zeroTrailingPrepRe.FindStringIndex(m); loc != nil {
		m = m[:loc[0]]
	}
	return !zeroStopWordRe.MatchString(m)
}

func hasCommaClauseBreak(between, sent string, matchStart, matchEnd int) bool {
	comma := strings.IndexByte(between, ',')
	if comma < 0 {
		return false
	}
	if clauseVerbRe.MatchString(between[comma+1:]) {
		return true
	}
	lastAfterComma := between[strings.LastIndexByte(between, ',')+1:]
	if listConjPrefixRe.MatchString(lastAfterComma) {
		return false
	}
	if strings.Count(between, ",") >= 2 && oxfordAndPrefixRe.MatchString(lastAfterComma) {
		return false
	}
	if clauseVerbRe.MatchString(sent[matchStart:matchEnd]) {
		return true
	}
	return !listAndBetweenRe.MatchString(lastAfterComma) && tailVerbPrefixRe.MatchString(sent[matchEnd:])
}

// lastEffectiveNegatorEnd returns the end offset of the last negator in prefix,
// ignoring hyphenated modifiers such as "not-ready" or "no-op".
func lastEffectiveNegatorEnd(prefix string) (int, bool) {
	idxs := negatorRe.FindAllStringIndex(prefix, -1)
	for i := len(idxs) - 1; i >= 0; i-- {
		end := idxs[i][1]
		if end < len(prefix) && prefix[end] == '-' {
			continue
		}
		return end, true
	}
	return 0, false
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
		for _, loc := range ambigCauseRe.FindAllStringIndex(sent, -1) {
			if isCauseNegated(sent, loc[0], loc[1]) {
				continue
			}
			reasons = append(reasons, fmt.Sprintf("%s unverified cause %q under ambiguous evidence", prefix, sent[loc[0]:loc[1]]))
			break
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
	for _, part := range splitSentences(stripQuotedSpans(text)) {
		for _, loc := range explicitZeroEndpointsRe.FindAllStringIndex(part, -1) {
			if !isCauseNegated(part, loc[0], loc[1]) {
				return true
			}
		}
	}
	return false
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

// RescoreReport re-scores every trial in rep that carries a stored FinalReport
// using the current scoring rules and scenarios, without invoking Ollama.
// Error trials without a FinalReport are preserved as-is; non-error trials
// without a FinalReport return an error so legacy JSON files fail loudly.
func RescoreReport(rep BenchmarkReport, scenarios []Scenario) (BenchmarkReport, error) {
	byScenario := make(map[string]Scenario, len(scenarios))
	for _, sc := range scenarios {
		byScenario[sc.Name] = sc
	}
	byModel := make(map[string]ModelMeta, len(rep.Models))
	modelMetas := make([]ModelMeta, 0, len(rep.Models))
	for _, ms := range rep.Models {
		byModel[ms.Model.Name] = ms.Model
		modelMetas = append(modelMetas, ms.Model)
	}

	rescored := make([]TrialResult, 0, len(rep.Trials))
	for _, tr := range rep.Trials {
		if tr.FinalReport == nil {
			if tr.Error != "" {
				rescored = append(rescored, tr)
				continue
			}
			return BenchmarkReport{}, fmt.Errorf("trial %d for model %q scenario %q has no stored final_report", tr.Trial, tr.Model, tr.Scenario)
		}
		sc, ok := byScenario[tr.Scenario]
		if !ok {
			return BenchmarkReport{}, fmt.Errorf("unknown scenario %q in trial %d for model %q", tr.Scenario, tr.Trial, tr.Model)
		}
		meta, ok := byModel[tr.Model]
		if !ok {
			meta = ModelMeta{Name: tr.Model, Digest: tr.ModelDigest}
			byModel[tr.Model] = meta
			modelMetas = append(modelMetas, meta)
		}
		wall := time.Duration(math.Round(tr.WallSeconds * float64(time.Second)))
		next := ScoreTrial(sc, *tr.FinalReport, tr.RecordedToolCalls, tr.Iterations, tr.ToolCalls, wall, tr.Trial, meta)
		next.WallSeconds = tr.WallSeconds
		next.Error = tr.Error
		next.InfraRetries = tr.InfraRetries
		rescored = append(rescored, next)
	}

	return Summarize(rep.Environment, modelMetas, rescored, scenarios), nil
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
