// Package sanitize provides text sanitation functions.
package sanitize

import "regexp"

var scrubPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(AKIA[0-9A-Z]{16})`),
	regexp.MustCompile(`(?i)((?:password|secret|token|api.?key|access.?key|private.?key)\s*[:=]\s*)(\S+)`),
	regexp.MustCompile(`(?i)(Bearer\s+)([A-Za-z0-9\-._~+/]+=*)`),
	regexp.MustCompile(`[A-Za-z0-9\-_]{10,}\.[A-Za-z0-9\-_]{10,}\.[A-Za-z0-9\-_]{10,}`),
}

// MaxExpandedLen returns a safe upper bound on len(ScrubRedact(s)) when len(s) <= maxLen.
func MaxExpandedLen(maxLen int) int {
	if maxLen <= 0 {
		return 0
	}
	// Pattern 2 (key/value) can keep a ~20-byte prefix and replace a 1-byte secret.
	const maxPrefixKeep = 20
	perMatchGain := maxPrefixKeep + len("[REDACTED]") - 1
	const minMatchLen = 7 // e.g. "token=a"
	maxMatches := maxLen / minMatchLen
	return maxLen + perMatchGain*maxMatches
}

// ScrubRedact removes secrets and tokens from text.
func ScrubRedact(text string) string {
	for _, re := range scrubPatterns {
		text = re.ReplaceAllStringFunc(text, func(match string) string {
			subs := re.FindStringSubmatchIndex(match)
			if len(subs) >= 6 && subs[4] >= 0 {
				return match[:subs[4]-subs[0]] + "[REDACTED]"
			}
			return "[REDACTED]"
		})
	}
	return text
}
