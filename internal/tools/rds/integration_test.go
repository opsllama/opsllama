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

package rds_test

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
	"github.com/aws/aws-sdk-go-v2/service/pi"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
	rdstools "github.com/devops-thiago/opsllama/internal/tools/rds"
)

// describeDBInstancesXML is a minimal RDS DescribeDBInstances (awsquery/XML)
// response for a PI-enabled instance.
const describeDBInstancesXML = `<?xml version="1.0"?>
<DescribeDBInstancesResponse xmlns="http://rds.amazonaws.com/doc/2014-10-31/">
  <DescribeDBInstancesResult>
    <DBInstances>
      <DBInstance>
        <DBInstanceIdentifier>prod-db</DBInstanceIdentifier>
        <DbiResourceId>db-ABCDEFGHIJKLMNOPQRSTU1VW2X</DbiResourceId>
        <Engine>postgres</Engine>
        <PerformanceInsightsEnabled>true</PerformanceInsightsEnabled>
      </DBInstance>
    </DBInstances>
  </DescribeDBInstancesResult>
</DescribeDBInstancesResponse>`

// TestPIDBLoad_RealSDK_OK drives rds_pi_db_load through real AWS SDK RDS and
// Performance Insights clients pointed at a local httptest server. This
// exercises the actual request serialization and response deserialization (RDS
// awsquery + PI AWS JSON 1.0) end to end — the hermetic stand-in for a
// localstack integration test, matching the cloudwatch package's pattern.
func TestPIDBLoad_RealSDK_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// PI calls carry an X-Amz-Target header (AWS JSON); RDS uses awsquery.
		if strings.Contains(r.Header.Get("X-Amz-Target"), "GetResourceMetrics") {
			w.Header().Set("Content-Type", "application/x-amz-json-1.0")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Identifier": "db-ABCDEFGHIJKLMNOPQRSTU1VW2X",
				"MetricList": []map[string]any{{
					"Key": map[string]any{"Metric": "db.load.avg"},
					"DataPoints": []map[string]any{
						{"Timestamp": 1.7e9, "Value": 1.5},
					},
				}},
			})
			return
		}
		// RDS DescribeDBInstances (awsquery → XML).
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(describeDBInstancesXML))
	}))
	t.Cleanup(srv.Close)

	piClient, rdsClient := newTestAWSClients(t, srv)
	deps := tools.Deps{
		AWS:      &clients.AWSClients{PI: piClient, RDS: rdsClient},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}

	tool := rdstools.PIDBLoadTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"db_instance_identifier":"prod-db"}`))
	require.Nil(t, failEnv)
	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeOK, env.Outcome)
	assert.Contains(t, env.Summary, "DB load")

	var series []map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &series))
	require.Len(t, series, 1)
}

func newTestAWSClients(t *testing.T, srv *httptest.Server) (*pi.Client, *awsrds.Client) {
	t.Helper()
	dir := t.TempDir()
	blankCfg := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(blankCfg, []byte("[default]\n"), 0o600))
	t.Setenv("AWS_CONFIG_FILE", blankCfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))

	cfg, err := config.LoadDefaultConfig(
		context.Background(),
		config.WithRegion("us-east-1"),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("TEST", "TEST", "")),
	)
	require.NoError(t, err)

	piClient := pi.NewFromConfig(cfg, func(o *pi.Options) {
		o.BaseEndpoint = aws.String(srv.URL)
	})
	rdsClient := awsrds.NewFromConfig(cfg, func(o *awsrds.Options) {
		o.BaseEndpoint = aws.String(srv.URL)
	})
	return piClient, rdsClient
}
