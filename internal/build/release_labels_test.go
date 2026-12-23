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

package build_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	releasePleaseConfig = "release-please-config.json"
	releaseOverrideFlow = ".github/workflows/release-override.yaml"
	goreleaserFlow      = ".github/workflows/goreleaser.yaml"
)

var (
	lineContinuationRE = regexp.MustCompile(`\\\r?\n[ \t]*`)
	releaseCreateLabRE = regexp.MustCompile(`(?:^|[^-])--label\s+"([^"]+)"`)
	releaseUpdateLabRE = regexp.MustCompile(`--add-label\s+"([^"]+)"`)
	gitLocalCommitRE   = regexp.MustCompile(`\bgit\s+(?:commit|push)\b`)
	fileMutationRE     = regexp.MustCompile(`(?:sed\s+-i|\bmv\b|\bcp\b|\btee\b|>>?)[^\n]*(?:internal/build/version\.go|charts/opsllama/Chart\.yaml|\.release-please-manifest\.json|CHANGELOG\.md)`)
)

func repoFile(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(rel))) //nolint:gosec // G304: fixed repo-relative paths
	require.NoErrorf(t, err, "reading %s", rel)
	return b
}

// configuredReleaseLabels returns the labels release-please uses to identify
// release PRs. release-please reads config["label"] as a comma-separated string
// (src/manifest.ts: labels: config['label']?.split(',')) — note the singular
// key and the string form; an array under "labels" is silently ignored and the
// DEFAULT_LABELS fallback applies instead.
func configuredReleaseLabels(t *testing.T) []string {
	t.Helper()
	var cfg struct {
		Label string `json:"label"`
	}
	require.NoError(t, json.Unmarshal(repoFile(t, releasePleaseConfig), &cfg))
	require.NotEmpty(t, cfg.Label, `release-please-config.json must set "label"`)
	return strings.Split(cfg.Label, ",")
}

// overrideWorkflowCode returns the concatenated shell code (with comments
// stripped and backslash line continuations joined) from all run steps in the
// release-override workflow.
func overrideWorkflowCode(t *testing.T) string {
	t.Helper()
	doc := loadWorkflow(t, releaseOverrideFlow)
	job, ok := doc.Jobs["override"]
	require.Truef(t, ok, "job \"override\" not found in %s", releaseOverrideFlow)

	var b strings.Builder
	for _, s := range job.Steps {
		if s.Run != "" {
			b.WriteString(stripShellComments(s.Run))
			b.WriteByte('\n')
		}
	}
	return lineContinuationRE.ReplaceAllString(b.String(), " ")
}

func collectLabelArgs(re *regexp.Regexp, code string) []string {
	var out []string
	for _, m := range re.FindAllStringSubmatch(code, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestReleaseLabels_ReleasePleaseConfig pins the release-please label
// configuration: non-empty, free of surrounding whitespace around commas, and
// containing both "release" and "autorelease: pending".
func TestReleaseLabels_ReleasePleaseConfig(t *testing.T) {
	t.Parallel()

	configured := configuredReleaseLabels(t)

	// release-please splits the config value on "," without trimming, so a space
	// after a comma would produce a label like " autorelease: pending" that never
	// matches the PR's actual label. Keep the value free of stray whitespace.
	for _, l := range configured {
		require.Equal(t, strings.TrimSpace(l), l,
			"label %q in %s has surrounding whitespace; release-please splits on \",\" "+
				"without trimming, so it would never match the PR's real label", l, releasePleaseConfig)
	}

	require.Contains(t, configured, "release",
		"release-please PRs must carry the release label")
	require.Contains(t, configured, "autorelease: pending",
		"release-please's release phase keys off this label; without it a merged "+
			"release PR is invisible and no tag is cut")
}

// TestReleaseOverride_DelegatesViaReleaseAs enforces the delegation contract
// between release-override.yaml and release-please: the override workflow opens
// a server-side signed empty-commit PR carrying a Release-As trailer and the
// "release" label only, leaving release-please to own the release PR branch,
// version/changelog mutations, and "autorelease: pending" label.
func TestReleaseOverride_DelegatesViaReleaseAs(t *testing.T) {
	t.Parallel()

	code := overrideWorkflowCode(t)

	t.Run("emits Release-As trailer", func(t *testing.T) {
		t.Parallel()
		require.Contains(t, code, "Release-As:",
			"%s must emit a Release-As trailer so release-please owns the release", releaseOverrideFlow)
	})

	t.Run("uses Git Data API instead of local git commit/push", func(t *testing.T) {
		t.Parallel()
		require.Contains(t, code, "git/commits",
			"%s must create commits via the GitHub Git Data API so GitHub signs them", releaseOverrideFlow)
		require.NotRegexp(t, gitLocalCommitRE, code,
			"%s must not run local git commit or git push (unsigned commits violate required_signatures)", releaseOverrideFlow)
	})

	t.Run("omits autorelease pending label and applies release label consistently", func(t *testing.T) {
		t.Parallel()
		created := collectLabelArgs(releaseCreateLabRE, code)
		updated := collectLabelArgs(releaseUpdateLabRE, code)
		require.Equal(t, []string{"release"}, created,
			"%s create path must apply only the \"release\" label", releaseOverrideFlow)
		require.Equal(t, []string{"release"}, updated,
			"%s update path must apply only the \"release\" label", releaseOverrideFlow)
		require.NotContains(t, code, "autorelease: pending",
			"%s must not apply \"autorelease: pending\"; release-please owns that label", releaseOverrideFlow)
	})

	t.Run("does not use legacy manual branch prefix", func(t *testing.T) {
		t.Parallel()
		require.NotContains(t, code, "release-please--manual--",
			"%s must not use the legacy release-please--manual-- branch prefix", releaseOverrideFlow)
	})

	t.Run("does not manually mutate release-owned files", func(t *testing.T) {
		t.Parallel()
		require.NotRegexp(t, fileMutationRE, code,
			"%s must delegate file mutations to release-please instead of editing them directly", releaseOverrideFlow)
	})

	t.Run("looks up open PR via REST pulls API", func(t *testing.T) {
		t.Parallel()
		require.Contains(t, code, "repos/${REPO}/pulls",
			"%s must look up open PRs via repos/${REPO}/pulls to avoid search tokenization of slashed branches", releaseOverrideFlow)
		require.NotContains(t, code, "gh pr list",
			"%s must not use gh pr list --head for slashed branch names", releaseOverrideFlow)
	})
}

// TestGoreleaser_ReleaseSummaryMatchesReleasePleaseBranch pins goreleaser's PR
// lookup filter to release-please's branch prefix so override releases (which
// delegate to release-please) receive the release summary comment automatically.
func TestGoreleaser_ReleaseSummaryMatchesReleasePleaseBranch(t *testing.T) {
	t.Parallel()

	doc := loadWorkflow(t, goreleaserFlow)
	job, ok := doc.Jobs["goreleaser"]
	require.Truef(t, ok, "job \"goreleaser\" not found in %s", goreleaserFlow)

	idx := findStepIndex(job.Steps, func(s workflowStep) bool {
		return s.Name == "Post release summary to release-please PR"
	})
	require.GreaterOrEqualf(t, idx, 0, "release summary step not found in %s", goreleaserFlow)

	code := stripShellComments(job.Steps[idx].Run)
	require.Contains(t, code, `startswith("release-please--branches--")`,
		"%s must match release-please's release-please--branches-- PR prefix", goreleaserFlow)
}
