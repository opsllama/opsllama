package sanitize_test

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/sanitize"
)

func TestScrubRedact(t *testing.T) {
	cases := []struct {
		input    string
		expected string
	}{
		{"AKIAIOSFODNN7EXAMPLE", "[REDACTED]"},
		{"AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE", "AWS_ACCESS_KEY_ID=[REDACTED]"},
		{"AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "AWS_SECRET_ACCESS_KEY=[REDACTED]"},
		{"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyIn0.abc123", "Authorization: Bearer [REDACTED]"},
		{"password=s3cr3tP@ss", "password=[REDACTED]"},
		{"no secrets here", "no secrets here"},
		{"eyJhbGciOiJIUzI1NiIsImFsZyI6Ik1UQTVOemd5TXpNNE1UQXpPRE0wT0RNNE1UWXpOVEU0In0.eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkpvaG4gRG9lIiwiaWF0IjoxNTE2MjM5MDIyfQ.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c", "[REDACTED]"},
		{"Check this out: password=foo123 and also AKIAIOSFODNN7EXAMPLE and Bearer supersecrettoken.", "Check this out: password=[REDACTED] and also [REDACTED] and Bearer [REDACTED]"},
		{"hi", "hi"},
		{"akxa", "akxa"},
		{"short.jwt.t", "short.jwt.t"},
		{"no secrets here and this is a very long string without dots", "no secrets here and this is a very long string without dots"},
		{"longerstringwithdots.short.segmenthere", "longerstringwithdots.short.segmenthere"},
		{"validpart1here.part with space.validpart3here", "validpart1here.part with space.validpart3here"},
		{"short.validpart2here.validpart3here", "short.validpart2here.validpart3here"},
		{"invalid pr prefix.validpart2here.validpart3here", "invalid pr prefix.validpart2here.validpart3here"},
		{"validpart1here.validpart2here.short", "validpart1here.validpart2here.short"},
		{"validpart1here.validpart2here.invalid suf prefix", "validpart1here.validpart2here.invalid suf prefix"},
		{"password=AKIAIOSFODNN7EXAMPLE", "password=[REDACTED]"},
		{"Bearer supersecrettoken", "Bearer [REDACTED]"},
	}

	for _, c := range cases {
		got := sanitize.ScrubRedact(c.input)
		assert.Equal(t, c.expected, got)
	}
}

func TestMaxJSONStringMarshaledLen(t *testing.T) {
	assert.Equal(t, 0, sanitize.MaxJSONStringMarshaledLen(0))
	for _, payload := range []string{
		"plain log line",
		"line one\nline two",
		"<script>",
		"&",
		"\x01",
		"\u2028",
		"\u2029",
	} {
		marshaled, err := json.Marshal(payload)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(marshaled), sanitize.MaxJSONStringMarshaledLen(len(payload)), "payload=%q", payload)
	}
}

func TestMaxJSONStringMarshaledLen_overflow(t *testing.T) {
	assert.Equal(t, math.MaxInt, sanitize.MaxJSONStringMarshaledLen(math.MaxInt))
	assert.Positive(t, sanitize.MaxJSONStringMarshaledLen((math.MaxInt-2)/6))
}

func TestMaxExpandedLen_overflow(t *testing.T) {
	assert.Equal(t, math.MaxInt, sanitize.MaxExpandedLen(math.MaxInt))
	assert.Positive(t, sanitize.MaxExpandedLen(math.MaxInt/2))
}

func TestMaxExpandedLen(t *testing.T) {
	assert.Equal(t, 0, sanitize.MaxExpandedLen(0))
	// "token=a" (7 bytes) expands to "token=[REDACTED]" (16 bytes) after scrub.
	expanded := sanitize.ScrubRedact("token=a")
	assert.Len(t, expanded, 16)
	assert.GreaterOrEqual(t, sanitize.MaxExpandedLen(7), len(expanded))
}

func BenchmarkScrubRedact_Small(b *testing.B) {
	input := "AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE and some password=s3cr3tP@ss here." //nolint:gosec
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitize.ScrubRedact(input)
	}
}

func BenchmarkScrubRedact_Medium(b *testing.B) {
	var builder strings.Builder
	for i := 0; i < 15; i++ {
		builder.WriteString("standard log line with some normal text and metadata.\n")
		builder.WriteString("Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyIn0.abc123\n")
		builder.WriteString("another line without any secrets to scan through.\n")
		builder.WriteString("env var: password=s3cr3tP@ss\n") //nolint:gosec
	}
	input := builder.String()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitize.ScrubRedact(input)
	}
}

func BenchmarkScrubRedact_Large(b *testing.B) {
	var builder strings.Builder
	for i := 0; i < 150; i++ {
		builder.WriteString("standard log line with some normal text and metadata.\n")
		builder.WriteString("Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyIn0.abc123\n")
		builder.WriteString("another line without any secrets to scan through.\n")
		builder.WriteString("env var: password=s3cr3tP@ss\n") //nolint:gosec
	}
	input := builder.String()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitize.ScrubRedact(input)
	}
}
