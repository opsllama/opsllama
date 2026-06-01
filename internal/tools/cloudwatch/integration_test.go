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

package cloudwatch_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	cwtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
)

// TestLogsQuery_RealSDK_OK drives cloudwatch_logs_query through a real AWS SDK
// CloudWatch Logs client pointed at a local httptest server. This exercises the
// actual request serialization and response deserialization (AWS JSON 1.1) end
// to end — the hermetic stand-in for a localstack integration test, matching
// the pattern used by the EKS tools.
func TestLogsQuery_RealSDK_OK(t *testing.T) {
	defer cwtools.SetPollTimingForTest(time.Millisecond, 5*time.Second)()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.Header.Get("X-Amz-Target")
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch {
		case strings.HasSuffix(target, "StartQuery"):
			_, _ = w.Write([]byte(`{"queryId":"q-123"}`))
		case strings.HasSuffix(target, "GetQueryResults"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "Complete",
				"results": [][]map[string]string{{
					{"field": "@timestamp", "value": "2026-05-31 12:00:00.000"},
					{"field": "@message", "value": "request completed"},
				}},
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)

	cwl := newTestLogsClient(t, srv)
	deps := tools.Deps{
		AWS:      &clients.AWSClients{CloudWatchLogs: cwl},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}

	tool := cwtools.LogsQueryTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"log_group_names":["/aws/lambda/fn"],"query_string":"fields @timestamp, @message | limit 1"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)

	var rows []map[string]string
	require.NoError(t, json.Unmarshal(env.Data, &rows))
	require.Len(t, rows, 1)
	assert.Equal(t, "request completed", rows[0]["@message"])
}

func newTestLogsClient(t *testing.T, srv *httptest.Server) *cloudwatchlogs.Client {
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
	return cloudwatchlogs.NewFromConfig(cfg, func(o *cloudwatchlogs.Options) {
		o.BaseEndpoint = aws.String(srv.URL)
	})
}
