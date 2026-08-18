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

// allowedActionOwners are the owners this repository permits in workflows:
// GitHub itself, plus vendors publishing the canonical action for their own
// tool. Anything else is a third-party action and is not allowed.
var allowedActionOwners = map[string]string{
	"actions":     "GitHub official",
	"github":      "GitHub official",
	"azure":       "vendor (Microsoft)",
	"sigstore":    "vendor (Sigstore)",
	"googleapis":  "vendor (Google)",
	"golang":      "vendor (Go team)",
	"golangci":    "vendor (golangci-lint)",
	"codecov":     "vendor (Codecov)",
	"SonarSource": "vendor (Sonar)",
	"docker":      "vendor (Docker)",
	"aws-actions": "vendor (AWS)",
}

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
// Local actions (./...) and reusable workflows pinned by tag for policy reasons
// (SLSA generators require a tag) are exempt and listed explicitly.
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
			// SLSA's reusable workflow must be tag-pinned; it verifies itself.
			if strings.HasPrefix(ref, "slsa-framework/") {
				continue
			}
			checked++

			require.Regexpf(t, shaRE, ref,
				"%s: action %q is not pinned to a full 40-character commit SHA. A tag or "+
					"branch can be moved by its owner, so a tag-pinned action can execute "+
					"arbitrary code in CI at any time.", e.Name(), ref)

			owner := strings.SplitN(strings.SplitN(ref, "@", 2)[0], "/", 2)[0]
			_, ok := allowedActionOwners[owner]
			require.Truef(t, ok,
				"%s: action %q is from owner %q, which is not GitHub-official or a verified "+
					"vendor. Use an allowed action, invoke the tool directly (e.g. the gh CLI), "+
					"or add the owner to allowedActionOwners with a justification.",
				e.Name(), ref, owner)
		}
	}
	require.Positive(t, checked, "no actions found to check — the regex or path is wrong")
	t.Logf("checked %d action references", checked)
}
