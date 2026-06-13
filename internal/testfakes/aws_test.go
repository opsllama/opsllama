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

package testfakes

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/sony/gobreaker/v2"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

type mockTool struct {
	fail           bool
	expectNoClient bool
	data           []byte
}

func (m mockTool) Name() string            { return "mock" }
func (m mockTool) Description() string     { return "mock desc" }
func (m mockTool) Schema() json.RawMessage { return json.RawMessage(`{}`) }

func (m mockTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	if string(raw) == "invalid" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs}
	}
	return nil, nil
}

func (m mockTool) Execute(_ context.Context, _ any, deps tools.Deps) (tools.Envelope, error) {
	if m.fail {
		return tools.Envelope{Outcome: tools.OutcomeBreakerOpen}, nil
	}
	if m.expectNoClient && deps.AWS == nil {
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: "mock requires client"}, nil
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Data: m.data}, nil
}

func TestAWSHelpers(t *testing.T) {
	cfg := AWSTestConfig(t)
	require.NotNil(t, cfg)
	require.Equal(t, "us-east-1", cfg.Region)

	br := gobreaker.NewCircuitBreaker[any](gobreaker.Settings{Name: "mock", MaxRequests: 1})
	TripBreaker(br)

	deps := tools.Deps{}
	env := ExecuteTool(t, mockTool{}, "{}", deps)
	require.Equal(t, tools.OutcomeOK, env.Outcome)

	AssertToolNoClient(t, mockTool{expectNoClient: true}, "{}", "mock")

	AssertToolBreakerOpen(t, mockTool{fail: true}, "{}", deps)

	cases := []ValidateCase{
		{Name: "valid", Raw: "{}", OK: true},
		{Name: "invalid", Raw: "invalid", OK: false},
	}
	AssertValidateCases(t, mockTool{}, cases)
}
