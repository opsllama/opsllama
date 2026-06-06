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
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/sony/gobreaker/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// AWSTestConfig returns an aws.Config wired for talking to a test HTTP server:
// it points the SDK at isolated, blank config/credentials files (via env vars)
// and supplies static dummy credentials and a fixed region, so SDK clients built
// from it never read the developer's real AWS profile. Callers pass it to a
// concrete client's NewFromConfig with a BaseEndpoint override pointing at their
// httptest server. Shared by the AWS provider integration tests.
func AWSTestConfig(t *testing.T) aws.Config {
	t.Helper()
	dir := t.TempDir()
	blankCfg := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(blankCfg, []byte("[default]\n"), 0o600))
	t.Setenv("AWS_CONFIG_FILE", blankCfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_PROFILE", "default")
	t.Setenv("AWS_DEFAULT_PROFILE", "default")

	cfg, err := config.LoadDefaultConfig(
		context.Background(),
		config.WithRegion("us-east-1"),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("TEST", "TEST", "")),
	)
	require.NoError(t, err)
	return cfg
}

// TripBreaker forces a circuit breaker open by recording repeated failures, so
// the next call through it short-circuits with OutcomeBreakerOpen.
func TripBreaker(b *gobreaker.CircuitBreaker[any]) {
	for i := 0; i < 15; i++ {
		_, _ = b.Execute(func() (any, error) { return nil, errors.New("boom") })
	}
}

// ExecuteTool validates raw, runs tool against deps, requires that no
// transport-level Go error is returned, and returns the resulting envelope for
// further assertions. Shared by the AWS provider tool tests.
func ExecuteTool(t *testing.T, tool tools.Tool, raw string, deps tools.Deps) tools.Envelope {
	t.Helper()
	args, failEnv := tool.Validate(json.RawMessage(raw))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	return env
}

// AssertToolNoClient asserts that running tool with no AWS client configured
// yields an error envelope whose summary contains wantSummary (typically the
// capability-flag hint, e.g. "requires AWS access" or "--enable-ec2").
func AssertToolNoClient(t *testing.T, tool tools.Tool, raw, wantSummary string) {
	t.Helper()
	env := ExecuteTool(t, tool, raw, tools.Deps{})
	assert.Equal(t, tools.OutcomeError, env.Outcome)
	assert.Contains(t, env.Summary, wantSummary)
}

// AssertToolBreakerOpen asserts that running tool with deps whose relevant
// circuit breaker is already open yields OutcomeBreakerOpen.
func AssertToolBreakerOpen(t *testing.T, tool tools.Tool, raw string, deps tools.Deps) {
	t.Helper()
	env := ExecuteTool(t, tool, raw, deps)
	assert.Equal(t, tools.OutcomeBreakerOpen, env.Outcome)
}

// ValidateCase is one Tool.Validate table row: a name, raw JSON args, and whether
// those args are expected to validate.
type ValidateCase struct {
	Name string
	Raw  string
	OK   bool
}

// AssertValidateCases runs tool.Validate over each case as a subtest, asserting
// no envelope for the valid cases and an OutcomeInvalidArgs envelope for the
// invalid ones. Shared by the tool Validate tests.
func AssertValidateCases(t *testing.T, tool tools.Tool, cases []ValidateCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			_, failEnv := tool.Validate(json.RawMessage(tc.Raw))
			if tc.OK {
				assert.Nil(t, failEnv)
			} else {
				require.NotNil(t, failEnv)
				assert.Equal(t, tools.OutcomeInvalidArgs, failEnv.Outcome)
			}
		})
	}
}
