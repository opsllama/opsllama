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
	"github.com/aws/smithy-go/encoding/cbor"
	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/guard"
	"github.com/opsllama/opsllama/internal/tools"
	rdstools "github.com/opsllama/opsllama/internal/tools/rds"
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
// awsquery + PI Smithy RPC v2 CBOR) end to end — the hermetic stand-in for a
// localstack integration test, matching the cloudwatch package's pattern.
func TestPIDBLoad_RealSDK_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// PI service v1.46+ uses Smithy RPC v2 CBOR (/service/.../operation/GetResourceMetrics);
		// RDS uses awsquery (XML).
		if strings.HasSuffix(r.URL.Path, "/GetResourceMetrics") {
			w.Header().Set("Content-Type", "application/cbor")
			w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
			payload := cbor.Encode(cbor.Map{
				"Identifier": cbor.String("db-ABCDEFGHIJKLMNOPQRSTU1VW2X"),
				"MetricList": cbor.List{
					cbor.Map{
						"Key": cbor.Map{
							"Metric": cbor.String("db.load.avg"),
						},
						"DataPoints": cbor.List{
							cbor.Map{
								"Timestamp": &cbor.Tag{ID: 1, Value: cbor.Float64(1.7e9)},
								"Value":     cbor.Float64(1.5),
							},
						},
					},
				},
			})
			_, _ = w.Write(payload)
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
	require.Equal(t, tools.OutcomeOK, env.Outcome)
	require.Contains(t, env.Summary, "DB load")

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
