package sanitize_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/devops-thiago/opsllama/internal/sanitize"
)

func TestScrubRedact(t *testing.T) {
	cases := []struct {
		input    string
		expected string
	}{
		{"AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE", "AWS_ACCESS_KEY_ID=[REDACTED]"},
		{"AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "AWS_SECRET_ACCESS_KEY=[REDACTED]"},
		{"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyIn0.abc123", "Authorization: Bearer [REDACTED]"},
		{"password=s3cr3tP@ss", "password=[REDACTED]"},
		{"no secrets here", "no secrets here"},
	}

	for _, c := range cases {
		got := sanitize.ScrubRedact(c.input)
		assert.Equal(t, c.expected, got)
	}
}

func TestMaxExpandedLen(t *testing.T) {
	assert.Equal(t, 0, sanitize.MaxExpandedLen(0))
	// Reviewer example: "token=a" (7 bytes) expands to 17 bytes after scrub.
	assert.GreaterOrEqual(t, sanitize.MaxExpandedLen(7), len(sanitize.ScrubRedact("token=a")))
}
