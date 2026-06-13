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

package opensearch

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/opensearch"
	ostypes "github.com/aws/aws-sdk-go-v2/service/opensearch/types"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// ─── fakes ──────────────────────────────────────────────────────────────────

type fakeOS struct {
	out  *opensearch.DescribeDomainOutput
	err  error
	last *opensearch.DescribeDomainInput
}

func (f *fakeOS) DescribeDomain(_ context.Context, in *opensearch.DescribeDomainInput, _ ...func(*opensearch.Options)) (*opensearch.DescribeDomainOutput, error) {
	f.last = in
	return f.out, f.err
}

type fakeCW struct {
	getOut    *cloudwatch.GetMetricDataOutput
	getErr    error
	lastGetIn *cloudwatch.GetMetricDataInput
}

func (f *fakeCW) GetMetricData(_ context.Context, in *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	f.lastGetIn = in
	return f.getOut, f.getErr
}

func (f *fakeCW) DescribeAlarms(_ context.Context, _ *cloudwatch.DescribeAlarmsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error) {
	return &cloudwatch.DescribeAlarmsOutput{}, nil
}

func osDeps(os clients.OpenSearchDescriber, cw clients.CloudWatchAPI) tools.Deps {
	return tools.Deps{
		AWS: &clients.AWSClients{
			OpenSearch: os,
			CloudWatch: cw,
			Config: aws.Config{
				Region:      "us-east-1",
				Credentials: credentials.NewStaticCredentialsProvider("AKIDTEST", "SECRETTEST", ""),
			},
		},
		Breakers: guard.NewBreakers(),
		Limits:   tools.Limits{MaxToolBytes: 64 * 1024},
	}
}

func domainStatus() *ostypes.DomainStatus {
	return &ostypes.DomainStatus{
		ARN:           aws.String("arn:aws:es:us-east-1:123456789012:domain/prod-logs"),
		DomainId:      aws.String("123456789012/prod-logs"),
		DomainName:    aws.String("prod-logs"),
		EngineVersion: aws.String("OpenSearch_2.13"),
		Endpoint:      aws.String("search-prod-logs-abc123.us-east-1.es.amazonaws.com"),
		Created:       aws.Bool(true),
		Processing:    aws.Bool(false),
		ClusterConfig: &ostypes.ClusterConfig{
			InstanceType:           ostypes.OpenSearchPartitionInstanceType("r6g.large.search"),
			InstanceCount:          aws.Int32(4),
			DedicatedMasterEnabled: aws.Bool(true),
			DedicatedMasterCount:   aws.Int32(3),
			ZoneAwarenessEnabled:   aws.Bool(true),
		},
		EBSOptions: &ostypes.EBSOptions{
			EBSEnabled: aws.Bool(true),
			VolumeType: ostypes.VolumeType("gp3"),
			VolumeSize: aws.Int32(100),
		},
	}
}

// ─── opensearch_describe_domain ─────────────────────────────────────────────

func TestDescribeDomain_Metadata(t *testing.T) {
	tool := DescribeDomainTool{}
	require.Equal(t, "opensearch_describe_domain", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestDescribeDomain_Success(t *testing.T) {
	os := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	tool := DescribeDomainTool{}
	args, env := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	require.Nil(t, env)
	res, err := tool.Execute(context.Background(), args, osDeps(os, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, res.Outcome)
	require.Equal(t, "prod-logs", aws.ToString(os.last.DomainName))
	require.Contains(t, res.Summary, "engine=OpenSearch_2.13")
	require.Contains(t, res.NextTools, "opensearch_get_cluster_health")

	var info domainInfo
	require.NoError(t, json.Unmarshal(res.Data, &info))
	require.Equal(t, "prod-logs", info.Name)
	require.NotNil(t, info.Cluster)
	require.Equal(t, int32(4), info.Cluster.InstanceCount)
	require.True(t, info.Cluster.DedicatedMasterEnabled)
	require.NotNil(t, info.EBS)
	require.Equal(t, int32(100), info.EBS.VolumeSize)
}

func TestDescribeDomain_NotFound(t *testing.T) {
	// The real DescribeDomain API returns ResourceNotFoundException for a
	// non-existent domain; the tool must map that to a clean OK/not-found.
	os := &fakeOS{err: &ostypes.ResourceNotFoundException{Message: aws.String("domain not found")}}
	tool := DescribeDomainTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"missing"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(os, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, res.Outcome)
	require.Contains(t, res.Summary, "No OpenSearch domain found")
}

func TestDescribeDomain_NilStatusDefensive(t *testing.T) {
	// Defensive: a nil DomainStatus without an error is treated as not-found.
	os := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: nil}}
	tool := DescribeDomainTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"missing"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(os, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, res.Outcome)
	require.Contains(t, res.Summary, "No OpenSearch domain found")
}

func TestDescribeDomain_RequiresClient(t *testing.T) {
	tool := DescribeDomainTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, tools.Deps{Breakers: guard.NewBreakers()})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
	require.Contains(t, res.Summary, "--enable-opensearch")
}

func TestDescribeDomain_SDKError(t *testing.T) {
	os := &fakeOS{err: errors.New("AccessDenied")}
	tool := DescribeDomainTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(os, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
}

func TestDescribeDomain_ValidateErrors(t *testing.T) {
	tool := DescribeDomainTool{}
	_, env := tool.Validate(json.RawMessage(`{"domain_name":"  "}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	_, env = tool.Validate(json.RawMessage(`{"domain_name":"` + strings.Repeat("x", 29) + `"}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	_, env = tool.Validate(json.RawMessage(`{`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// ─── opensearch_get_cluster_health ──────────────────────────────────────────

func TestGetClusterHealth_Metadata(t *testing.T) {
	tool := GetClusterHealthTool{}
	require.Equal(t, "opensearch_get_cluster_health", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetClusterHealth_Success(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "cluster_health.json"))
	require.NoError(t, err)

	var capturedEndpoint string
	restore := stubHealthFetcher(func(_ context.Context, _ aws.Config, endpoint string, _ int) ([]byte, int, error) {
		capturedEndpoint = endpoint
		return fixture, 200, nil
	})
	defer restore()

	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	tool := GetClusterHealthTool{}
	args, env := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	require.Nil(t, env)
	res, err := tool.Execute(context.Background(), args, osDeps(osc, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, res.Outcome)
	require.Equal(t, "search-prod-logs-abc123.us-east-1.es.amazonaws.com", capturedEndpoint)
	require.Contains(t, res.Summary, "health=green")

	var health clusterHealth
	require.NoError(t, json.Unmarshal(res.Data, &health))
	require.Equal(t, "green", health.Status)
	require.Equal(t, 6, health.NumberOfNodes)
	require.InDelta(t, 100.0, health.ActiveShardsPercent, 0.0001)
}

func TestGetClusterHealth_NoEndpoint(t *testing.T) {
	status := domainStatus()
	status.Endpoint = nil
	status.Endpoints = nil
	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: status}}
	tool := GetClusterHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
	require.Contains(t, res.Summary, "no reachable endpoint")
}

func TestGetClusterHealth_VPCEndpointFallback(t *testing.T) {
	status := domainStatus()
	status.Endpoint = nil
	status.Endpoints = map[string]string{"vpc": "vpc-prod-logs-xyz.us-east-1.es.amazonaws.com"}

	var capturedEndpoint string
	restore := stubHealthFetcher(func(_ context.Context, _ aws.Config, endpoint string, _ int) ([]byte, int, error) {
		capturedEndpoint = endpoint
		return []byte(`{"status":"yellow","number_of_nodes":3}`), 200, nil
	})
	defer restore()

	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: status}}
	tool := GetClusterHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, res.Outcome)
	require.Equal(t, "vpc-prod-logs-xyz.us-east-1.es.amazonaws.com", capturedEndpoint)
	require.Contains(t, res.Summary, "health=yellow")
}

func TestGetClusterHealth_HTTPError(t *testing.T) {
	restore := stubHealthFetcher(func(_ context.Context, _ aws.Config, _ string, _ int) ([]byte, int, error) {
		return []byte(`{"message":"forbidden"}`), 403, nil
	})
	defer restore()

	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	tool := GetClusterHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeBlocked, res.Outcome)
}

func TestGetClusterHealth_ServerError(t *testing.T) {
	restore := stubHealthFetcher(func(_ context.Context, _ aws.Config, _ string, _ int) ([]byte, int, error) {
		return []byte(`{"message":"internal error"}`), 503, nil
	})
	defer restore()

	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	tool := GetClusterHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, nil))
	// A 5xx must be wrapped into a retryable envelope, not bubble out as an error.
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
	require.True(t, res.Retryable)
}

func TestGetClusterHealth_BadJSON(t *testing.T) {
	restore := stubHealthFetcher(func(_ context.Context, _ aws.Config, _ string, _ int) ([]byte, int, error) {
		return []byte(`not json`), 200, nil
	})
	defer restore()

	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	tool := GetClusterHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
	require.Contains(t, res.Summary, "could not be parsed")
}

func TestGetClusterHealth_NotFound(t *testing.T) {
	osc := &fakeOS{err: &ostypes.ResourceNotFoundException{Message: aws.String("domain not found")}}
	tool := GetClusterHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"missing"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, res.Outcome)
	require.Contains(t, res.Summary, "No OpenSearch domain found")
}

// ─── opensearch_get_capacity_metrics ────────────────────────────────────────

func TestGetCapacityMetrics_Metadata(t *testing.T) {
	tool := GetCapacityMetricsTool{}
	require.Equal(t, "opensearch_get_capacity_metrics", tool.Name())
	require.NotEmpty(t, tool.Description())
	require.NotEmpty(t, tool.Schema())
}

func TestGetCapacityMetrics_Success(t *testing.T) {
	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id:     aws.String("m0"),
			Label:  aws.String("ClusterIndexWritesBlocked"),
			Values: []float64{0},
		}},
	}}
	tool := GetCapacityMetricsTool{}
	args, env := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	require.Nil(t, env)
	res, err := tool.Execute(context.Background(), args, osDeps(osc, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, res.Outcome)

	// ClientId dimension must be derived from the domain ARN, not model-supplied.
	require.NotNil(t, cw.lastGetIn)
	require.NotEmpty(t, cw.lastGetIn.MetricDataQueries)
	dims := cw.lastGetIn.MetricDataQueries[0].MetricStat.Metric.Dimensions
	var clientID, domainName string
	for _, d := range dims {
		switch aws.ToString(d.Name) {
		case "ClientId":
			clientID = aws.ToString(d.Value)
		case "DomainName":
			domainName = aws.ToString(d.Value)
		}
	}
	require.Equal(t, "123456789012", clientID)
	require.Equal(t, "prod-logs", domainName)
	require.Equal(t, "AWS/ES", aws.ToString(cw.lastGetIn.MetricDataQueries[0].MetricStat.Metric.Namespace))
}

func TestGetCapacityMetrics_RequiresCloudWatch(t *testing.T) {
	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	deps := osDeps(osc, nil)
	tool := GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
	require.Contains(t, res.Summary, "--enable-opensearch")
}

func TestGetCapacityMetrics_PeriodValidation(t *testing.T) {
	tool := GetCapacityMetricsTool{}
	_, env := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs","period":45}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	// 0 defaults to 60.
	args, env := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	require.Nil(t, env)
	require.Equal(t, int32(defaultMetricPeriod), args.(GetCapacityMetricsArgs).Period)
}

func TestGetClusterHealth_RequiresClient(t *testing.T) {
	tool := GetClusterHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, tools.Deps{Breakers: guard.NewBreakers()})
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
	require.Contains(t, res.Summary, "--enable-opensearch")
}

func TestGetClusterHealth_SDKError(t *testing.T) {
	osc := &fakeOS{err: errors.New("AccessDenied")}
	tool := GetClusterHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
}

func TestGetClusterHealth_FetcherError(t *testing.T) {
	restore := stubHealthFetcher(func(_ context.Context, _ aws.Config, _ string, _ int) ([]byte, int, error) {
		return nil, 0, errors.New("connection refused")
	})
	defer restore()

	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	tool := GetClusterHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, nil))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
	require.Contains(t, res.Summary, "_cluster/health request failed")
}

func TestGetCapacityMetrics_NotFound(t *testing.T) {
	osc := &fakeOS{err: &ostypes.ResourceNotFoundException{Message: aws.String("domain not found")}}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{}}
	tool := GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"missing"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, res.Outcome)
	require.Contains(t, res.Summary, "No OpenSearch domain found")
}

func TestGetCapacityMetrics_SDKError(t *testing.T) {
	osc := &fakeOS{err: errors.New("AccessDenied")}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{}}
	tool := GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
}

func TestGetCapacityMetrics_BadARN(t *testing.T) {
	status := domainStatus()
	status.ARN = aws.String("not-an-arn")
	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: status}}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{}}
	tool := GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
	require.Contains(t, res.Summary, "could not resolve account id")
}

func TestGetCapacityMetrics_CloudWatchError(t *testing.T) {
	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	cw := &fakeCW{getErr: errors.New("Throttling")}
	tool := GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
}

func TestGetCapacityMetrics_BadWindow(t *testing.T) {
	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{}}
	tool := GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs","start_time":"not-a-time"}`))
	res, err := tool.Execute(context.Background(), args, osDeps(osc, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, res.Outcome)
}

func TestDescribeDomain_ContextCanceled(t *testing.T) {
	osc := &fakeOS{err: context.Canceled}
	tool := DescribeDomainTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	_, err := tool.Execute(context.Background(), args, osDeps(osc, nil))
	require.ErrorIs(t, err, context.Canceled)
}

func TestDescribeDomain_Truncated(t *testing.T) {
	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	deps := osDeps(osc, nil)
	deps.Limits.MaxToolBytes = 16 // force truncation
	tool := DescribeDomainTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, res.Truncated)
	require.Contains(t, res.Summary, "truncated")
}

func TestGetCapacityMetrics_ValidateBadDomain(t *testing.T) {
	tool := GetCapacityMetricsTool{}
	_, env := tool.Validate(json.RawMessage(`{"domain_name":"ab"}`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestGetClusterHealth_ValidateBadJSON(t *testing.T) {
	tool := GetClusterHealthTool{}
	_, env := tool.Validate(json.RawMessage(`{`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

// TestDescribeDomain_MinimalNoBreakers exercises the no-breaker fallback in
// withOpenSearchBreaker and the nil-ClusterConfig branches of the summary.
func TestDescribeDomain_MinimalNoBreakers(t *testing.T) {
	status := &ostypes.DomainStatus{
		ARN:           aws.String("arn:aws:es:us-east-1:123456789012:domain/prod-logs"),
		DomainName:    aws.String("prod-logs"),
		EngineVersion: aws.String("OpenSearch_2.13"),
	}
	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: status}}
	deps := tools.Deps{
		AWS:    &clients.AWSClients{OpenSearch: osc},
		Limits: tools.Limits{MaxToolBytes: 64 * 1024},
	}
	tool := DescribeDomainTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeOK, res.Outcome)
	require.Contains(t, res.Summary, "nodes=0")
}

func TestSignedClusterHealthGet_NetworkError(t *testing.T) {
	cfg := aws.Config{
		Region:      "us-east-1",
		Credentials: credentials.NewStaticCredentialsProvider("AKID", "SECRET", ""),
	}
	// Port 1 is unroutable; the signed request is built and the HTTP call fails fast.
	_, _, err := signedClusterHealthGet(context.Background(), cfg, "127.0.0.1:1", 1024)
	require.Error(t, err)
}

type errCredsProvider struct{}

func (errCredsProvider) Retrieve(context.Context) (aws.Credentials, error) {
	return aws.Credentials{}, errors.New("no credentials")
}

func TestBuildSignedHealthRequest_CredsError(t *testing.T) {
	cfg := aws.Config{Region: "us-east-1", Credentials: errCredsProvider{}}
	_, err := buildSignedHealthRequest(context.Background(), cfg, "search-x.us-east-1.es.amazonaws.com")
	require.Error(t, err)
	require.Contains(t, err.Error(), "credentials")
}

func TestGetClusterHealth_ContextCanceled(t *testing.T) {
	osc := &fakeOS{err: context.Canceled}
	tool := GetClusterHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	_, err := tool.Execute(context.Background(), args, osDeps(osc, nil))
	require.ErrorIs(t, err, context.Canceled)
}

func TestGetClusterHealth_Truncated(t *testing.T) {
	restore := stubHealthFetcher(func(_ context.Context, _ aws.Config, _ string, _ int) ([]byte, int, error) {
		return []byte(`{"status":"green","number_of_nodes":6}`), 200, nil
	})
	defer restore()

	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	deps := osDeps(osc, nil)
	deps.Limits.MaxToolBytes = 8 // force truncation
	tool := GetClusterHealthTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, res.Truncated)
	require.Contains(t, res.Summary, "truncated")
}

func TestGetCapacityMetrics_RequiresOpenSearchClient(t *testing.T) {
	deps := tools.Deps{AWS: &clients.AWSClients{}, Breakers: guard.NewBreakers()}
	tool := GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeError, res.Outcome)
	require.Contains(t, res.Summary, "--enable-opensearch")
}

func TestGetCapacityMetrics_ContextCanceled(t *testing.T) {
	osc := &fakeOS{err: context.Canceled}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{}}
	tool := GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	_, err := tool.Execute(context.Background(), args, osDeps(osc, cw))
	require.ErrorIs(t, err, context.Canceled)
}

func TestGetCapacityMetrics_DatapointCapExceeded(t *testing.T) {
	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{}}
	// An 8h window at the default 60s period across 4 metrics exceeds the
	// per-request datapoint cap, so FetchMetrics returns an invalid_args envelope.
	end := time.Now().UTC()
	start := end.Add(-8 * time.Hour)
	raw := `{"domain_name":"prod-logs","start_time":"` + start.Format(time.RFC3339) +
		`","end_time":"` + end.Format(time.RFC3339) + `"}`
	tool := GetCapacityMetricsTool{}
	args, env := tool.Validate(json.RawMessage(raw))
	require.Nil(t, env)
	res, err := tool.Execute(context.Background(), args, osDeps(osc, cw))
	require.NoError(t, err)
	require.Equal(t, tools.OutcomeInvalidArgs, res.Outcome)
}

func TestGetCapacityMetrics_Truncated(t *testing.T) {
	osc := &fakeOS{out: &opensearch.DescribeDomainOutput{DomainStatus: domainStatus()}}
	cw := &fakeCW{getOut: &cloudwatch.GetMetricDataOutput{
		MetricDataResults: []cwtypes.MetricDataResult{{
			Id:     aws.String("m0"),
			Label:  aws.String("CPUUtilization"),
			Values: []float64{1, 2, 3},
		}},
	}}
	deps := osDeps(osc, cw)
	deps.Limits.MaxToolBytes = 8 // force truncation
	tool := GetCapacityMetricsTool{}
	args, _ := tool.Validate(json.RawMessage(`{"domain_name":"prod-logs"}`))
	res, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	require.True(t, res.Truncated)
	require.Contains(t, res.Summary, "truncated")
}

func TestSignedClusterHealthGet_BuildError(t *testing.T) {
	// A failing credentials provider makes request building fail, exercising the
	// error branch of signedClusterHealthGet (before any HTTP call).
	cfg := aws.Config{Region: "us-east-1", Credentials: errCredsProvider{}}
	_, _, err := signedClusterHealthGet(context.Background(), cfg, "search-x.us-east-1.es.amazonaws.com", 1024)
	require.Error(t, err)
}

func TestBuildSignedHealthRequest_BadEndpoint(t *testing.T) {
	cfg := aws.Config{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("AKID", "SECRET", "")}
	// A control character in the host makes http.NewRequestWithContext fail.
	_, err := buildSignedHealthRequest(context.Background(), cfg, "bad\x7fhost")
	require.Error(t, err)
}

// ─── helpers ────────────────────────────────────────────────────────────────

func TestValidateDomainName_MinLength(t *testing.T) {
	_, env := validateDomainName("ab")
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "between 3 and 28")

	name, env := validateDomainName("  abc  ")
	require.Nil(t, env)
	require.Equal(t, "abc", name)
}

func TestAccountIDFromARN(t *testing.T) {
	require.Equal(t, "123456789012", accountIDFromARN("arn:aws:es:us-east-1:123456789012:domain/prod-logs"))
	require.Empty(t, accountIDFromARN("not-an-arn"))
	require.Empty(t, accountIDFromARN(""))
	// Partial ARN missing the resource component must not yield a ClientId.
	require.Empty(t, accountIDFromARN("arn:aws:es:us-east-1:123456789012"))
	// Full segment count but empty resource / account id.
	require.Empty(t, accountIDFromARN("arn:aws:es:us-east-1:123456789012:"))
	require.Empty(t, accountIDFromARN("arn:aws:es:us-east-1::domain/prod-logs"))
}

func TestBuildSignedHealthRequest_SignsWithES(t *testing.T) {
	deps := osDeps(nil, nil)
	req, err := buildSignedHealthRequest(context.Background(), deps.AWS.Config, "search-prod-logs-abc123.us-east-1.es.amazonaws.com")
	require.NoError(t, err)
	require.Equal(t, "https://search-prod-logs-abc123.us-east-1.es.amazonaws.com/_cluster/health", req.URL.String())
	auth := req.Header.Get("Authorization")
	require.NotEmpty(t, auth)
	// SigV4 credential scope must target the OpenSearch ("es") service in-region.
	require.Contains(t, auth, "AWS4-HMAC-SHA256")
	require.Contains(t, auth, "/us-east-1/es/aws4_request")
}

// stubHealthFetcher swaps the package-level clusterHealthFetcher for the test
// duration and returns a restore func.
func stubHealthFetcher(fn func(context.Context, aws.Config, string, int) ([]byte, int, error)) func() {
	prev := clusterHealthFetcher
	clusterHealthFetcher = fn
	return func() { clusterHealthFetcher = prev }
}
