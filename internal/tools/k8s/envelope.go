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

	"github.com/devops-thiago/opsllama/internal/tools"
)

// Common envelope strings shared across tools in this package.
// Centralised here so duplicate string literals don't drift.
const (
	// invalidJSONSummary is the Envelope.Summary returned when a tool's raw
	// JSON arguments cannot be unmarshalled.
	invalidJSONSummary = "invalid JSON"

	// truncatedSuffix is appended to a tool's Summary when its data payload
	// was clipped to fit Limits.MaxToolBytes.
	truncatedSuffix = " (truncated)"
)

func okEnvelope(data any, sum string, maxBytes int) tools.Envelope {
	raw, truncated := tools.TruncateForModel(data, maxBytes)
	if truncated {
		sum += truncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: raw, Truncated: truncated}
}

func okEnvelopeRaw(raw json.RawMessage, sum string, maxBytes int) tools.Envelope {
	data, truncated := tools.TruncateRawForModel(raw, maxBytes)
	if truncated {
		sum += truncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}
}

// effectiveLimit returns the page limit from deps, defaulting to 100.
func effectiveLimit(deps tools.Deps) int {
	n := deps.Limits.MaxItems
	if n <= 0 {
		return 100
	}
	return n
}
