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

package k8s

import "github.com/devops-thiago/opsllama/internal/tools"

// Compile-time checks that every k8s tool implements tools.Tool.
var (
	_ tools.Tool = ClusterOverviewTool{}
	_ tools.Tool = ListUnhealthyPodsTool{}
	_ tools.Tool = ListRestartedPodsTool{}
	_ tools.Tool = GetPodTool{}
	_ tools.Tool = GetPodLogsTool{}
	_ tools.Tool = TopNodesTool{}
	_ tools.Tool = TopPodsTool{}
	_ tools.Tool = RolloutRestartTool{}
	_ tools.Tool = WatchRolloutStatusTool{}
	_ tools.Tool = ListNodesTool{}
	_ tools.Tool = DescribeNodeTool{}
	_ tools.Tool = GetNodeEventsTool{}
	_ tools.Tool = RolloutUndoTool{}
	_ tools.Tool = GetPodEventsTool{}
	_ tools.Tool = ListWarningEventsTool{}
	_ tools.Tool = GetPodRestartEvidenceTool{}
	_ tools.Tool = PollOperationTool{}
	_ tools.Tool = GetWorkloadStatusTool{}
	_ tools.Tool = ListFailingWorkloadsTool{}
	_ tools.Tool = GetResourceQuotasTool{}
	_ tools.Tool = ListPendingPVCsTool{}
	_ tools.Tool = CheckEndpointsTool{}
)
