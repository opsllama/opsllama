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

package k8s_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

// fakeJobStore implements tools.AsyncJobStore for tests.
type fakeJobStore struct {
	snap tools.AsyncJobSnapshot
	ok   bool
}

func (f *fakeJobStore) Submit(_ context.Context, _ func(context.Context) (tools.Envelope, error), _ time.Duration) (string, time.Time, error) {
	return "fake-id", time.Now().Add(5 * time.Second), nil
}
func (f *fakeJobStore) Poll(_ string) (tools.AsyncJobSnapshot, bool) { return f.snap, f.ok }
func (f *fakeJobStore) Close()                                       {}

func TestPollOperation_NilJobStore(t *testing.T) {
	tool := k8stools.PollOperationTool{}
	args, failEnv := tool.Validate([]byte(`{"operation_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, tools.Deps{})
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "not enabled")
}

func TestPollOperation_NotFound(t *testing.T) {
	tool := k8stools.PollOperationTool{}
	args, failEnv := tool.Validate([]byte(`{"operation_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}`))
	require.Nil(t, failEnv)

	deps := tools.Deps{Jobs: &fakeJobStore{ok: false}}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome)
}

func TestPollOperation_Running(t *testing.T) {
	tool := k8stools.PollOperationTool{}
	args, failEnv := tool.Validate([]byte(`{"operation_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}`))
	require.Nil(t, failEnv)

	next := time.Now().Add(5 * time.Second)
	deps := tools.Deps{
		Jobs: &fakeJobStore{
			ok: true,
			snap: tools.AsyncJobSnapshot{
				ID:            "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
				State:         "running",
				NextPollAfter: next,
			},
		},
	}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomePending, env.Outcome)
	require.NotNil(t, env.OperationID)
	assert.Equal(t, "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", *env.OperationID)
	require.NotNil(t, env.NextPollAfter)
}

func TestPollOperation_Done(t *testing.T) {
	tool := k8stools.PollOperationTool{}
	args, failEnv := tool.Validate([]byte(`{"operation_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}`))
	require.Nil(t, failEnv)

	result := tools.Envelope{Outcome: tools.OutcomeOK, Summary: "rollout complete"}
	deps := tools.Deps{
		Jobs: &fakeJobStore{
			ok: true,
			snap: tools.AsyncJobSnapshot{
				ID:     "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
				State:  "done",
				Result: &result,
			},
		},
	}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Equal(t, "rollout complete", env.Summary)
}

func TestPollOperation_Failed(t *testing.T) {
	tool := k8stools.PollOperationTool{}
	args, failEnv := tool.Validate([]byte(`{"operation_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}`))
	require.Nil(t, failEnv)

	deps := tools.Deps{
		Jobs: &fakeJobStore{
			ok: true,
			snap: tools.AsyncJobSnapshot{
				ID:    "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
				State: "failed",
				Error: "context cancelled",
			},
		},
	}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "context cancelled")
}

func TestPollOperation_InvalidArgs_MissingID(t *testing.T) {
	tool := k8stools.PollOperationTool{}
	_, failEnv := tool.Validate([]byte(`{}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestPollOperation_InvalidArgs_BadUUID(t *testing.T) {
	tool := k8stools.PollOperationTool{}
	_, failEnv := tool.Validate([]byte(`{"operation_id":"not-a-uuid"}`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
	assert.Contains(t, failEnv.Summary, "UUID")
}

func TestPollOperation_InvalidArgs_MalformedJSON(t *testing.T) {
	tool := k8stools.PollOperationTool{}
	_, failEnv := tool.Validate([]byte(`{invalid json`))
	require.NotNil(t, failEnv)
	assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
}

func TestPollOperation_ToolMethods(t *testing.T) {
	tool := k8stools.PollOperationTool{}
	assert.Equal(t, "k8s_poll_operation", tool.Name())
	assert.NotEmpty(t, tool.Description())
	assert.NotEmpty(t, tool.Schema())
}

func TestPollOperation_DoneNilResult(t *testing.T) {
	tool := k8stools.PollOperationTool{}
	args, failEnv := tool.Validate([]byte(`{"operation_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}`))
	require.Nil(t, failEnv)

	deps := tools.Deps{
		Jobs: &fakeJobStore{
			ok: true,
			snap: tools.AsyncJobSnapshot{
				ID:    "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
				State: "done",
				// Result intentionally nil — simulates a corrupted completed job.
			},
		},
	}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "missing")
}

func TestPollOperation_UnknownState(t *testing.T) {
	tool := k8stools.PollOperationTool{}
	args, failEnv := tool.Validate([]byte(`{"operation_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}`))
	require.Nil(t, failEnv)

	deps := tools.Deps{
		Jobs: &fakeJobStore{
			ok: true,
			snap: tools.AsyncJobSnapshot{
				ID:    "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
				State: "bogus",
			},
		},
	}
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, "bogus")
}
