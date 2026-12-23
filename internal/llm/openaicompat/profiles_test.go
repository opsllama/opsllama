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

package openaicompat

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProfileByName(t *testing.T) {
	t.Parallel()

	p, err := ProfileByName("vllm")
	require.NoError(t, err)
	require.Equal(t, "vllm", p.Name)
	require.Equal(t, "http://localhost:8000", p.DefaultHost)
	require.Equal(t, ThinkModeChatTemplateKwargs, p.ThinkMode)
	require.True(t, p.SupportsTopK)
	require.False(t, p.SupportsRepeatPenalty)
	require.Contains(t, p.ToolSupportHint, "--enable-auto-tool-choice")

	pUpper, err := ProfileByName("VLLM")
	require.NoError(t, err)
	require.Equal(t, ProfileVLLM, pUpper)

	lc, err := ProfileByName("llamacpp")
	require.NoError(t, err)
	require.Equal(t, "llamacpp", lc.Name)
	require.Equal(t, "http://localhost:8080", lc.DefaultHost)
	require.Equal(t, ThinkModeChatTemplateKwargs, lc.ThinkMode)
	require.True(t, lc.SupportsTopK)
	require.True(t, lc.SupportsRepeatPenalty)
	require.Contains(t, lc.ToolSupportHint, "--jinja")

	lcMixed, err := ProfileByName("LlamaCpp")
	require.NoError(t, err)
	require.Equal(t, ProfileLlamaCpp, lcMixed)

	_, err = ProfileByName("unknown")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown")
}
