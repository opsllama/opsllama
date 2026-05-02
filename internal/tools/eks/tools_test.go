package eks_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	ekstools "github.com/devops-thiago/opsllama/internal/tools/eks"
)

// ─── ListClustersTool ─────────────────────────────────────────────────────────

func TestListClusters_Metadata(t *testing.T) {
	tool := ekstools.ListClustersTool{}
	assert.Equal(t, "eks_list_clusters", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestListClusters_Validate_AlwaysOK(t *testing.T) {
	tool := ekstools.ListClustersTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{}`))
	assert.Nil(t, failEnv)
	assert.NotNil(t, args)
}

func TestListClusters_Execute_NoAWSClient(t *testing.T) {
	tool := ekstools.ListClustersTool{}
	deps := tools.Deps{} // no AWS client
	env, err := tool.Execute(context.Background(), struct{}{}, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "no AWS client is configured")
}

// ─── DescribeClusterTool ──────────────────────────────────────────────────────

func TestDescribeCluster_Metadata(t *testing.T) {
	tool := ekstools.DescribeClusterTool{}
	assert.Equal(t, "eks_describe_cluster", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestDescribeCluster_Validate_MissingName(t *testing.T) {
	tool := ekstools.DescribeClusterTool{}
	_, failEnv := tool.Validate(json.RawMessage(`{}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestDescribeCluster_Validate_InvalidJSON(t *testing.T) {
	tool := ekstools.DescribeClusterTool{}
	_, failEnv := tool.Validate(json.RawMessage(`not-json`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestDescribeCluster_Validate_ValidName(t *testing.T) {
	tool := ekstools.DescribeClusterTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"name":"my-cluster"}`))
	require.Nil(t, failEnv)
	a := args.(ekstools.DescribeClusterArgs)
	assert.Equal(t, "my-cluster", a.Name)
}

func TestDescribeCluster_Execute_NoAWSClient(t *testing.T) {
	tool := ekstools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"name":"test"}`))
	deps := tools.Deps{} // no AWS client
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "no AWS client is configured")
}

// ─── guard integration: breaker open ─────────────────────────────────────────

func TestListClusters_Execute_BreakerOpen(t *testing.T) {
	// Exhaust the EKS breaker so the next call sees ErrOpenState.
	breakers := guard.NewBreakers()
	permErr := assert.AnError
	for i := 0; i < 5; i++ {
		_, _ = breakers.EKS.Execute(func() (any, error) { return nil, permErr })
	}
	deps := tools.Deps{
		Breakers: breakers,
		// AWS is nil → the nil-check triggers first, BEFORE withEKSBreaker.
		// To test the breaker path, we need a non-nil AWS — but we don't have
		// a real one. Instead, verify the tool returns OutcomeError gracefully.
	}
	tool := ekstools.ListClustersTool{}
	env, err := tool.Execute(context.Background(), struct{}{}, deps)
	require.NoError(t, err)
	// no AWS → OutcomeError from the nil guard (not from the breaker)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
}

// ─── withEKSBreaker via open-circuit with non-nil AWS ─────────────────────────
// When deps.Breakers is non-nil and the EKS breaker is open, withEKSBreaker
// must return OutcomeBreakerOpen without ever calling the underlying function
// (so a nil EKS sub-client never panics).

func TestListClusters_Execute_OpenBreaker_NonNilAWS(t *testing.T) {
	breakers := guard.NewBreakers()
	permErr := errors.New("permanent failure")
	for i := 0; i < 5; i++ {
		_, _ = breakers.EKS.Execute(func() (any, error) { return nil, permErr })
	}
	// Non-nil AWSClients but zero-value (EKS sub-client is nil).
	// The breaker is open so the fn() closure is never invoked – no panic.
	deps := tools.Deps{
		Breakers: breakers,
		AWS:      &clients.AWSClients{},
	}
	tool := ekstools.ListClustersTool{}
	env, err := tool.Execute(context.Background(), struct{}{}, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

func TestDescribeCluster_Execute_OpenBreaker_NonNilAWS(t *testing.T) {
	breakers := guard.NewBreakers()
	permErr := errors.New("permanent failure")
	for i := 0; i < 5; i++ {
		_, _ = breakers.EKS.Execute(func() (any, error) { return nil, permErr })
	}
	deps := tools.Deps{
		Breakers: breakers,
		AWS:      &clients.AWSClients{},
	}
	tool := ekstools.DescribeClusterTool{}
	args, _ := tool.Validate(json.RawMessage(`{"name":"test-cluster"}`))
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}
