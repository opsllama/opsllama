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

// cacheInvalidatingTools lists operational tools whose execution may change
// cluster or release state. The agent tool-result cache is cleared entirely
// when any of these run so subsequent reads cannot return stale data.
var cacheInvalidatingTools = map[string]struct{}{
	"helm_rollback":       {},
	"k8s_rollout_restart": {},
	"k8s_rollout_undo":    {},
}

// InvalidatesToolCache reports whether executing toolName may mutate external
// state and therefore requires clearing the per-run tool output cache.
func InvalidatesToolCache(toolName string) bool {
	_, ok := cacheInvalidatingTools[toolName]
	return ok
}
