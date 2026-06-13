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

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestOkEnvelopeRaw_Truncated(t *testing.T) {
	raw := json.RawMessage(`[{"namespace":"default","regarding":"Pod/mypod","reason":"BackOff","note":"long event note","type":"Warning","count":1}]`)
	env := okEnvelopeRaw(raw, "1 event(s)", 10)
	require.True(t, env.Truncated)
	require.Contains(t, env.Summary, "truncated")
	require.Equal(t, tools.OutcomeOK, env.Outcome)
}
