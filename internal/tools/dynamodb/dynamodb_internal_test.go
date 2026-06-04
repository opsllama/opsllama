package dynamodb

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestExecuteSimpleMetricTool_MismatchedSlices(t *testing.T) {
	deps := tools.Deps{}
	req := simpleMetricReq{
		toolName:    "dynamodb_mock_tool",
		metricNames: []string{"A", "B"},
		stats:       []string{"Sum"}, // Mismatch: 2 names, 1 stat
	}
	env, err := executeSimpleMetricTool(context.Background(), deps, req)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "internal tool bug: metricNames and stats slices must have the same length")
}
