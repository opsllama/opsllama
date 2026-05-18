package k8s

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestUnmarshalArgs_InvalidJSON(t *testing.T) {
	type args struct{ N string }
	_, env := unmarshalArgs[args](json.RawMessage(`{`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Equal(t, invalidJSONSummary, env.Summary)
}

func TestValidateRequiredNamespaceAndName(t *testing.T) {
	require.Nil(t, validateRequiredNamespaceAndName("default", "my-deploy"))
	require.NotNil(t, validateRequiredNamespaceAndName("", "x"))
	require.NotNil(t, validateRequiredNamespaceAndName("default", ""))
}

func TestValidateWorkloadKind(t *testing.T) {
	require.Nil(t, validateWorkloadKind("Deployment"))
	require.NotNil(t, validateWorkloadKind("Job"))
}

func TestNormalizeLimit(t *testing.T) {
	require.Equal(t, 50, normalizeLimit(0, 50, 500))
	require.Equal(t, 500, normalizeLimit(999, 50, 500))
	require.Equal(t, 30, normalizeLimit(30, 50, 500))
}

func TestValidateOptionalNamespaceAndLimit(t *testing.T) {
	limit := 0
	require.Nil(t, validateOptionalNamespaceAndLimit("kube-system", &limit, 50, 200))
	require.Equal(t, 50, limit)
	limit = 999
	require.Nil(t, validateOptionalNamespaceAndLimit("", &limit, 50, 200))
	require.Equal(t, 200, limit)
}
