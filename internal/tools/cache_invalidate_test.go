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

package tools

import "testing"

func TestInvalidatesToolCache(t *testing.T) {
	if !InvalidatesToolCache("k8s_rollout_restart") {
		t.Fatal("k8s_rollout_restart should invalidate cache")
	}
	if !InvalidatesToolCache("helm_rollback") {
		t.Fatal("helm_rollback should invalidate cache")
	}
	if !InvalidatesToolCache("k8s_rollout_undo") {
		t.Fatal("k8s_rollout_undo should invalidate cache")
	}
	if InvalidatesToolCache("k8s_get_pod") {
		t.Fatal("read-only tools must not invalidate cache")
	}
}
