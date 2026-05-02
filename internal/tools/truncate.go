package tools

import (
	"encoding/json"
	"regexp"
)

// TruncateForModel marshals data to JSON and caps it at maxBytes.
// Returns (rawJSON, truncated). When truncated is true the caller's
// Summary must say what was elided.
func TruncateForModel(data any, maxBytes int) (json.RawMessage, bool) {
	b, err := json.Marshal(data)
	if err != nil {
		return json.RawMessage(`null`), false
	}
	if maxBytes <= 0 || len(b) <= maxBytes {
		return json.RawMessage(b), false
	}
	return json.RawMessage(b[:maxBytes]), true
}

// scrubPatterns are regex patterns matched against log lines.
// Matches are replaced with [REDACTED].
var scrubPatterns = []*regexp.Regexp{
	// AWS access keys: AKIA…
	regexp.MustCompile(`(?i)(AKIA[0-9A-Z]{16})`),
	// Generic secret/token/password/key assignment in key=value or key: value forms
	regexp.MustCompile(`(?i)((?:password|secret|token|api.?key|access.?key|private.?key)\s*[:=]\s*)(\S+)`),
	// Bearer tokens
	regexp.MustCompile(`(?i)(Bearer\s+)([A-Za-z0-9\-._~+/]+=*)`),
	// JWT pattern (three base64 segments separated by dots)
	regexp.MustCompile(`[A-Za-z0-9\-_]{10,}\.[A-Za-z0-9\-_]{10,}\.[A-Za-z0-9\-_]{10,}`),
}

// ScrubRedact removes secrets and tokens from log text before it is
// returned to the model or written to audit records.
func ScrubRedact(text string) string {
	for _, re := range scrubPatterns {
		text = re.ReplaceAllStringFunc(text, func(match string) string {
			// Keep the key prefix for patterns with two groups; redact value only
			subs := re.FindStringSubmatchIndex(match)
			if len(subs) >= 6 && subs[4] >= 0 {
				return match[:subs[4]-subs[0]] + "[REDACTED]"
			}
			return "[REDACTED]"
		})
	}
	return text
}
