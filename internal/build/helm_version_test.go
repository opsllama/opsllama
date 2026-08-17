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
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const (
	ciWorkflow           = ".github/workflows/ci.yml"
	chartReleaseWorkflow = ".github/workflows/chart-release.yaml"
	setupHelmAction      = "azure/setup-helm"
)

// ciHelmVersion returns the helm version ci.yml installs (checksum-verified)
// for the chart lint/template job.
func ciHelmVersion(t *testing.T) string {
	t.Helper()
	m := regexp.MustCompile(`HELM_VERSION:\s*(\S+)`).FindSubmatch(repoFile(t, ciWorkflow))
	require.Len(t, m, 2, "could not find HELM_VERSION in %s", ciWorkflow)
	return string(m[1])
}

// chartReleaseHelmVersion returns the version pinned on the setup-helm step of
// the chart-release workflow.
func chartReleaseHelmVersion(t *testing.T) string {
	t.Helper()
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string `yaml:"uses"`
				With struct {
					Version string `yaml:"version"`
				} `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(repoFile(t, chartReleaseWorkflow), &wf))
	for _, job := range wf.Jobs {
		for _, step := range job.Steps {
			if strings.HasPrefix(step.Uses, setupHelmAction) {
				return step.With.Version
			}
		}
	}
	t.Fatalf("no %s step found in %s", setupHelmAction, chartReleaseWorkflow)
	return ""
}

// TestHelmVersion_ChartReleaseMatchesCI keeps the helm that packages and pushes
// a chart identical to the helm that lints and templates it in CI.
//
// azure/setup-helm defaults its version input to "latest", so an unpinned step
// silently tracks upstream. That is load-bearing for this pipeline: the push
// step parses helm's "Digest:" output to select the manifest digest cosign
// signs, and the publish guard keys off `helm pull` exit codes. A drift between
// the two workflows would mean CI validates a chart with one helm while the
// release pipeline publishes it with another.
func TestHelmVersion_ChartReleaseMatchesCI(t *testing.T) {
	t.Parallel()

	pinned := chartReleaseHelmVersion(t)
	require.NotEmpty(t, pinned,
		"%s does not pin a helm version; azure/setup-helm then defaults to \"latest\" "+
			"and the release pipeline tracks upstream helm without review", chartReleaseWorkflow)

	require.Equal(t, ciHelmVersion(t), pinned,
		"helm pinned in %s must match HELM_VERSION in %s, so the helm that packages a "+
			"chart is the one that linted it", chartReleaseWorkflow, ciWorkflow)
}
