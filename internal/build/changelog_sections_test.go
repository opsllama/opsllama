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

// visibleConfigSections returns the non-hidden changelog sections from
// release-please-config.json as "type|Title", in declaration order. These are
// the sections release-please renders for an automated release.
func visibleConfigSections(t *testing.T) []string {
	t.Helper()
	var cfg struct {
		ChangelogSections []struct {
			Type    string `json:"type"`
			Section string `json:"section"`
			Hidden  bool   `json:"hidden"`
		} `json:"changelog-sections"`
	}
	require.NoError(t, json.Unmarshal(repoFile(t, releasePleaseConfig), &cfg))
	require.NotEmpty(t, cfg.ChangelogSections, "config declares no changelog-sections")

	var out []string
	for _, s := range cfg.ChangelogSections {
		if !s.Hidden {
			out = append(out, s.Type+"|"+s.Section)
		}
	}
	return out
}

// overrideScriptSections returns the "type|Title" pairs listed in the override
// workflow's SECTIONS heredoc, which drives its changelog generation.
func overrideScriptSections(t *testing.T) []string {
	t.Helper()
	body := string(repoFile(t, releaseOverrideFlow))
	m := regexp.MustCompile(`(?s)<<'SECTIONS'\n(.*?)\n\s*SECTIONS`).FindStringSubmatch(body)
	require.Len(t, m, 2, "could not find the SECTIONS heredoc in %s", releaseOverrideFlow)

	var out []string
	for _, line := range strings.Split(m[1], "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// TestChangelogSections_OverrideMatchesReleasePleaseConfig keeps the manual
// override's changelog identical in shape to release-please's.
//
// The workflow header promises the override opens "a release PR with the same
// content release-please produces". It originally emitted only Features and Bug
// Fixes while the config declared six visible sections, so a release whose
// commit range held only perf/revert/docs/build produced a bare "_Manual
// release_" note with those commits silently dropped from the notes.
//
// Nothing else couples the shell heredoc to the JSON config, so without this
// test the two drift apart the moment a section is added or renamed.
func TestChangelogSections_OverrideMatchesReleasePleaseConfig(t *testing.T) {
	t.Parallel()

	require.Equal(t, visibleConfigSections(t), overrideScriptSections(t),
		"the SECTIONS list in %s must match the non-hidden changelog-sections in %s, "+
			"in the same order and with the same titles, so a manual release reads the "+
			"same as an automated one", releaseOverrideFlow, releasePleaseConfig)
}
