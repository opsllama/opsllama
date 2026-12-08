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

package k8s_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/opsllama/opsllama/internal/tools"
	k8stools "github.com/opsllama/opsllama/internal/tools/k8s"
)

func runOverview(t *testing.T, kube *fake.Clientset) tools.Envelope {
	t.Helper()
	tool := k8stools.ClusterOverviewTool{}
	args, failEnv := tool.Validate([]byte(`{"namespace":"payments"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, makeDeps(kube))
	require.NoError(t, err)
	return env
}

// A read-only identity often cannot list nodes at cluster scope. The overview
// must still return what it could read and say what it could not.
func TestClusterOverview_ForbiddenNodesReturnsPartialOverview(t *testing.T) {
	kube := fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api-0", Namespace: "payments"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	})
	kube.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "nodes"}, "", errors.New("cannot list nodes at the cluster scope"))
	})

	env := runOverview(t, kube)
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "PARTIAL: could not read nodes")
	require.Contains(t, env.Summary, "unknown, not zero")

	var overview k8stools.ClusterOverview
	require.NoError(t, json.Unmarshal(env.Data, &overview))
	require.Equal(t, map[string]string{"nodes": "forbidden (HTTP 403)"}, overview.Unavailable)
	require.Equal(t, 1, overview.Pods.TotalCount, "readable sections are still returned")
}

func TestClusterOverview_EverythingForbiddenIsBlocked(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("list", "*", func(a k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: a.GetResource().Resource}, "", errors.New("no access"))
	})
	env := runOverview(t, kube)
	require.Equal(t, tools.OutcomeBlocked, env.Outcome)
}

// A 401 means the identity was not authenticated at all, so nothing in the
// overview can be trusted and it fails as a whole.
func TestClusterOverview_UnauthorizedFailsWhole(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewUnauthorized("Unauthorized")
	})
	env := runOverview(t, kube)
	require.Equal(t, tools.OutcomeBlocked, env.Outcome)
	require.Empty(t, env.Data)
}

func TestClusterOverview_NoUnavailableFieldWhenAllReadable(t *testing.T) {
	env := runOverview(t, fake.NewSimpleClientset())
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.NotContains(t, env.Summary, "PARTIAL")
	require.NotContains(t, string(env.Data), "unavailable")
}
