package sanitize_test

import (
	"encoding/json"
	"math"
	"testing"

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
	}

	for _, c := range cases {
		got := sanitize.ScrubRedact(c.input)
		require.Equal(t, c.expected, got)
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
