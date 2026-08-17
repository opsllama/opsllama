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

package registry_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/registry"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// defaultRuntimeLimits mirrors the Limits the CLI builds for a real run
// (internal/cli/root.go). Keep in sync if those defaults change.
func defaultRuntimeLimits() tools.Limits {
	budget := guard.DefaultBudget()
	return tools.Limits{
		MaxToolBytes: max(budget.MaxToolBytes/10, 64*1024),
		MaxLogBytes:  256 * 1024,
		MaxItems:     100,
	}
}

// TestMaxOutputHints_AdmissibleUnderDefaultBudget pins the invariant that broke
// in #461: a tool's declared output hint is reserved up front by
// Budget.TryReserveToolBytes, so a hint larger than MaxToolBytes can never be
// satisfied and permanently disables the tool. That failure is silent — the run
// completes and reports findings, with the tool skipped as "budget_exhausted".
//
// k8s_get_pod_logs regressed this way: its hint was 3,599,208 bytes against a
// 524,288-byte budget (6.9x), so container logs were unavailable on exactly the
// CrashLoopBackOff diagnoses that need them most.
//
// Every gate is enabled so the full tool surface is covered, not just the
// ungated subset.
func TestMaxOutputHints_AdmissibleUnderDefaultBudget(t *testing.T) {
	t.Parallel()

	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{
		EnableRolloutRestart: true, EnableRolloutUndo: true, EnableHelmRollback: true,
		EnableArgoCD: true, EnableFlux: true, EnableKEDA: true, EnableKarpenter: true,
		EnablePrometheus: true, EnableDatadog: true, EnableNewRelic: true,
		EnableCloudWatch: true, EnableRDS: true, EnableSQS: true, EnableElastiCache: true,
		EnableEC2: true, EnableECS: true, EnableOpenSearch: true, EnableMSK: true,
		EnableLambda: true,
	})

	deps := tools.Deps{Limits: defaultRuntimeLimits()}
	maxToolBytes := guard.DefaultBudget().MaxToolBytes
	require.Positive(t, maxToolBytes, "default budget must cap tool bytes")

	all := reg.All()
	require.NotEmpty(t, all, "registry must expose tools")

	for _, tool := range all {
		hint := tools.EffectiveMaxOutputHint(tool, deps)
		if hint == 0 {
			continue // no declared bound; governed by post-execution accounting
		}
		require.LessOrEqualf(t, hint, maxToolBytes,
			"tool %q declares a max-output hint of %d bytes, which exceeds the entire "+
				"default tool budget of %d bytes. TryReserveToolBytes can never satisfy it, "+
				"so the tool is skipped on every call (see #461). Size the hint to the cap "+
				"the tool actually enforces and let Budget.AddToolBytes handle overflow.",
			tool.Name(), hint, maxToolBytes)
	}
}
