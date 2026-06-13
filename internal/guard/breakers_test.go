// Copyright 2026 Thiago Gonzaga
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package guard_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/guard"
)

func TestNewBreakers_AllFieldsPopulated(t *testing.T) {
	b := guard.NewBreakers()
	require.NotNil(t, b.Ollama, "Ollama breaker")
	require.NotNil(t, b.Kubernetes, "Kubernetes breaker")
	require.NotNil(t, b.EKS, "EKS breaker")
	require.NotNil(t, b.ECS, "ECS breaker")
	require.NotNil(t, b.Metrics, "Metrics breaker")
	require.NotNil(t, b.Logs, "Logs breaker")
	require.NotNil(t, b.Datadog, "Datadog breaker")
	require.NotNil(t, b.NewRelic, "NewRelic breaker")
	require.NotNil(t, b.CloudWatch, "CloudWatch breaker")
	require.NotNil(t, b.DynamoDB, "DynamoDB breaker")
	require.NotNil(t, b.PI, "PI breaker")
	require.NotNil(t, b.RDS, "RDS breaker")
	require.NotNil(t, b.SQS, "SQS breaker")
	require.NotNil(t, b.ElastiCache, "ElastiCache breaker")
	require.NotNil(t, b.EC2, "EC2 breaker")
	require.NotNil(t, b.ELBv2, "ELBv2 breaker")
	require.NotNil(t, b.Lambda, "Lambda breaker")
}

func TestExecute_SuccessPassesThrough(t *testing.T) {
	b := guard.NewBreakers()
	result, err := guard.Execute(b.Kubernetes, func() (any, error) {
		return "pong", nil
	})
	require.NoError(t, err)
	require.Equal(t, "pong", result)
}

func TestExecute_ErrorPassesThrough(t *testing.T) {
	b := guard.NewBreakers()
	sentinel := errors.New("transient")
	_, err := guard.Execute(b.Kubernetes, func() (any, error) {
		return nil, sentinel
	})
	require.Error(t, err)
	require.ErrorIs(t, err, sentinel)
	// single failure should NOT open the circuit
	require.False(t, guard.IsOpenCircuit(err))
}

func TestExecute_OpenCircuit_AfterConsecutiveFailures(t *testing.T) {
	b := guard.NewBreakers()
	permErr := errors.New("permanent failure")

	// Kubernetes breaker trips after 5 consecutive failures
	const maxFails = 5
	for i := 0; i < maxFails; i++ {
		_, _ = b.Kubernetes.Execute(func() (any, error) {
			return nil, permErr
		})
	}

	// Next call should see the open circuit
	_, err := guard.Execute(b.Kubernetes, func() (any, error) {
		return "should not be called", nil
	})
	require.Error(t, err)
	require.True(t, guard.IsOpenCircuit(err), "expected open-circuit error, got: %v", err)
}

func TestIsOpenCircuit_NilReturnsFalse(t *testing.T) {
	require.False(t, guard.IsOpenCircuit(nil))
}

func TestIsOpenCircuit_UnrelatedErrorReturnsFalse(t *testing.T) {
	require.False(t, guard.IsOpenCircuit(errors.New("network timeout")))
}

func TestDefaultBudget_AllFieldsNonZero(t *testing.T) {
	d := guard.DefaultBudget()
	require.Positive(t, d.MaxIterations, "MaxIterations")
	require.Positive(t, d.MaxToolCalls, "MaxToolCalls")
	require.Positive(t, d.MaxRepeatedKey, "MaxRepeatedKey")
	require.Positive(t, int64(d.MaxWallClock), "MaxWallClock")
	require.Positive(t, d.MaxToolBytes, "MaxToolBytes")
	require.Positive(t, d.MaxContextTokens, "MaxContextTokens")
}

func TestBudget_CheckWallClock_UnderLimit(t *testing.T) {
	// A very long duration should not trigger the wall-clock check immediately.
	b := guard.NewBudget(guard.BudgetConfig{MaxWallClock: 1<<62 - 1})
	require.NoError(t, b.CheckWallClock())
}
