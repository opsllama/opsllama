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

package tools_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

func TestAnnotatedTools_MaxOutputHint(t *testing.T) {
	require.Equal(t, tools.OutputHintCategoryLog, tools.MaxOutputHint(k8stools.GetPodLogsTool{}))
	require.Equal(t, tools.OutputHintCategoryTruncated, tools.MaxOutputHint(k8stools.DescribeNodeTool{}))
	require.Equal(t, tools.OutputHintCategoryTruncated, tools.MaxOutputHint(cwtools.GetMetricTool{}))
}
