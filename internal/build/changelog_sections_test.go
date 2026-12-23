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
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var changelogWriteRE = regexp.MustCompile(`(?:sed\s+-i|\bmv\b|\bcp\b|\btee\b|>>?)[^\n]*CHANGELOG\.md`)

// TestChangelogSections_ReleasePleaseConfigValid validates the
// changelog-sections declaration in release-please-config.json and ensures
// release-override.yaml no longer duplicates changelog generation.
func TestChangelogSections_ReleasePleaseConfigValid(t *testing.T) {
	t.Parallel()

	var cfg struct {
		ChangelogSections []struct {
			Type    string `json:"type"`
			Section string `json:"section"`
			Hidden  bool   `json:"hidden"`
		} `json:"changelog-sections"`
	}
	require.NoError(t, json.Unmarshal(repoFile(t, releasePleaseConfig), &cfg))
	require.NotEmpty(t, cfg.ChangelogSections, "config declares no changelog-sections")

	seen := make(map[string]bool, len(cfg.ChangelogSections))
	visible := make(map[string]bool, len(cfg.ChangelogSections))
	for _, s := range cfg.ChangelogSections {
		require.NotEmpty(t, strings.TrimSpace(s.Type), "changelog section type must not be empty")
		require.NotEmpty(t, strings.TrimSpace(s.Section), "changelog section title for %q must not be empty", s.Type)
		require.Falsef(t, seen[s.Type], "duplicate changelog section type %q in %s", s.Type, releasePleaseConfig)
		seen[s.Type] = true
		if !s.Hidden {
			visible[s.Type] = true
		}
	}

	require.True(t, visible["feat"], "feat changelog section must be present and visible")
	require.True(t, visible["fix"], "fix changelog section must be present and visible")

	code := overrideWorkflowCode(t)
	require.NotContains(t, code, "<<'SECTIONS'",
		"%s must not duplicate changelog generation via a SECTIONS heredoc", releaseOverrideFlow)
	require.NotRegexp(t, changelogWriteRE, code,
		"%s must not write to CHANGELOG.md; release-please owns changelog generation", releaseOverrideFlow)
}
