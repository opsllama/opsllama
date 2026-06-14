package sanitize

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestContainsCaseInsensitiveASCII_Empty(t *testing.T) {
	assert.True(t, containsCaseInsensitiveASCII("anything", ""))
	assert.False(t, containsCaseInsensitiveASCII("short", "verylongsubstring"))
	assert.True(t, containsCaseInsensitiveASCII("someBEARERhere", "bearer"))
}
