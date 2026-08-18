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

// overridePRLabels returns the labels the manual override workflow applies to
// the release PR it opens. The workflow calls `gh pr create --label ...`
// directly rather than using a create-pull-request action, so the labels are
// read from that invocation.
func overridePRLabels(t *testing.T) []string {
	t.Helper()
	body := string(repoFile(t, releaseOverrideFlow))

	// The workflow labels the PR on two paths: `gh pr create --label` when
	// opening it, and `gh pr edit --add-label` when updating an existing one on
	// a re-run. Both must carry the full set -- release-please matches merged
	// release PRs by label, so an update that drops them merges without ever
	// cutting a tag. Collected separately and compared, so a fix applied to only
	// one path fails here.
	createRE := regexp.MustCompile(`(?:^|[^-])--label\s+"([^"]+)"`)
	updateRE := regexp.MustCompile(`--add-label\s+"([^"]+)"`)

	collect := func(re *regexp.Regexp) []string {
		var out []string
		for _, m := range re.FindAllStringSubmatch(body, -1) {
			out = append(out, m[1])
		}
		return out
	}
	created, updated := collect(createRE), collect(updateRE)

	require.NotEmpty(t, created,
		"no `--label \"...\"` arguments found in %s; if the PR is no longer created "+
			"with the gh CLI, update this helper to read wherever the labels now live",
		releaseOverrideFlow)
	require.ElementsMatch(t, created, updated,
		"the labels applied when creating the release PR must also be re-asserted when "+
			"updating an existing one (`gh pr edit --add-label`) in %s; otherwise a re-run "+
			"leaves an unlabelled PR that release-please will not recognise on merge",
		releaseOverrideFlow)

	return created
}

// TestReleaseLabels_OverrideMatchesReleasePleaseConfig pins the invariant the PR
// description promises: the manual override workflow must label its PR with
// exactly the labels release-please is configured to recognise.
//
// release-please identifies merged release PRs *by their labels*. If the
// override's labels drift from the config, the override PR merges and no tag is
// ever cut — .release-please-manifest.json then sits ahead of the real tags and
// the next automated run skips the intended version. The failure is silent:
// nothing errors, the release simply never happens.
func TestReleaseLabels_OverrideMatchesReleasePleaseConfig(t *testing.T) {
	t.Parallel()

	configured := configuredReleaseLabels(t)
	override := overridePRLabels(t)

	require.ElementsMatch(t, configured, override,
		"labels in %s must match those applied by %s; release-please matches merged "+
			"release PRs on these labels, and a mismatch means no tag is ever cut",
		releasePleaseConfig, releaseOverrideFlow)

	// release-please splits the config value on "," without trimming, so a space
	// after a comma would produce a label like " autorelease: pending" that never
	// matches the PR's actual label. Keep the value free of stray whitespace.
	for _, l := range configured {
		require.Equal(t, strings.TrimSpace(l), l,
			"label %q in %s has surrounding whitespace; release-please splits on \",\" "+
				"without trimming, so it would never match the PR's real label", l, releasePleaseConfig)
	}

	require.Contains(t, configured, "autorelease: pending",
		"release-please's release phase keys off this label; without it a merged "+
			"release PR is invisible and no tag is cut")
}
