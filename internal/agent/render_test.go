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
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

// cachedEvidenceReport models a run where a cached tool result was cited twice:
// the endpoint check and the unhealthy-pod listing each appear again with only
// formatting differences, while distinct findings from the same tool are kept.
func cachedEvidenceReport() FinalReport {
	return FinalReport{
		Status:  StatusFindingsOnly,
		Summary: "checkout-api is crash-looping and its Service has no endpoints",
		Evidence: []EvidenceItem{
			{Tool: "k8s_check_endpoints", Finding: "checkout-api: 0 endpoints"},
			{Tool: "k8s_list_unhealthy_pods", Finding: "checkout-api-7d9f: CrashLoopBackOff, exit 1"},
			// cache_hit replays: same tool and finding, only formatting differs.
			{Tool: "k8s_check_endpoints", Finding: "  checkout-api:   0  endpoints "},
			{Tool: "k8s_list_failing_workloads", Finding: "checkout-api: rollout degraded"},
			// Same tool, different finding: must stay.
			{Tool: "k8s_check_endpoints", Finding: "checkout-api: 3 endpoints in default"},
			{Tool: "k8s_list_unhealthy_pods", Finding: "CHECKOUT-API-7D9F:   CrashLoopBackOff, exit 1"},
		},
		Hypotheses: []HypothesisItem{
			{Claim: "The rollout is blocked by an unavailable image", ConfirmBy: "Inspect the deployment events"},
		},
		NextAction: "Inspect the endpoints and the failing rollout.",
		Confidence: "high",
	}
}

func expectedDeduplicatedEvidence() []EvidenceItem {
	return []EvidenceItem{
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 0 endpoints"},
		{Tool: "k8s_list_unhealthy_pods", Finding: "checkout-api-7d9f: CrashLoopBackOff, exit 1"},
		{Tool: "k8s_list_failing_workloads", Finding: "checkout-api: rollout degraded"},
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 3 endpoints in default"},
	}
}

func TestRender_JSONDeduplicatesEvidence(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, Render(&buf, cachedEvidenceReport(), true))

	var got FinalReport
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	// First-seen evidence text is kept, not the normalized replay text.
	require.Equal(t, expectedDeduplicatedEvidence(), got.Evidence)
	require.Equal(t, StatusFindingsOnly, got.Status)
	require.Equal(t, "high", got.Confidence)
	require.Equal(t, cachedEvidenceReport().Hypotheses, got.Hypotheses)
	require.NotContains(t, buf.String(), "0  endpoints")
}

func TestRender_TextDeduplicatesEvidence(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, Render(&buf, cachedEvidenceReport(), false))
	out := buf.String()

	// The two normalized cache_hit replays are gone; the distinct finding stays.
	require.Equal(t, 1, strings.Count(out, "checkout-api: 0 endpoints"))
	require.Equal(t, 1, strings.Count(out, "CrashLoopBackOff"))
	require.Equal(t, 1, strings.Count(out, "rollout degraded"))
	require.NotContains(t, out, "0  endpoints")
	require.Contains(t, out, "Hypotheses (unconfirmed)")
	require.Contains(t, out, "The rollout is blocked by an unavailable image")

	// Unique entries keep their original order.
	first := strings.Index(out, "checkout-api: 0 endpoints")
	second := strings.Index(out, "checkout-api-7d9f: CrashLoopBackOff")
	third := strings.Index(out, "checkout-api: rollout degraded")
	fourth := strings.Index(out, "checkout-api: 3 endpoints in default")
	require.NotEqual(t, -1, first)
	require.Less(t, first, second)
	require.Less(t, second, third)
	require.Less(t, third, fourth)
}

func TestRender_DifferentFindingsFromOneToolAreKept(t *testing.T) {
	// Two different findings from one tool are separate observations and must
	// both survive rendering; only the repeated observation is removed.
	report := FinalReport{
		Status:  StatusFindingsOnly,
		Summary: "two pods restarted",
		Evidence: []EvidenceItem{
			{Tool: "k8s_get_pod", Finding: "api-0 restarted 3 times"},
			{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"},
			{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"}, // cache_hit replay
		},
		NextAction: "Inspect both pods.",
		Confidence: "high",
	}

	var jsonBuf bytes.Buffer
	require.NoError(t, Render(&jsonBuf, report, true))
	var gotJSON FinalReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &gotJSON))
	require.Equal(t, []EvidenceItem{
		{Tool: "k8s_get_pod", Finding: "api-0 restarted 3 times"},
		{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"},
	}, gotJSON.Evidence)

	var textBuf bytes.Buffer
	require.NoError(t, Render(&textBuf, report, false))
	require.Equal(t, 1, strings.Count(textBuf.String(), "api-0 restarted 3 times"))
	require.Equal(t, 1, strings.Count(textBuf.String(), "api-1 restarted 5 times"))
}

func TestRender_NormalizedFindingsAreDeduplicated(t *testing.T) {
	// A replay can differ in surrounding whitespace, internal whitespace and
	// case; all three differences must still be recognized as one observation.
	report := FinalReport{
		Status:  StatusFindingsOnly,
		Summary: "one repeated observation",
		Evidence: []EvidenceItem{
			{Tool: "k8s_get_pod", Finding: "api-0 restarted 3 times"},
			{Tool: "k8s_get_pod", Finding: "  API-0   restarted   3 TIMES "},
			{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"},
		},
		NextAction: "Inspect both pods.",
		Confidence: "high",
	}

	var jsonBuf bytes.Buffer
	require.NoError(t, Render(&jsonBuf, report, true))
	var gotJSON FinalReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &gotJSON))
	require.Equal(t, []EvidenceItem{
		{Tool: "k8s_get_pod", Finding: "api-0 restarted 3 times"},
		{Tool: "k8s_get_pod", Finding: "api-1 restarted 5 times"},
	}, gotJSON.Evidence)
}

func TestFinalReport_RealPathDedup(t *testing.T) {
	// The schema and prompt only allow "tool" and "finding". Feed a
	// schema-valid payload through the real validation and both renderers.
	raw := json.RawMessage(`{
		"status": "findings_only",
		"summary": "checkout-api has no endpoints",
		"next_action": "Inspect the endpoints",
		"confidence": "high",
		"evidence": [
			{"tool": "k8s_check_endpoints", "finding": "checkout-api: 0 endpoints"},
			{"tool": "k8s_check_endpoints", "finding": "  checkout-api:   0  ENDPOINTS "},
			{"tool": "k8s_check_endpoints", "finding": "checkout-api: 0 endpoints (cache_hit)"},
			{"tool": "k8s_check_endpoints", "finding": "checkout-api: 3 endpoints in default"}
		]
	}`)
	report, err := validateFinalReport(raw)
	require.NoError(t, err)
	require.Len(t, report.Evidence, 4)

	want := []EvidenceItem{
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 0 endpoints"},
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 0 endpoints (cache_hit)"},
		{Tool: "k8s_check_endpoints", Finding: "checkout-api: 3 endpoints in default"},
	}

	var jsonBuf bytes.Buffer
	require.NoError(t, Render(&jsonBuf, report, true))
	var gotJSON FinalReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &gotJSON))
	require.Equal(t, want, gotJSON.Evidence)

	var textBuf bytes.Buffer
	require.NoError(t, Render(&textBuf, report, false))
	out := textBuf.String()
	require.Equal(t, 1, strings.Count(out, "checkout-api: 0 endpoints\n"))
	require.Less(t, strings.Index(out, "checkout-api: 0 endpoints\n"), strings.Index(out, "checkout-api: 0 endpoints (cache_hit)"))
	require.Less(t, strings.Index(out, "checkout-api: 0 endpoints (cache_hit)"), strings.Index(out, "checkout-api: 3 endpoints in default"))
}

func TestDetectTerminalWidth(t *testing.T) {
	t.Run("non-file writer returns 0", func(t *testing.T) {
		var buf bytes.Buffer
		got := detectTerminalWidth(
			&buf,
			func(int) bool { t.Fatal("isTerminal should not be called for non-file"); return true },
			func(int) (int, int, error) { t.Fatal("getSize should not be called for non-file"); return 100, 40, nil },
		)
		require.Equal(t, 0, got)
	})

	f, err := os.CreateTemp(t.TempDir(), "render-test-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	t.Run("non-tty file returns 0", func(t *testing.T) {
		got := detectTerminalWidth(
			f,
			func(int) bool { return false },
			func(int) (int, int, error) { t.Fatal("getSize should not be called for non-tty"); return 100, 40, nil },
		)
		require.Equal(t, 0, got)
	})

	t.Run("tty returns detected width", func(t *testing.T) {
		got := detectTerminalWidth(
			f,
			func(int) bool { return true },
			func(int) (int, int, error) { return 104, 30, nil },
		)
		require.Equal(t, 104, got)
	})

	t.Run("tty size error falls back to default", func(t *testing.T) {
		got := detectTerminalWidth(
			f,
			func(int) bool { return true },
			func(int) (int, int, error) { return 0, 0, errors.New("ioctl failed") },
		)
		require.Equal(t, defaultTermWidth, got)
	})

	t.Run("tty non-positive width falls back to default", func(t *testing.T) {
		got := detectTerminalWidth(
			f,
			func(int) bool { return true },
			func(int) (int, int, error) { return 0, 24, nil },
		)
		require.Equal(t, defaultTermWidth, got)
	})
}

func TestClampTermWidth(t *testing.T) {
	require.Equal(t, minTermWidth, clampTermWidth(10))
	require.Equal(t, 80, clampTermWidth(80))
	require.Equal(t, maxTermWidth, clampTermWidth(200))
}

func TestRenderWithWidth_NonTTYUnwrapped(t *testing.T) {
	long := "This is a deliberately long summary string that definitely exceeds the fifty-six character fixed width used previously when rendering reports"
	r := FinalReport{
		Status:     StatusFindingsOnly,
		Summary:    long + "\n\nSecond paragraph stays intact.",
		Evidence:   []EvidenceItem{{Tool: "k8s_get_pod", Finding: long}},
		Hypotheses: []HypothesisItem{{Claim: long, ConfirmBy: long}},
		ActionsTaken: []string{
			long,
		},
		Limitations: long,
		NextAction:  long,
		Confidence:  "high",
	}
	var buf bytes.Buffer
	require.NoError(t, renderWithWidth(&buf, r, false, 0))
	out := buf.String()

	// Every field stays unwrapped on its own line, and embedded blank lines are
	// preserved without trailing whitespace while continuation lines are indented.
	require.Contains(t, out, "  "+long+"\n\n  Second paragraph stays intact.\n")
	require.Contains(t, out, "    "+long+"\n")
	require.Contains(t, out, "  • "+long+"\n    Confirm by: "+long+"\n")
}

func TestRenderWithWidth_TTYWrapsAtTerminalWidth(t *testing.T) {
	long := "This is a deliberately long summary string that will definitely exceed the fifty-six character column width used for narrow terminal wrapping"
	r := FinalReport{
		Status:     StatusFindingsOnly,
		Summary:    long,
		NextAction: "investigate further",
		Confidence: "medium",
	}

	collectSummaryLines := func(out string) []string {
		var lines []string
		for _, line := range strings.Split(out, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" && strings.Contains(long, trimmed) {
				lines = append(lines, line)
			}
		}
		return lines
	}

	t.Run("60 columns wraps at 56 plus indent", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, renderWithWidth(&buf, r, false, 60))
		lines := collectSummaryLines(buf.String())
		require.Greater(t, len(lines), 1)
		for i, line := range lines {
			require.LessOrEqualf(t, utf8.RuneCountInString(line), 58, "line %d exceeds 58 cols: %q", i, line)
		}
		require.Contains(t, buf.String(), strings.Repeat("─", 60))
		var joined []string
		for _, line := range lines {
			joined = append(joined, strings.TrimSpace(line))
		}
		require.Equal(t, long, strings.Join(joined, " "))
	})

	t.Run("100 columns wraps wider than 60", func(t *testing.T) {
		var narrow, wide bytes.Buffer
		require.NoError(t, renderWithWidth(&narrow, r, false, 60))
		require.NoError(t, renderWithWidth(&wide, r, false, 100))
		narrowLines := collectSummaryLines(narrow.String())
		wideLines := collectSummaryLines(wide.String())
		require.Greater(t, len(wideLines), 1)
		require.Less(t, len(wideLines), len(narrowLines))
		for i, line := range wideLines {
			require.LessOrEqualf(t, utf8.RuneCountInString(line), 98, "line %d exceeds 98 cols: %q", i, line)
		}
		require.Contains(t, wide.String(), strings.Repeat("─", 100))
	})

	t.Run("tiny width clamps to minTermWidth", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, renderWithWidth(&buf, r, false, 20))
		lines := collectSummaryLines(buf.String())
		require.Greater(t, len(lines), 1)
		for i, line := range lines {
			require.LessOrEqualf(t, utf8.RuneCountInString(line), minTermWidth-2, "line %d exceeds clamped width: %q", i, line)
		}
	})

	t.Run("whitespace-only long line collapses cleanly", func(t *testing.T) {
		require.Equal(t, []string{""}, wrapLine(strings.Repeat(" ", 80), 40))
	})
}

func TestNormalizePlainText(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "h1 heading", in: "# Summary", want: "Summary"},
		{name: "h2 heading", in: "## Findings", want: "Findings"},
		{name: "h3 heading", in: "### Restarted pods", want: "Restarted pods"},
		{name: "h6 heading", in: "###### Deep detail", want: "Deep detail"},
		{name: "closing hashes stripped", in: "## Findings ###", want: "Findings"},
		{name: "indented heading stripped", in: "  ### Indented", want: "Indented"},
		{name: "seven hashes unchanged", in: "####### Not a heading", want: "####### Not a heading"},
		{name: "issue ref unchanged", in: "#1234 pod crash", want: "#1234 pod crash"},
		{name: "url anchor unchanged", in: "https://example.com/docs#section", want: "https://example.com/docs#section"},
		{name: "inline hashes unchanged", in: "Done. ### Next", want: "Done. ### Next"},
		{name: "heading with hash tag preserved", in: "## Service C# API", want: "Service C# API"},
		{name: "bold stripped", in: "**checkout-api** is crash-looping", want: "checkout-api is crash-looping"},
		{name: "bold heading stripped", in: "## **Key Findings**", want: "Key Findings"},
		{name: "bold inside inline code preserved", in: "Run `echo **raw**` and check **pod-a**", want: "Run `echo **raw**` and check pod-a"},
		{name: "bold wrapping inline code stripped", in: "**Crash-looping `checkout-api` restarted 3 times**", want: "Crash-looping `checkout-api` restarted 3 times"},
		{name: "bold directly around inline code stripped", in: "**`checkout-api`** failed", want: "`checkout-api` failed"},
		{name: "bold containing single asterisk stripped", in: "**a *b* c**", want: "a *b* c"},
		{name: "double backtick code span preserves bold", in: "Use ``echo `**raw**` `` and **pod-a**", want: "Use ``echo `**raw**` `` and pod-a"},
		{name: "unmatched backtick still strips bold", in: "See `unclosed **checkout-api**", want: "See `unclosed checkout-api"},
		{name: "spaced asterisks unchanged", in: "2 * 3 * 4 and ** spaced **", want: "2 * 3 * 4 and ** spaced **"},
		{name: "k8s names paths globs underscores preserved", in: "k8s_list_pods on default/api-*.svc.cluster.local __name__", want: "k8s_list_pods on default/api-*.svc.cluster.local __name__"},
		{name: "fenced code block preserves comments and bold", in: "## Before\n```bash\n# keep this comment intact\n**keep**\n```\n## After", want: "Before\n```bash\n# keep this comment intact\n**keep**\n```\nAfter"},
		{name: "tilde fence ignores mismatched closing fence", in: "~~~~\n# inside\n~~~\n~~~~\n## Outside", want: "~~~~\n# inside\n~~~\n~~~~\nOutside"},
		{name: "backtick info string with backtick is not a fence", in: "```inline``` **bold**", want: "```inline``` bold"},
		{name: "multiline with bullets and crlf", in: "## Overview\r\n\r\n- **api-0**: 3 restarts\r\n### Details\r\nAll healthy.", want: "Overview\n\n- api-0: 3 restarts\nDetails\nAll healthy."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, normalizePlainText(tc.in))
		})
	}
}

func TestRender_NormalizesSummaryInTextOnly(t *testing.T) {
	rawSummary := "## Overview\n\n**checkout-api** restarted 3 times in `default/checkout-api`."
	r := FinalReport{
		Status:     StatusFindingsOnly,
		Summary:    rawSummary,
		NextAction: "Inspect pod logs.",
		Confidence: "high",
	}

	var textBuf bytes.Buffer
	require.NoError(t, Render(&textBuf, r, false))
	textOut := textBuf.String()
	require.NotContains(t, textOut, "## Overview")
	require.NotContains(t, textOut, "**checkout-api**")
	require.Contains(t, textOut, "  Overview\n\n  checkout-api restarted 3 times in `default/checkout-api`.")

	var jsonBuf bytes.Buffer
	require.NoError(t, Render(&jsonBuf, r, true))
	var got FinalReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &got))
	require.Equal(t, rawSummary, got.Summary)
}

func TestNormalizePlainText_MultiLineBoldAndBoundaries(t *testing.T) {
	// Spanning two lines in the same paragraph strips both markers.
	got := normalizePlainText("**Pods affected:\ncheckout-api-0 and checkout-api-1**\nNext: check dashboards")
	require.Equal(t, "Pods affected:\ncheckout-api-0 and checkout-api-1\nNext: check dashboards", got)

	// Spanning across a blank line (separate paragraphs) does not pair.
	crossPara := "**unclosed paragraph one\n\nparagraph two**"
	require.Equal(t, crossPara, normalizePlainText(crossPara))

	// Unclosed bold in a heading does not pair with the following paragraph.
	headingUnclosed := "## **Heading\nbody**"
	require.Equal(t, "**Heading\nbody**", normalizePlainText(headingUnclosed))

	// Unmatched backtick runs still allow bold stripping in linear time.
	unmatchedTicks := "```a ``b `c **bold** text"
	require.Equal(t, "```a ``b `c bold text", normalizePlainText(unmatchedTicks))
}

func TestWrap_PreservesFencedCodeBlocksVerbatim(t *testing.T) {
	cmdLine := "  kubectl rollout restart deploy/checkout-api -n payments --context arn:aws:eks:us-east-1:123456789012:cluster/prod-eks-1"
	input := "Intro line that should wrap nicely when it exceeds the narrow body width.\n```bash\n" + cmdLine + "\n```\nClosing line."
	got := wrap(input, 40, "  ")
	require.Contains(t, got, "\n  ```bash\n  "+cmdLine+"\n  ```\n")
	require.Contains(t, got, "\n  Closing line.")
}
