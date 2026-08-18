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
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// allowedActionOwners mirrors the allow-list GitHub enforces on this repository
// (Settings > Actions: allowed_actions=selected, github_owned_allowed=true,
// verified_allowed=true, patterns_allowed=[]). An action outside it is rejected
// before the run starts, surfacing as a startup_failure with no logs and no
// jobs — a confusing failure this test turns into a normal test failure.
//
// Owners are limited to devops-thiago, GitHub itself, and Marketplace-verified
// creators. Notably absent: golang and golangci. Both publish the canonical
// action for their own tool, but neither is a verified creator, so
// golangci/golangci-lint-action and golang/govulncheck-action are blocked.
// Both tools are installed with `go install` at a pinned version instead, which
// the Go checksum database verifies.
var allowedActionOwners = map[string]string{
	"devops-thiago": "repository owner",
	"actions":       "GitHub official",
	"github":        "GitHub official",
	"azure":         "verified (Microsoft)",
	"sigstore":      "verified (Sigstore)",
	"googleapis":    "verified (Google)",
	"codecov":       "verified (Codecov)",
	"SonarSource":   "verified (Sonar)",
	"docker":        "verified (Docker)",
	"aws-actions":   "verified (AWS)",
}

// repoOwner is the only owner permitted to publish reusable workflows used here.
const repoOwner = "devops-thiago"

var (
	usesRE = regexp.MustCompile(`(?m)^\s*(?:-\s+)?uses:\s*(\S+)`)
	shaRE  = regexp.MustCompile(`@[0-9a-f]{40}$`)
)

// TestWorkflowActions_PinnedAndAllowed enforces the repository policy that every
// workflow action is SHA-pinned and comes from GitHub or a verified vendor.
//
// SHA pinning is what makes an action's contents immutable: a tag or branch can
// be moved by its owner at any time, so a tag-pinned action is a standing
// arbitrary-code-execution hole in CI. The owner allow-list keeps that trust
// anchored to parties who already ship the tool being run.
//
// Local actions (./...) are exempt. Reusable workflows are checked against the
// stricter owner-only rule rather than the action allow-list.
func TestWorkflowActions_PinnedAndAllowed(t *testing.T) {
	t.Parallel()

	dir := filepath.Join("..", "..", ".github", "workflows")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err, "reading %s", dir)

	checked := 0
	for _, e := range entries {
		if e.IsDir() || (!strings.HasSuffix(e.Name(), ".yml") && !strings.HasSuffix(e.Name(), ".yaml")) {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, e.Name())) //nolint:gosec // G304: fixed repo-relative path
		require.NoError(t, err)

		for _, m := range usesRE.FindAllStringSubmatch(string(body), -1) {
			ref := m[1]
			if strings.HasPrefix(ref, "./") {
				continue // local composite action
			}
			checked++

			// Reusable workflows (owner/repo/.github/workflows/x.yml@ref) are held
			// to a stricter rule than actions: they must come from a repository
			// owned by devops-thiago, with no allowance for GitHub-owned or
			// Marketplace-verified publishers. This test previously exempted
			// slsa-framework on the assumption its generator self-verifies, and
			// that exemption is exactly why a blocked reusable workflow reached
			// main and broke the Release pipeline at startup.
			if strings.Contains(ref, "/.github/workflows/") {
				require.Truef(t, strings.HasPrefix(ref, repoOwner+"/"),
					"%s: reusable workflow %q is not owned by %s. GitHub allows reusable "+
						"workflows only from the repository owner -- being GitHub-owned or "+
						"Marketplace-verified does not qualify -- and rejects the run at "+
						"startup. Inline the job or use an allowed action instead.",
					e.Name(), ref, repoOwner)
				continue
			}

			require.Regexpf(t, shaRE, ref,
				"%s: action %q is not pinned to a full 40-character commit SHA. A tag or "+
					"branch can be moved by its owner, so a tag-pinned action can execute "+
					"arbitrary code in CI at any time.", e.Name(), ref)

			owner := strings.SplitN(strings.SplitN(ref, "@", 2)[0], "/", 2)[0]
			_, ok := allowedActionOwners[owner]
			require.Truef(t, ok,
				"%s: action %q is from owner %q, which is not the repository owner, GitHub, "+
					"or a Marketplace-verified creator. GitHub rejects it before the run starts "+
					"(startup_failure, no logs, no jobs). Install the tool directly instead "+
					"(e.g. `go install ...@version`, or the gh CLI), or widen both this list and "+
					"the repository's patterns_allowed together.",
				e.Name(), ref, owner)
		}
	}
	require.Positive(t, checked, "no actions found to check — the regex or path is wrong")
	t.Logf("checked %d action references", checked)
}
