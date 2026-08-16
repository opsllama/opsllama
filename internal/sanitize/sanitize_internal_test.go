package sanitize

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestContainsCaseInsensitiveASCII_Empty(t *testing.T) {
	require.True(t, containsCaseInsensitiveASCII("anything", ""))
	require.False(t, containsCaseInsensitiveASCII("short", "verylongsubstring"))
	require.True(t, containsCaseInsensitiveASCII("someBEARERhere", "bearer"))
}
