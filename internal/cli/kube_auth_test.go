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

package cli

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/config"
)

func kubeWithNamespaceListError(err error) *clients.KubeClients {
	cs := fake.NewClientset()
	if err != nil {
		cs.PrependReactor("list", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, err
		})
	}
	return &clients.KubeClients{Kube: cs}
}

func TestVerifyKubeAuth(t *testing.T) {
	nsGR := schema.GroupResource{Resource: "namespaces"}
	cases := []struct {
		name      string
		listErr   error
		wantErr   string
		wantWarns bool
	}{
		{name: "authenticated and allowed"},
		{name: "authenticated but forbidden", listErr: k8serrors.NewForbidden(nsGR, "", errors.New("no rbac"))},
		{name: "unauthorized", listErr: k8serrors.NewUnauthorized("Unauthorized"), wantErr: "HTTP 401"},
		{name: "network error is only logged", listErr: errors.New("dial tcp: connection refused"), wantWarns: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
			all := map[string]*clients.KubeClients{"prod": kubeWithNamespaceListError(tc.listErr)}

			err := verifyKubeAuth(context.Background(), all, logger)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.ErrorContains(t, err, `prod`)
				require.ErrorContains(t, err, "access entry")
				return
			}
			require.NoError(t, err)
			if tc.wantWarns {
				require.Contains(t, buf.String(), "could not verify Kubernetes authentication")
			} else {
				require.Empty(t, buf.String())
			}
		})
	}
}

func TestVerifyKubeAuth_SkipsNilClientsAndNamesCurrentContext(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	all := map[string]*clients.KubeClients{
		"skip": nil,
		"":     kubeWithNamespaceListError(k8serrors.NewUnauthorized("Unauthorized")),
	}
	err := verifyKubeAuth(context.Background(), all, logger)
	require.ErrorContains(t, err, "current context")
}

func TestConnectKubernetes_StopsOnUnauthorized(t *testing.T) {
	prev := newInClusterKubeClients
	t.Cleanup(func() { newInClusterKubeClients = prev })
	newInClusterKubeClients = func() (*clients.KubeClients, error) {
		return kubeWithNamespaceListError(k8serrors.NewUnauthorized("Unauthorized")), nil
	}

	_, _, err := connectKubernetes(context.Background(), &config.Config{}, slog.New(slog.DiscardHandler))
	require.ErrorContains(t, err, "HTTP 401")
}
