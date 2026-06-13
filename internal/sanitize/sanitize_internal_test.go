package sanitize

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestContainsCaseInsensitive_Empty(t *testing.T) {
	assert.True(t, containsCaseInsensitive("anything", ""))
	assert.False(t, containsCaseInsensitive("short", "verylongsubstring"))
}
