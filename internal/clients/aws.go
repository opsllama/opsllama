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

package clients

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/elasticache"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	"github.com/aws/aws-sdk-go-v2/service/kafka"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/opensearch"
	"github.com/aws/aws-sdk-go-v2/service/pi"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-sdk-go-v2/otelaws" //nolint:staticcheck // SA1019: otelaws was deprecated in v0.72.0; retain until AWS SDK telemetry replacement is adopted

	"github.com/opsllama/opsllama/internal/httpproxy"
)

// EKSAPI is the subset of the EKS client used by AWSClients. Declaring it as an
// interface lets callers (notably tests) inject a stub that returns controlled
// responses without depending on AWS SDK endpoint-resolution behaviour.
type EKSAPI interface {
	DescribeCluster(ctx context.Context, in *eks.DescribeClusterInput, optFns ...func(*eks.Options)) (*eks.DescribeClusterOutput, error)
	ListClusters(ctx context.Context, in *eks.ListClustersInput, optFns ...func(*eks.Options)) (*eks.ListClustersOutput, error)
}

// CloudWatchAPI is the read-only subset of the CloudWatch client used by the
// AWS provider metric and alarm tools. Declaring it as an interface lets tests
// inject a fake without reaching the AWS SDK or the network.
type CloudWatchAPI interface {
	GetMetricData(ctx context.Context, in *cloudwatch.GetMetricDataInput, optFns ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error)
	DescribeAlarms(ctx context.Context, in *cloudwatch.DescribeAlarmsInput, optFns ...func(*cloudwatch.Options)) (*cloudwatch.DescribeAlarmsOutput, error)
}

// CloudWatchLogsAPI is the read-only subset of the CloudWatch Logs client used
// by the logs-query tool (Logs Insights). Declaring it as an interface lets
// tests inject a fake without reaching the AWS SDK or the network.
type CloudWatchLogsAPI interface {
	StartQuery(ctx context.Context, in *cloudwatchlogs.StartQueryInput, optFns ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StartQueryOutput, error)
	GetQueryResults(ctx context.Context, in *cloudwatchlogs.GetQueryResultsInput, optFns ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.GetQueryResultsOutput, error)
	StopQuery(ctx context.Context, in *cloudwatchlogs.StopQueryInput, optFns ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.StopQueryOutput, error)
}

// DynamoDBAPI is the read-only subset of the DynamoDB client used by the
// AWS DynamoDB diagnostic tools. Declaring it as an interface lets tests
// inject a fake without reaching the AWS SDK or the network.
type DynamoDBAPI interface {
	DescribeTable(ctx context.Context, in *dynamodb.DescribeTableInput, optFns ...func(*dynamodb.Options)) (*dynamodb.DescribeTableOutput, error)
	DescribeTimeToLive(ctx context.Context, in *dynamodb.DescribeTimeToLiveInput, optFns ...func(*dynamodb.Options)) (*dynamodb.DescribeTimeToLiveOutput, error)
}

// ELBv2Describer is the read-only subset of the Elastic Load Balancing v2 client used by
// the AWS provider ELBv2 tools. Declaring it as an interface lets tests inject a fake.
type ELBv2Describer interface {
	DescribeTargetHealth(ctx context.Context, in *elasticloadbalancingv2.DescribeTargetHealthInput, optFns ...func(*elasticloadbalancingv2.Options)) (*elasticloadbalancingv2.DescribeTargetHealthOutput, error)
}

// RDSAPI is the read-only subset of the RDS client used by the AWS provider RDS
// diagnostic tools. Declaring it as an interface lets tests inject a fake
// without reaching the AWS SDK or the network.
type RDSAPI interface {
	DescribeDBInstances(ctx context.Context, in *rds.DescribeDBInstancesInput, optFns ...func(*rds.Options)) (*rds.DescribeDBInstancesOutput, error)
	DescribeDBClusters(ctx context.Context, in *rds.DescribeDBClustersInput, optFns ...func(*rds.Options)) (*rds.DescribeDBClustersOutput, error)
	DescribeEvents(ctx context.Context, in *rds.DescribeEventsInput, optFns ...func(*rds.Options)) (*rds.DescribeEventsOutput, error)
	DescribePendingMaintenanceActions(ctx context.Context, in *rds.DescribePendingMaintenanceActionsInput, optFns ...func(*rds.Options)) (*rds.DescribePendingMaintenanceActionsOutput, error)
}

// SQSAPI is the read-only subset of the SQS client used by the AWS provider SQS
// diagnostic tools. Only attribute and listing operations are included; the
// interface deliberately omits ReceiveMessage and any send/delete/redrive
// operations so the tools cannot read, consume, or mutate messages. Declaring
// it as an interface lets tests inject a fake without reaching the AWS SDK or
// the network.
type SQSAPI interface {
	GetQueueAttributes(ctx context.Context, in *sqs.GetQueueAttributesInput, optFns ...func(*sqs.Options)) (*sqs.GetQueueAttributesOutput, error)
	GetQueueUrl(ctx context.Context, in *sqs.GetQueueUrlInput, optFns ...func(*sqs.Options)) (*sqs.GetQueueUrlOutput, error)
	ListDeadLetterSourceQueues(ctx context.Context, in *sqs.ListDeadLetterSourceQueuesInput, optFns ...func(*sqs.Options)) (*sqs.ListDeadLetterSourceQueuesOutput, error)
}

// ElastiCacheAPI is the read-only subset of the ElastiCache client used by the
// AWS provider ElastiCache diagnostics tools. Declaring it as an interface lets
// tests inject a fake without reaching the AWS SDK or the network.
type ElastiCacheAPI interface {
	DescribeCacheClusters(ctx context.Context, in *elasticache.DescribeCacheClustersInput, optFns ...func(*elasticache.Options)) (*elasticache.DescribeCacheClustersOutput, error)
	DescribeEvents(ctx context.Context, in *elasticache.DescribeEventsInput, optFns ...func(*elasticache.Options)) (*elasticache.DescribeEventsOutput, error)
}

// OpenSearchDescriber is the read-only subset of the OpenSearch Service client used by
// the AWS provider OpenSearch diagnostics tools. Only DescribeDomain is
// included; the interface deliberately omits any create/update/delete/upgrade
// operations so the tools cannot mutate domains. Declaring it as an interface
// lets tests inject a fake without reaching the AWS SDK or the network.
type OpenSearchDescriber interface {
	DescribeDomain(ctx context.Context, in *opensearch.DescribeDomainInput, optFns ...func(*opensearch.Options)) (*opensearch.DescribeDomainOutput, error)
}

// PIAPI is the read-only subset of the RDS Performance Insights client used by
// the rds_pi_* tools. Declaring it as an interface lets tests inject a fake
// without reaching the AWS SDK or the network.
type PIAPI interface {
	GetResourceMetrics(ctx context.Context, in *pi.GetResourceMetricsInput, optFns ...func(*pi.Options)) (*pi.GetResourceMetricsOutput, error)
	DescribeDimensionKeys(ctx context.Context, in *pi.DescribeDimensionKeysInput, optFns ...func(*pi.Options)) (*pi.DescribeDimensionKeysOutput, error)
	GetDimensionKeyDetails(ctx context.Context, in *pi.GetDimensionKeyDetailsInput, optFns ...func(*pi.Options)) (*pi.GetDimensionKeyDetailsOutput, error)
}

// EC2API is the read-only subset of the EC2 client used by the AWS provider EC2
// diagnostics tools. Only Describe*/Get* operations are included; the interface
// deliberately omits any RunInstances/StartInstances/StopInstances/RebootInstances/
// TerminateInstances/volume/SSM operations so the tools cannot launch, mutate, or
// execute on instances. Declaring it as an interface lets tests inject a fake
// without reaching the AWS SDK or the network.
type EC2API interface {
	DescribeInstances(ctx context.Context, in *ec2.DescribeInstancesInput, optFns ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error)
	DescribeInstanceStatus(ctx context.Context, in *ec2.DescribeInstanceStatusInput, optFns ...func(*ec2.Options)) (*ec2.DescribeInstanceStatusOutput, error)
	GetConsoleOutput(ctx context.Context, in *ec2.GetConsoleOutputInput, optFns ...func(*ec2.Options)) (*ec2.GetConsoleOutputOutput, error)
	DescribeSpotInstanceRequests(ctx context.Context, in *ec2.DescribeSpotInstanceRequestsInput, optFns ...func(*ec2.Options)) (*ec2.DescribeSpotInstanceRequestsOutput, error)
}

// ECSAPI is the subset of the ECS client used by the AWS provider ECS tools.
// Declaring it as an interface lets tests inject a fake.
type ECSAPI interface {
	DescribeServices(ctx context.Context, in *ecs.DescribeServicesInput, optFns ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error)
	ListTasks(ctx context.Context, in *ecs.ListTasksInput, optFns ...func(*ecs.Options)) (*ecs.ListTasksOutput, error)
	DescribeTasks(ctx context.Context, in *ecs.DescribeTasksInput, optFns ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error)
	DescribeTaskDefinition(ctx context.Context, in *ecs.DescribeTaskDefinitionInput, optFns ...func(*ecs.Options)) (*ecs.DescribeTaskDefinitionOutput, error)
}

// KafkaAPI is the read-only subset of the AWS MSK (kafka) client used by the AWS
// provider MSK diagnostics tools. Only the Describe*/Get* control-plane
// operations the tools actually call are included; the interface deliberately
// omits any cluster create/update/delete or topic/record operations so the tools
// cannot mutate clusters or produce/consume records. Declaring it as an interface
// lets tests inject a fake without reaching the AWS SDK or the network.
type KafkaAPI interface {
	DescribeCluster(ctx context.Context, in *kafka.DescribeClusterInput, optFns ...func(*kafka.Options)) (*kafka.DescribeClusterOutput, error)
	GetBootstrapBrokers(ctx context.Context, in *kafka.GetBootstrapBrokersInput, optFns ...func(*kafka.Options)) (*kafka.GetBootstrapBrokersOutput, error)
}

// LambdaAPI is the read-only subset of the Lambda client used by the AWS provider
// Lambda diagnostic tools. Declaring it as an interface lets tests inject a fake.
type LambdaAPI interface {
	GetFunction(ctx context.Context, in *lambda.GetFunctionInput, optFns ...func(*lambda.Options)) (*lambda.GetFunctionOutput, error)
	GetFunctionConfiguration(ctx context.Context, in *lambda.GetFunctionConfigurationInput, optFns ...func(*lambda.Options)) (*lambda.GetFunctionConfigurationOutput, error)
	ListEventSourceMappings(ctx context.Context, in *lambda.ListEventSourceMappingsInput, optFns ...func(*lambda.Options)) (*lambda.ListEventSourceMappingsOutput, error)
}

// AWSClients bundles the AWS SDK clients needed for EKS discovery and the AWS
// provider observability tools.
type AWSClients struct {
	EKS            EKSAPI
	CloudWatch     CloudWatchAPI
	CloudWatchLogs CloudWatchLogsAPI
	DynamoDB       DynamoDBAPI
	ELBv2          ELBv2Describer
	RDS            RDSAPI
	SQS            SQSAPI
	ElastiCache    ElastiCacheAPI
	OpenSearch     OpenSearchDescriber
	PI             PIAPI
	EC2            EC2API
	ECS            ECSAPI
	Kafka          KafkaAPI
	Lambda         LambdaAPI
	Config         aws.Config
}

// loadAWSConfig loads AWS SDK v2 config from the shared credential chain with
// optional profile, region, and proxy overrides. When proxyURL is set it takes
// precedence over HTTPS_PROXY while preserving custom CA bundles configured via
// AWS_CA_BUNDLE or ca_bundle in the profile.
func loadAWSConfig(ctx context.Context, profile, region, proxyURL string) (aws.Config, error) {
	var opts []func(*config.LoadOptions) error

	if profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(profile))
	}
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}
	if proxyURL != "" {
		configure, err := httpproxy.TransportOption(proxyURL)
		if err != nil {
			return aws.Config{}, fmt.Errorf("aws: proxy transport: %w", err)
		}
		// The SDK adds a custom CA bundle (AWS_CA_BUNDLE or ca_bundle in the
		// profile) only to its own BuildableClient, so set the proxy through
		// a transport option instead of replacing the client.
		opts = append(opts, config.WithHTTPClient(
			awshttp.NewBuildableClient().WithTransportOptions(configure),
		))
	}

	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return aws.Config{}, fmt.Errorf("aws: load config: %w", err)
	}
	if cfg.Region == "" {
		return aws.Config{}, errors.New("aws: region is required; set --region, AWS_REGION, or configure it in your AWS profile")
	}
	return cfg, nil
}

// NewAWSClients loads AWS config from the shared credential chain and
// constructs the EKS client. Profile and region may be empty strings
// to use SDK defaults. When proxyURL is set it takes precedence over
// HTTPS_PROXY for AWS SDK HTTP calls.
func NewAWSClients(ctx context.Context, profile, region, proxyURL string) (*AWSClients, error) {
	cfg, err := loadAWSConfig(ctx, profile, region, proxyURL)
	if err != nil {
		return nil, err
	}

	otelaws.AppendMiddlewares(&cfg.APIOptions)

	return &AWSClients{
		EKS:            eks.NewFromConfig(cfg),
		CloudWatch:     cloudwatch.NewFromConfig(cfg),
		CloudWatchLogs: cloudwatchlogs.NewFromConfig(cfg),
		DynamoDB:       dynamodb.NewFromConfig(cfg),
		ELBv2:          elasticloadbalancingv2.NewFromConfig(cfg),
		RDS:            rds.NewFromConfig(cfg),
		SQS:            sqs.NewFromConfig(cfg),
		ElastiCache:    elasticache.NewFromConfig(cfg),
		OpenSearch:     opensearch.NewFromConfig(cfg),
		PI:             pi.NewFromConfig(cfg),
		EC2:            ec2.NewFromConfig(cfg),
		ECS:            ecs.NewFromConfig(cfg),
		Kafka:          kafka.NewFromConfig(cfg),
		Lambda:         lambda.NewFromConfig(cfg),
		Config:         cfg,
	}, nil
}

// ListClusters returns all EKS cluster names in the resolved region.
func (a *AWSClients) ListClusters(ctx context.Context) ([]string, error) {
	var names []string
	var nextToken *string
	for {
		out, err := a.EKS.ListClusters(ctx, &eks.ListClustersInput{NextToken: nextToken})
		if err != nil {
			return nil, fmt.Errorf("eks: list clusters: %w", err)
		}
		names = append(names, out.Clusters...)
		if out.NextToken == nil {
			break
		}
		nextToken = out.NextToken
	}
	return names, nil
}

// DescribeCluster returns the EKS cluster details needed to build a kubeconfig.
func (a *AWSClients) DescribeCluster(ctx context.Context, name string) (*eksTypes.Cluster, error) {
	out, err := a.EKS.DescribeCluster(ctx, &eks.DescribeClusterInput{Name: aws.String(name)})
	if err != nil {
		return nil, fmt.Errorf("eks: describe cluster %q: %w", name, err)
	}
	return out.Cluster, nil
}
