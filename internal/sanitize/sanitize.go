// Package sanitize provides text sanitation functions.
package sanitize

import (
	"math"
	"regexp"
)

var scrubPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(AKIA[0-9A-Z]{16})`),
	regexp.MustCompile(`(?i)((?:password|secret|token|api.?key|access.?key|private.?key)\s*[:=]\s*)(\S+)`),
	regexp.MustCompile(`(?i)(Bearer\s+)([A-Za-z0-9\-._~+/]+=*)`),
	regexp.MustCompile(`[A-Za-z0-9\-_]{10,}\.[A-Za-z0-9\-_]{10,}\.[A-Za-z0-9\-_]{10,}`),
}

const scrubRedactedMarker = "[REDACTED]"

// MaxJSONStringMarshaledLen returns a safe upper bound on len(json.Marshal(s)) when
// 0 < len(s) <= maxLen. encoding/json may escape control bytes, '<', '>', '&',
// U+2028, and U+2029 as six-byte \uXXXX sequences inside the quoted string. A
// maxLen <= 0 means the bound is unset and the function returns 0.
func MaxJSONStringMarshaledLen(maxLen int) int {
	if maxLen <= 0 {
		return 0
	}
	const jsonMarshalFactor = 6
	if maxLen > (math.MaxInt-2)/jsonMarshalFactor {
		return math.MaxInt
	}
	return 2 + jsonMarshalFactor*maxLen
}

// MaxExpandedLen returns a safe upper bound on len(ScrubRedact(s)) when len(s) <= maxLen.
func MaxExpandedLen(maxLen int) int {
	if maxLen <= 0 {
		return 0
	}
	// Prefix bytes are preserved from the original match; net gain per match is only
	// len("[REDACTED]") - secretLen (max 9 bytes when secretLen=1).
	const minSecretLen = 1
	perMatchGain := len(scrubRedactedMarker) - minSecretLen
	const minMatchLen = 7 // e.g. "token=a"
	maxMatches := maxLen / minMatchLen
	if maxMatches > math.MaxInt/perMatchGain {
		return math.MaxInt
	}
	gain := perMatchGain * maxMatches
	if maxLen > math.MaxInt-gain {
		return math.MaxInt
	}
	return maxLen + gain
}

// ScrubRedact removes secrets and tokens from text.
func ScrubRedact(text string) string {
	for _, re := range scrubPatterns {
		text = re.ReplaceAllStringFunc(text, func(match string) string {
			subs := re.FindStringSubmatchIndex(match)
			if len(subs) >= 6 && subs[4] >= 0 {
				return match[:subs[4]-subs[0]] + scrubRedactedMarker
			}
			return scrubRedactedMarker
		})
	}
	return text
}
