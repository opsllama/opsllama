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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/guard"
)

func TestNewBreakers_AllFieldsPopulated(t *testing.T) {
	b := guard.NewBreakers()
	assert.NotNil(t, b.Ollama, "Ollama breaker")
	assert.NotNil(t, b.Kubernetes, "Kubernetes breaker")
	assert.NotNil(t, b.EKS, "EKS breaker")
	assert.NotNil(t, b.ECS, "ECS breaker")
	assert.NotNil(t, b.Metrics, "Metrics breaker")
	assert.NotNil(t, b.Logs, "Logs breaker")
	assert.NotNil(t, b.Datadog, "Datadog breaker")
	assert.NotNil(t, b.NewRelic, "NewRelic breaker")
	assert.NotNil(t, b.CloudWatch, "CloudWatch breaker")
	assert.NotNil(t, b.DynamoDB, "DynamoDB breaker")
	assert.NotNil(t, b.PI, "PI breaker")
	assert.NotNil(t, b.RDS, "RDS breaker")
	assert.NotNil(t, b.SQS, "SQS breaker")
	assert.NotNil(t, b.ElastiCache, "ElastiCache breaker")
	assert.NotNil(t, b.EC2, "EC2 breaker")
	assert.NotNil(t, b.ELBv2, "ELBv2 breaker")
	assert.NotNil(t, b.Lambda, "Lambda breaker")
}

func TestExecute_SuccessPassesThrough(t *testing.T) {
	b := guard.NewBreakers()
	result, err := guard.Execute(b.Kubernetes, func() (any, error) {
		return "pong", nil
	})
	require.NoError(t, err)
	assert.Equal(t, "pong", result)
}

func TestExecute_ErrorPassesThrough(t *testing.T) {
	b := guard.NewBreakers()
	sentinel := errors.New("transient")
	_, err := guard.Execute(b.Kubernetes, func() (any, error) {
		return nil, sentinel
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, sentinel)
	// single failure should NOT open the circuit
	assert.False(t, guard.IsOpenCircuit(err))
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
	assert.True(t, guard.IsOpenCircuit(err), "expected open-circuit error, got: %v", err)
}

func TestIsOpenCircuit_NilReturnsFalse(t *testing.T) {
	assert.False(t, guard.IsOpenCircuit(nil))
}

func TestIsOpenCircuit_UnrelatedErrorReturnsFalse(t *testing.T) {
	assert.False(t, guard.IsOpenCircuit(errors.New("network timeout")))
}

func TestDefaultBudget_AllFieldsNonZero(t *testing.T) {
	d := guard.DefaultBudget()
	assert.Greater(t, d.MaxIterations, 0, "MaxIterations")
	assert.Greater(t, d.MaxToolCalls, 0, "MaxToolCalls")
	assert.Greater(t, d.MaxRepeatedKey, 0, "MaxRepeatedKey")
	assert.Greater(t, int64(d.MaxWallClock), int64(0), "MaxWallClock")
	assert.Greater(t, d.MaxToolBytes, 0, "MaxToolBytes")
	assert.Greater(t, d.MaxContextTokens, 0, "MaxContextTokens")
}

func TestBudget_CheckWallClock_UnderLimit(t *testing.T) {
	// A very long duration should not trigger the wall-clock check immediately.
	b := guard.NewBudget(guard.BudgetConfig{MaxWallClock: 1<<62 - 1})
	require.NoError(t, b.CheckWallClock())
}
