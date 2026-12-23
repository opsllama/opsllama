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
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/opsllama/opsllama/internal/errwrap"
)

// ErrBlockedCommercialHost is returned when an LLM host resolves to a blocked
// commercial cloud LLM provider API.
var ErrBlockedCommercialHost = errors.New("openaicompat: commercial cloud LLM host is blocked")

var blockedCommercialDomains = []string{
	"api.openai.com",
	"openai.azure.com",
	"api.anthropic.com",
	"generativelanguage.googleapis.com",
	"api.mistral.ai",
	"api.cohere.com",
	"api.cohere.ai",
	"openrouter.ai",
	"api.together.xyz",
	"api.groq.com",
	"api.fireworks.ai",
	"api.deepseek.com",
}

// ValidateHostPolicy validates that rawURL uses http or https, has a non-empty
// host, and does not target a blocked commercial cloud LLM provider API.
func ValidateHostPolicy(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("openaicompat: llm host URL must not be empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("openaicompat: invalid llm host URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("openaicompat: llm host must use http or https scheme (got %q)", u.Scheme)
	}
	host := normalizeHost(u.Hostname())
	if host == "" {
		return fmt.Errorf("openaicompat: llm host URL is missing host (got %q)", trimmed)
	}
	if isBlockedCommercialHost(host) {
		return errwrap.WithSentinel(
			ErrBlockedCommercialHost,
			fmt.Errorf(
				"openaicompat: host %q is blocked by opsllama's local-first policy; commercial cloud LLM APIs are not supported — use a self-hosted vLLM, llama.cpp, or Ollama endpoint",
				host,
			),
		)
	}
	return nil
}

func normalizeHost(hostname string) string {
	h := strings.ToLower(strings.TrimSpace(hostname))
	return strings.TrimRight(h, ".")
}

func isBlockedCommercialHost(host string) bool {
	for _, domain := range blockedCommercialDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return isBlockedBedrockHost(host)
}

func isBlockedBedrockHost(host string) bool {
	if !strings.HasPrefix(host, "bedrock-runtime.") && !strings.HasPrefix(host, "bedrock-runtime-fips.") {
		return false
	}
	return strings.HasSuffix(host, ".amazonaws.com") || strings.HasSuffix(host, ".amazonaws.com.cn")
}
