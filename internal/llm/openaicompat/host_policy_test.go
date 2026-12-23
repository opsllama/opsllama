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

func TestValidateHostPolicy_BlockedCommercialHosts(t *testing.T) {
	t.Parallel()

	blocked := []string{
		"https://api.openai.com",
		"https://API.OPENAI.COM:443/v1",
		"https://api.openai.com.",
		"https://my-resource.openai.azure.com",
		"https://openai.azure.com/openai/deployments",
		"https://api.anthropic.com",
		"https://generativelanguage.googleapis.com",
		"https://api.mistral.ai",
		"https://api.cohere.com",
		"https://api.cohere.ai",
		"https://openrouter.ai/api/v1",
		"https://api.openrouter.ai",
		"https://api.together.xyz",
		"https://api.groq.com",
		"https://api.fireworks.ai",
		"https://api.deepseek.com",
		"https://bedrock-runtime.us-east-1.amazonaws.com",
		"https://bedrock-runtime-fips.us-west-2.amazonaws.com",
		"https://bedrock-runtime.cn-north-1.amazonaws.com.cn",
	}

	for _, raw := range blocked {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			err := ValidateHostPolicy(raw)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrBlockedCommercialHost)
			require.Contains(t, err.Error(), "local-first")
		})
	}
}

func TestValidateHostPolicy_AllowedSelfHostedHosts(t *testing.T) {
	t.Parallel()

	allowed := []string{
		"http://localhost:8000",
		"http://127.0.0.1:8080",
		"http://[::1]:8000",
		"http://10.0.1.50:8000",
		"http://172.16.5.10:8080",
		"http://192.168.1.100:8000",
		"http://vllm.ml.svc.cluster.local:8000/v1",
		"https://vllm.internal.example.com/v1",
		"http://my-openai-proxy.internal:8000",
	}

	for _, raw := range allowed {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			require.NoError(t, ValidateHostPolicy(raw))
		})
	}
}

func TestValidateHostPolicy_InvalidURLs(t *testing.T) {
	t.Parallel()

	invalid := []string{
		"",
		"://bad",
		"ftp://localhost:8000",
		"http:///nohost",
	}

	for _, raw := range invalid {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			err := ValidateHostPolicy(raw)
			require.Error(t, err)
			require.NotErrorIs(t, err, ErrBlockedCommercialHost)
		})
	}
}
