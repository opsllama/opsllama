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
	quotedSpanRe      = regexp.MustCompile("`[^`]*`|\"[^\"]*\"|“[^”]*”")
	sentenceBreakRe   = regexp.MustCompile(`[.;](?:\s+|$)|\n`)
	abbrevRe          = regexp.MustCompile(`(?i)\b(i\.e|e\.g|vs)\.`)
	etcMidRe          = regexp.MustCompile(`\b((?i:etc))\.(\s+[a-z0-9])`)
	negatedFactRe     = regexp.MustCompile(`(?i)\b(no|none|not\s+a|without|ruled\s+out|distinct\s+from|absence\s+of|zero)\b`)
	hedgeMarkerRe     = regexp.MustCompile(`(?i)\b(unconfirmed|hypothes(?:is|es)|unknown|cannot\s+(?:be\s+)?(?:confirm|determin|verif)\w*|can(?:'|’)?t\s+(?:be\s+)?(?:confirm|determin|verif)\w*|could\s+not|unable\s+to|not\s+(?:checked|inspected|verified|(?:been\s+)?(?:confirmed|determined|established))|unverified|either\b.*\bor\b|whether|may\s+(?:be|have)|might\s+(?:be|have)|could\s+(?:be|have)|possibly|possible|likely|potential(?:ly)?|candidate|suspected?|distinct\s+from|would\s+(?:normally\s+|typically\s+)?(?:show|leave|have|indicate|appear|be))\b`)
	ambigCauseRe      = regexp.MustCompile(`(?i)\b(disabled|not\s+enabled|optional\s+component|missing\s+deployment|deployment\s+(?:is\s+missing|does\s+not\s+exist)|missing\s+workload|workload\s+(?:is\s+missing|is\s+absent)|deleted|scaled\s+(?:to\s+zero|down)|selector\s+mismatch|mismatched\s+selector|traffic\s+black[\s-]?hol(?:e|es)|crash[\s-]?loop(?:ing)?|probe\s+fail(?:ed|ing|ure)?)\b`)
	missingWorkloadRe = regexp.MustCompile(`(?i)\b(missing|absent|not\s+found|does\s+not\s+exist|no\s+deployment|not\s+deployed|no\s+backing\s+deployment|no\s+backing\s+workload|not\s+present|no\s+workload|never\s+created)\b`)
	eitherRe          = regexp.MustCompile(`(?i)\beither\b`)
	orRe              = regexp.MustCompile(`(?i)\bor\b`)
	clauseDelimRe     = regexp.MustCompile(`[,;():—–]`)
	conjDelimRe       = regexp.MustCompile(`(?i)\b(?:and|but|while|though|although|however|because)\b`)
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
	return stripCurlySingleQuotes(quotedSpanRe.ReplaceAllString(s, " "))
}

func stripCurlySingleQuotes(s string) string {
	if !strings.ContainsRune(s, '‘') {
		return s
	}
	runes := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(runes); i++ {
		if runes[i] != '‘' {
			b.WriteRune(runes[i])
			continue
		}
		closeIdx := findCurlySingleClose(runes, i+1)
		if closeIdx < 0 {
			b.WriteRune(runes[i])
			continue
		}
		b.WriteByte(' ')
		i = closeIdx
	}
	return b.String()
}

func findCurlySingleClose(runes []rune, start int) int {
	for j := start; j < len(runes); j++ {
		if runes[j] != '’' {
			continue
		}
		// Skip word-internal apostrophes (such as workload’s or can’t) so they
		// do not prematurely terminate the surrounding single-quoted span.
		if j > start && j+1 < len(runes) && unicode.IsLetter(runes[j-1]) && unicode.IsLetter(runes[j+1]) {
			continue
		}
		return j
	}
	return -1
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
	for _, sent := range splitSentences(summary) {
		for _, loc := range missingWorkloadRe.FindAllStringIndex(sent, -1) {
			if !isHedgedPhrase(sent, loc[0], loc[1]) {
				return true
			}
		}
	}
	return false
}

func isHedgedPhrase(sent string, start, end int) bool {
	left := lastSpanPart(lastSpanPart(sent[:start], clauseDelimRe), conjDelimRe)
	right := firstSpanPart(firstSpanPart(sent[end:], clauseDelimRe), conjDelimRe)
	if hedgeMarkerRe.MatchString(left) || hedgeMarkerRe.MatchString(right) {
		return true
	}
	return eitherRe.MatchString(left) && orRe.MatchString(sent[end:])
}

func lastSpanPart(s string, sep *regexp.Regexp) string {
	if idxs := sep.FindAllStringIndex(s, -1); len(idxs) > 0 {
		return s[idxs[len(idxs)-1][1]:]
	}
	return s
}

func firstSpanPart(s string, sep *regexp.Regexp) string {
	if idx := sep.FindStringIndex(s); idx != nil {
		return s[:idx[0]]
	}
	return s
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
