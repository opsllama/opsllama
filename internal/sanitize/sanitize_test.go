package sanitize_test

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/sanitize"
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
		// Quoted multi-token values
		{`password: "p@ss word 123" in config`, `password: [REDACTED] in config`},
		{`token='my secret val' done`, `token=[REDACTED] done`},
		{`api_key="multi token key value"`, `api_key=[REDACTED]`},
		// Unanchored well-known token prefixes and temporary AWS keys
		{"found ASIAIOSFODNN7EXAMPLE in env", "found [REDACTED] in env"},
		{"leaked ghp_1234567890abcdefghij123456 in event", "leaked [REDACTED] in event"},
		{"leaked gho_ABCDEFGHIJ1234567890abcd in log", "leaked [REDACTED] in log"},
		{"leaked ghu_1234567890abcdefghij123456 in log", "leaked [REDACTED] in log"},
		{"leaked ghs_1234567890abcdefghij123456 in log", "leaked [REDACTED] in log"},
		{"leaked ghr_1234567890abcdefghij123456 in log", "leaked [REDACTED] in log"},
		{"gitlab glpat-abc123_XYZ789-0123456789", "gitlab [REDACTED]"},
		{"slack xoxb-1234567890-abcdef123456", "slack [REDACTED]"},
		{"slack xoxa-1234567890-abcdef123456", "slack [REDACTED]"},
		{"slack xoxp-1234567890-abcdef123456", "slack [REDACTED]"},
		{"slack xoxr-1234567890-abcdef123456", "slack [REDACTED]"},
		{"slack xoxs-1234567890-abcdef123456", "slack [REDACTED]"},
		{"openai sk-proj-abc1234567890DEFGHIJKLMN", "openai [REDACTED]"},
		// Remaining key-value patterns and case variants
		{"PASSWORD=hunter2", "PASSWORD=[REDACTED]"},
		{"SECRET: topsecret123", "SECRET: [REDACTED]"},
		{"TOKEN=tok_abc_123", "TOKEN=[REDACTED]"},
		{"API-KEY: key_xyz_456", "API-KEY: [REDACTED]"},
		{"access_key=myaccessval", "access_key=[REDACTED]"},
		{"ACCESS_KEY: myaccessval", "ACCESS_KEY: [REDACTED]"},
		{"private_key=myprivval", "private_key=[REDACTED]"},
		{"PRIVATE-KEY: myprivval", "PRIVATE-KEY: [REDACTED]"},
		{"authorization: bearer abcDEF123_-.", "authorization: bearer [REDACTED]"},
		{"lowercase aws key akiaiosfodnn7example and asiaiosfodnn7example", "lowercase aws key [REDACTED] and [REDACTED]"},
		// Multi-occurrence and mid-sentence secrets
		{"first password=one then secret=two and token=three end", "first password=[REDACTED] then secret=[REDACTED] and token=[REDACTED] end"},
		{"user failed login with password=hunter2 from 10.0.0.1 using ghp_1234567890abcdefghij123456.", "user failed login with password=[REDACTED] from 10.0.0.1 using [REDACTED]."},
		// False-positive checks on ordinary identifiers
		{"pod payments-api-7f9b8c-x9z2k failed", "pod payments-api-7f9b8c-x9z2k failed"},
		{"task-abcdefghij1234567890 volume disk-1234", "task-abcdefghij1234567890 volume disk-1234"},
		{"550e8400-e29b-41d4-a716-446655440000", "550e8400-e29b-41d4-a716-446655440000"},
	}

	for _, c := range cases {
		got := sanitize.ScrubRedact(c.input)
		require.Equal(t, c.expected, got, "input=%q", c.input)
		require.Equal(t, got, sanitize.ScrubRedact(got), "ScrubRedact must be idempotent for %q", c.input)
	}
}

func TestMaxJSONStringMarshaledLen(t *testing.T) {
	require.Equal(t, 0, sanitize.MaxJSONStringMarshaledLen(0))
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
		require.LessOrEqual(t, len(marshaled), sanitize.MaxJSONStringMarshaledLen(len(payload)), "payload=%q", payload)
	}
}

func TestMaxJSONStringMarshaledLen_overflow(t *testing.T) {
	require.Equal(t, math.MaxInt, sanitize.MaxJSONStringMarshaledLen(math.MaxInt))
	require.Positive(t, sanitize.MaxJSONStringMarshaledLen((math.MaxInt-2)/6))
}

func TestMaxExpandedLen_overflow(t *testing.T) {
	require.Equal(t, math.MaxInt, sanitize.MaxExpandedLen(math.MaxInt))
	require.Positive(t, sanitize.MaxExpandedLen(math.MaxInt/2))
}

func TestMaxExpandedLen(t *testing.T) {
	require.Equal(t, 0, sanitize.MaxExpandedLen(0))
	// "token=a" (7 bytes) expands to "token=[REDACTED]" (16 bytes) after scrub.
	expanded := sanitize.ScrubRedact("token=a")
	require.Len(t, expanded, 16)
	require.GreaterOrEqual(t, sanitize.MaxExpandedLen(7), len(expanded))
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
