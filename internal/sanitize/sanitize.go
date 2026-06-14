// Package sanitize provides text sanitation functions.
package sanitize

import (
	"math"
	"regexp"
	"strings"
)

var unifiedScrubPattern = regexp.MustCompile(
	`((?i:AKIA[0-9A-Z]{16}))|` +
		`((?i:(?:password|secret|token|api.?key|access.?key|private.?key)\s*[:=]\s*))\S+|` +
		`((?i:Bearer\s+))[A-Za-z0-9\-._~+/]+=*|` +
		`([A-Za-z0-9\-_]{10,}\.[A-Za-z0-9\-_]{10,}\.[A-Za-z0-9\-_]{10,})`,
)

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

// ScrubRedact removes secrets and tokens from text in a single pass.
func ScrubRedact(text string) string {
	// Pre-flight check: if the text contains no characters or keywords that could indicate
	// a secret, return immediately without running the regex.
	if !strings.ContainsAny(text, ":=.") &&
		!containsCaseInsensitiveASCII(text, "akia") &&
		!containsCaseInsensitiveASCII(text, "bearer") {
		return text
	}

	matches := unifiedScrubPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}

	var builder strings.Builder
	builder.Grow(len(text))

	lastIndex := 0
	for _, loc := range matches {
		builder.WriteString(text[lastIndex:loc[0]])

		if loc[2] >= 0 {
			// Group 1: AWS Access Key ID
			builder.WriteString(scrubRedactedMarker)
		} else if loc[4] >= 0 {
			// Group 2: Key-value pattern prefix
			builder.WriteString(text[loc[4]:loc[5]])
			builder.WriteString(scrubRedactedMarker)
		} else if loc[6] >= 0 {
			// Group 3: Bearer prefix
			builder.WriteString(text[loc[6]:loc[7]])
			builder.WriteString(scrubRedactedMarker)
		} else if loc[8] >= 0 {
			// Group 4: JWT-like token
			builder.WriteString(scrubRedactedMarker)
		}

		lastIndex = loc[1]
	}

	builder.WriteString(text[lastIndex:])
	return builder.String()
}

// containsCaseInsensitiveASCII checks if lowercase ASCII substr is present in s.
// substr MUST consist solely of lowercase ASCII letters.
func containsCaseInsensitiveASCII(s, substr string) bool {
	lenSub := len(substr)
	if lenSub == 0 {
		return true
	}
	if len(s) < lenSub {
		return false
	}
	firstByteLower := substr[0]
	firstByteUpper := firstByteLower - 32 // substr is lowercase, so 'a'-'z' -> 'A'-'Z'
	for i := 0; i <= len(s)-lenSub; i++ {
		b := s[i]
		if b == firstByteLower || b == firstByteUpper {
			match := true
			for j := 1; j < lenSub; j++ {
				sb := s[i+j]
				subb := substr[j]
				if sb != subb && sb != subb-32 {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}
	return false
}
