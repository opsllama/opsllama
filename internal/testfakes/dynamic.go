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

package testfakes

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// DynamicDeps builds a tools.Deps backed by a fake dynamic client that lists the
// given GVR as listKind. maxItems caps the tool output item count. It is the
// shared construction used by CRD-backed tool tests (karpenter, keda, ...).
func DynamicDeps(gvr schema.GroupVersionResource, listKind string, maxItems int, objs ...runtime.Object) tools.Deps {
	s := runtime.NewScheme()
	s.AddKnownTypeWithName(
		schema.GroupVersionKind{Group: gvr.Group, Version: gvr.Version, Kind: listKind},
		&unstructured.UnstructuredList{},
	)
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		s,
		map[schema.GroupVersionResource]string{gvr: listKind},
		objs...,
	)
	return tools.Deps{
		Dynamic: dc,
		Limits:  tools.Limits{MaxToolBytes: 1024 * 1024, MaxItems: maxItems},
	}
}
