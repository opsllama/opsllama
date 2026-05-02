package tools

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// TruncateForModel marshals data to JSON and caps it at maxBytes.
// Returns (rawJSON, truncated). When truncated is true the caller's
// Summary must say what was elided.
//
// The output is always valid JSON:
//   - JSON arrays: trailing items are dropped until the result fits.
//   - JSON strings: the string content is trimmed at a UTF-8 boundary.
//   - Other types: a JSON string noting the size is returned as fallback.
//
// maxBytes must be >= 4 (the length of "null") to guarantee the contract.
// Values < 4 are treated as 4 internally.
func TruncateForModel(data any, maxBytes int) (json.RawMessage, bool) {
	if maxBytes > 0 && maxBytes < 4 {
		maxBytes = 4 // minimum to fit "null"
	}
	b, err := json.Marshal(data)
	if err != nil {
		return json.RawMessage(`null`), true // data unrepresentable; treat as truncated
	}
	if maxBytes <= 0 || len(b) <= maxBytes {
		return json.RawMessage(b), false
	}

	// JSON arrays: drop trailing items until the result fits.
	if len(b) > 0 && b[0] == '[' {
		var items []json.RawMessage
		if json.Unmarshal(b, &items) == nil {
			for len(items) > 0 {
				items = items[:len(items)-1]
				trimmed, mErr := json.Marshal(items)
				if mErr == nil && len(trimmed) <= maxBytes {
					return json.RawMessage(trimmed), true
				}
			}
		}
	}

	// JSON strings: trim the string content at a valid UTF-8 boundary.
	if len(b) > 0 && b[0] == '"' {
		var s string
		if json.Unmarshal(b, &s) == nil {
			raw := []byte(s)
			n := maxBytes - 20 // headroom for JSON quotes, ellipsis, and escape overhead
			if n < 0 {
				n = 0
			}
			if n >= len(raw) {
				n = len(raw) - 1 // ensure raw[n] is a valid index
			}
			if n >= 0 {
				// Step back to a valid UTF-8 boundary.
				for n > 0 && raw[n]&0xC0 == 0x80 {
					n--
				}
				for n >= 0 {
					trimmed, mErr := json.Marshal(string(raw[:n]) + "…")
					if mErr == nil && len(trimmed) <= maxBytes {
						return json.RawMessage(trimmed), true
					}
					if n == 0 {
						break
					}
					n = n * 9 / 10 // reduce by ~10% on each retry
					// Step back to UTF-8 boundary again.
					for n > 0 && raw[n]&0xC0 == 0x80 {
						n--
					}
				}
			}
		}
	}

	// Fallback: return a JSON string that describes the truncation,
	// but ensure the note itself respects maxBytes.
	note := fmt.Sprintf("(response exceeds limit: %d bytes, limit %d)", len(b), maxBytes)
	encoded, _ := json.Marshal(note)
	if len(encoded) > maxBytes {
		// The note itself is too large; return the smallest valid JSON value.
		return json.RawMessage(`null`), true
	}
	return json.RawMessage(encoded), true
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
