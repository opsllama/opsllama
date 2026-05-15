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

package clients

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeKubePath(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"/api/v1/namespaces/default/pods/my-pod-abc123", "/api/v1/namespaces/{namespace}/pods/{name}"},
		{"/api/v1/namespaces/default/pods", "/api/v1/namespaces/{namespace}/pods"},
		{"/api/v1/nodes/node-1", "/api/v1/nodes/{name}"},
		{"/api/v1/nodes", "/api/v1/nodes"},
		{"/apis/argoproj.io/v1alpha1/namespaces/argocd/applications/prod-app", "/apis/argoproj.io/v1alpha1/namespaces/{namespace}/applications/{name}"},
		{"/apis/argoproj.io/v1alpha1/namespaces/argocd/applications", "/apis/argoproj.io/v1alpha1/namespaces/{namespace}/applications"},
		{"/apis/kustomize.toolkit.fluxcd.io/v1/kustomizations", "/apis/kustomize.toolkit.fluxcd.io/v1/kustomizations"},
		{"/healthz", "/healthz"},
		{"", ""},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, normalizeKubePath(tc.input), "input: %s", tc.input)
	}
}
