// Package sanitize provides text sanitation functions.
package sanitize

import (
	"math"
	"regexp"
	"sort"
	"strings"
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

type matchItem struct {
	start       int
	end         int
	replacement string
}

// ScrubRedact removes secrets and tokens from text.
func ScrubRedact(text string) string {
	var matches []matchItem

	// 1. AWS Key
	if containsCaseInsensitive(text, "akia") {
		for _, loc := range scrubPatterns[0].FindAllStringSubmatchIndex(text, -1) {
			matches = append(matches, matchItem{
				start:       loc[0],
				end:         loc[1],
				replacement: scrubRedactedMarker,
			})
		}
	}

	// 2. Key-Value
	if hasPotentialKeyValue(text) {
		for _, loc := range scrubPatterns[1].FindAllStringSubmatchIndex(text, -1) {
			prefix := text[loc[2]:loc[3]]
			matches = append(matches, matchItem{
				start:       loc[0],
				end:         loc[1],
				replacement: prefix + scrubRedactedMarker,
			})
		}
	}

	// 3. Bearer
	if containsCaseInsensitive(text, "bearer") {
		for _, loc := range scrubPatterns[2].FindAllStringSubmatchIndex(text, -1) {
			prefix := text[loc[2]:loc[3]]
			matches = append(matches, matchItem{
				start:       loc[0],
				end:         loc[1],
				replacement: prefix + scrubRedactedMarker,
			})
		}
	}

	// 4. JWT
	if hasPotentialJWT(text) {
		for _, loc := range scrubPatterns[3].FindAllStringSubmatchIndex(text, -1) {
			matches = append(matches, matchItem{
				start:       loc[0],
				end:         loc[1],
				replacement: scrubRedactedMarker,
			})
		}
	}

	if len(matches) == 0 {
		return text
	}

	// Sort matches by start index.
	// If start indices are equal, sort by end index descending (longer match first).
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].start == matches[j].start {
			return matches[i].end > matches[j].end
		}
		return matches[i].start < matches[j].start
	})

	var builder strings.Builder
	builder.Grow(len(text))

	lastEnd := 0
	for _, m := range matches {
		if m.start < lastEnd {
			// Overlap, skip
			continue
		}
		builder.WriteString(text[lastEnd:m.start])
		builder.WriteString(m.replacement)
		lastEnd = m.end
	}
	builder.WriteString(text[lastEnd:])

	return builder.String()
}

func hasPotentialKeyValue(text string) bool {
	if !strings.ContainsAny(text, ":=") {
		return false
	}
	return containsCaseInsensitive(text, "password") ||
		containsCaseInsensitive(text, "secret") ||
		containsCaseInsensitive(text, "token") ||
		containsCaseInsensitive(text, "key")
}

func hasPotentialJWT(text string) bool {
	n := len(text)
	if n < 32 {
		return false
	}

	// Count and find dot positions
	var dots []int
	for i := 0; i < n; i++ {
		if text[i] == '.' {
			dots = append(dots, i)
		}
	}

	if len(dots) < 2 {
		return false
	}

	isValidChar := func(b byte) bool {
		return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '-' || b == '_'
	}

	// Check pairs of dots
	for i := 0; i < len(dots)-1; i++ {
		idx1 := dots[i]
		idx2 := dots[i+1]

		// Must have at least 10 characters between them
		if idx2-idx1-1 < 10 {
			continue
		}

		// All characters between them must be valid
		validBetween := true
		for j := idx1 + 1; j < idx2; j++ {
			if !isValidChar(text[j]) {
				validBetween = false
				break
			}
		}
		if !validBetween {
			continue
		}

		// Must have at least 10 valid characters before idx1
		if idx1 < 10 {
			continue
		}
		validBefore := true
		for j := idx1 - 10; j < idx1; j++ {
			if !isValidChar(text[j]) {
				validBefore = false
				break
			}
		}
		if !validBefore {
			continue
		}

		// Must have at least 10 valid characters after idx2
		if n-idx2-1 < 10 {
			continue
		}
		validAfter := true
		for j := idx2 + 1; j <= idx2+10; j++ {
			if !isValidChar(text[j]) {
				validAfter = false
				break
			}
		}
		if !validAfter {
			continue
		}

		return true
	}

	return false
}

func containsCaseInsensitive(s, substr string) bool {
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
