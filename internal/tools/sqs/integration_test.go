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

package sqs_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	sqstools "github.com/devops-thiago/opsllama/internal/tools/sqs"
)

// TestGetQueueDepth_RealSDK_OK drives sqs_get_queue_depth through a real AWS SDK
// SQS client pointed at a local httptest server. This exercises the actual
// request serialization and response deserialization (AWS JSON) end to end —
// the hermetic stand-in for a localstack integration test, matching the pattern
// used by the EKS and CloudWatch tools.
func TestGetQueueDepth_RealSDK_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.Header.Get("X-Amz-Target")
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		switch {
		case strings.HasSuffix(target, "GetQueueUrl"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"QueueUrl": testQueueURL,
			})
		case strings.HasSuffix(target, "GetQueueAttributes"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Attributes": map[string]string{
					"ApproximateNumberOfMessages":           "17",
					"ApproximateNumberOfMessagesNotVisible": "2",
					"ApproximateNumberOfMessagesDelayed":    "0",
				},
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	deps := tools.Deps{
		AWS:      &clients.AWSClients{SQS: newTestSQSClient(t, srv)},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}

	tool := sqstools.GetQueueDepthTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"queue_name":"orders"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)

	var d struct {
		Visible    int64 `json:"visible"`
		InFlight   int64 `json:"in_flight"`
		TotalDepth int64 `json:"total_depth"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &d))
	assert.Equal(t, int64(17), d.Visible)
	assert.Equal(t, int64(2), d.InFlight)
	assert.Equal(t, int64(19), d.TotalDepth)
}

func newTestSQSClient(t *testing.T, srv *httptest.Server) *awssqs.Client {
	t.Helper()
	dir := t.TempDir()
	blankCfg := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(blankCfg, []byte("[default]\n"), 0o600))
	t.Setenv("AWS_CONFIG_FILE", blankCfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))

	cfg, err := config.LoadDefaultConfig(context.Background(),
		config.WithRegion("us-east-1"),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("TEST", "TEST", "")),
	)
	require.NoError(t, err)
	return awssqs.NewFromConfig(cfg, func(o *awssqs.Options) {
		o.BaseEndpoint = aws.String(srv.URL)
	})
}
