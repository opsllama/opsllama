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

package integration

import (
	"context"
	"encoding/json"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

// TestRBACDeniedReturnsBlocked verifies that a service account without RBAC
// permissions causes read tools to surface OutcomeBlocked rather than leaking a
// raw Forbidden error. The unprivileged identity is supplied via client-go
// impersonation, so no token minting or extra fixtures are required.
func TestRBACDeniedReturnsBlocked(t *testing.T) {
	requireEnabled(t)

	if env.clients.RESTConfig == nil {
		t.Skip("no REST config available; cannot build impersonated client")
	}

	cfg := rest.CopyConfig(env.clients.RESTConfig)
	// Impersonate a service account identity that is granted no RBAC in the
	// cluster. The ServiceAccount object itself need not exist: RBAC authorizes
	// the impersonated *identity*, so any list/get it attempts is denied with
	// Forbidden regardless of whether a matching SA or RoleBinding is present.
	cfg.Impersonate = rest.ImpersonationConfig{
		UserName: "system:serviceaccount:" + testNamespace + ":opsllama-no-access",
	}

	restricted, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatalf("build impersonated client: %v", err)
	}

	deps := env.deps()
	deps.Kube = restricted

	out, execErr := k8stools.ListUnhealthyPodsTool{}.Execute(
		context.Background(),
		mustValidate(t, k8stools.ListUnhealthyPodsTool{}, map[string]any{"namespace": testNamespace}),
		deps,
	)
	if execErr != nil {
		t.Fatalf("execute returned transport error: %v", execErr)
	}
	if out.Outcome != tools.OutcomeBlocked {
		t.Fatalf("expected OutcomeBlocked for RBAC-denied SA, got outcome=%s summary=%s error=%s",
			out.Outcome, out.Summary, out.Error)
	}
}

// mustValidate validates raw args for a tool and fails the test if rejected.
func mustValidate(t *testing.T, tool tools.Tool, args any) any {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	parsed, env := tool.Validate(raw)
	if env != nil {
		t.Fatalf("%s validation rejected args: %s", tool.Name(), env.Summary)
	}
	return parsed
}
