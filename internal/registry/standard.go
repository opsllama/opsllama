// Package registry provides shared tool registration for the CLI and tests.
package registry

import (
	agentpkg "github.com/devops-thiago/opsllama/internal/agent"
	"github.com/devops-thiago/opsllama/internal/tools"
	cloudwatchtools "github.com/devops-thiago/opsllama/internal/tools/cloudwatch"
	datadogtools "github.com/devops-thiago/opsllama/internal/tools/datadog"
	dynamodbtools "github.com/devops-thiago/opsllama/internal/tools/dynamodb"
	ec2tools "github.com/devops-thiago/opsllama/internal/tools/ec2"
	ecstools "github.com/devops-thiago/opsllama/internal/tools/ecs"
	ekstools "github.com/devops-thiago/opsllama/internal/tools/eks"
	elasticachetools "github.com/devops-thiago/opsllama/internal/tools/elasticache"
	elbv2tools "github.com/devops-thiago/opsllama/internal/tools/elbv2"
	gitopstools "github.com/devops-thiago/opsllama/internal/tools/gitops"
	helmtools "github.com/devops-thiago/opsllama/internal/tools/helm"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
	karpentertools "github.com/devops-thiago/opsllama/internal/tools/karpenter"
	kedatools "github.com/devops-thiago/opsllama/internal/tools/keda"
	msktools "github.com/devops-thiago/opsllama/internal/tools/msk"
	lambdatools "github.com/devops-thiago/opsllama/internal/tools/lambda"
	newrelictools "github.com/devops-thiago/opsllama/internal/tools/newrelic"
	opensearchtools "github.com/devops-thiago/opsllama/internal/tools/opensearch"
	"github.com/devops-thiago/opsllama/internal/tools/preflight"
	prometheustools "github.com/devops-thiago/opsllama/internal/tools/prometheus"
	rdstools "github.com/devops-thiago/opsllama/internal/tools/rds"
	sqstools "github.com/devops-thiago/opsllama/internal/tools/sqs"
)

// StandardOptions gates optional tool families registered with RegisterStandard.
type StandardOptions struct {
	EnableRolloutRestart bool
	EnableRolloutUndo    bool
	EnableHelmRollback   bool
	// EnableHelmRollbackDeleteStale enables deletion of resources absent from
	// the target revision during helm_rollback. Only effective together with
	// EnableHelmRollback.
	EnableHelmRollbackDeleteStale bool
	EnableArgoCD                  bool
	EnableFlux                    bool
	EnableKEDA                    bool
	EnableKarpenter               bool
	EnablePrometheus              bool
	EnableDatadog                 bool
	EnableNewRelic                bool
	EnableCloudWatch              bool
	EnableRDS                     bool
	EnableSQS                     bool
	EnableElastiCache             bool
	EnableEC2                     bool
	EnableECS                     bool
	EnableOpenSearch              bool
	EnableMSK                     bool
	EnableLambda                  bool
}

// RegisterStandard registers the baseline opsllama tool set on reg.
func RegisterStandard(reg *tools.Registry, opts StandardOptions) {
	reg.Register(preflight.Tool{})
	reg.Register(k8stools.ClusterOverviewTool{})
	reg.Register(k8stools.ListUnhealthyPodsTool{})
	reg.Register(k8stools.ListRestartedPodsTool{})
	reg.Register(k8stools.ListFailingWorkloadsTool{})
	reg.Register(k8stools.GetWorkloadStatusTool{})
	reg.Register(k8stools.GetPodTool{})
	reg.Register(k8stools.GetPodEventsTool{})
	reg.Register(k8stools.GetPodRestartEvidenceTool{})
	reg.Register(k8stools.GetPodLogsTool{})
	reg.Register(k8stools.TopNodesTool{})
	reg.Register(k8stools.TopPodsTool{})
	reg.Register(k8stools.ListWarningEventsTool{})
	reg.Register(k8stools.ListNodesTool{})
	reg.Register(k8stools.DescribeNodeTool{})
	reg.Register(k8stools.GetNodeEventsTool{})
	reg.Register(k8stools.GetResourceQuotasTool{})
	reg.Register(k8stools.ListPendingPVCsTool{})
	reg.Register(k8stools.CheckEndpointsTool{})
	reg.Register(ekstools.ListClustersTool{})
	reg.Register(ekstools.DescribeClusterTool{})
	reg.Register(helmtools.ListReleasesTool{})
	reg.Register(helmtools.GetValuesTool{})
	reg.Register(helmtools.GetManifestTool{})
	reg.Register(helmtools.ReleaseHistoryTool{})

	registerGatedTools(reg, opts)
	reg.Register(agentpkg.FinalReportTool{})
}

func registerGatedTools(reg *tools.Registry, opts StandardOptions) {
	if opts.EnableRolloutRestart {
		reg.Register(k8stools.RolloutRestartTool{})
		reg.Register(k8stools.WatchRolloutStatusTool{})
		reg.Register(k8stools.PollOperationTool{})
	}
	if opts.EnableRolloutUndo {
		reg.Register(k8stools.RolloutUndoTool{})
	}
	if opts.EnableHelmRollback {
		reg.Register(helmtools.RollbackTool{DeleteStale: opts.EnableHelmRollbackDeleteStale})
	}
	if opts.EnableArgoCD {
		reg.Register(gitopstools.ArgoListAppsTool{})
		reg.Register(gitopstools.ArgoGetAppTool{})
	}
	if opts.EnableFlux {
		reg.Register(gitopstools.FluxListKustomizationsTool{})
		reg.Register(gitopstools.FluxListHelmReleasesTool{})
	}
	if opts.EnableKEDA {
		reg.Register(kedatools.ListScaledObjectsTool{})
		reg.Register(kedatools.ListScaledJobsTool{})
		reg.Register(kedatools.GetScaledObjectTool{})
	}
	if opts.EnableKarpenter {
		reg.Register(karpentertools.ListNodePoolsTool{})
		reg.Register(karpentertools.ListNodeClaimsTool{})
		reg.Register(karpentertools.GetNodePoolTool{})
	}
	if opts.EnablePrometheus {
		reg.Register(prometheustools.ListMetricsTool{})
		reg.Register(prometheustools.GetLabelNamesTool{})
		reg.Register(prometheustools.GetLabelValuesTool{})
		reg.Register(prometheustools.ListAlertsTool{})
		reg.Register(prometheustools.ListRulesTool{})
		reg.Register(prometheustools.QueryTool{})
		reg.Register(prometheustools.QueryRangeTool{})
	}
	if opts.EnableDatadog {
		reg.Register(datadogtools.QueryMetricsTool{})
		reg.Register(datadogtools.ListMonitorsTool{})
	}
	if opts.EnableNewRelic {
		reg.Register(newrelictools.NRQLQueryTool{})
	}
	registerAWSGatedTools(reg, opts)
}

func registerAWSGatedTools(reg *tools.Registry, opts StandardOptions) {
	if opts.EnableCloudWatch {
		reg.Register(cloudwatchtools.GetMetricTool{})
		reg.Register(cloudwatchtools.DescribeAlarmsTool{})
		reg.Register(cloudwatchtools.LogsQueryTool{})
		reg.Register(dynamodbtools.DescribeTableTool{})
		reg.Register(dynamodbtools.GetThrottleMetricsTool{})
		reg.Register(dynamodbtools.GetCapacityMetricsTool{})
		reg.Register(dynamodbtools.GetLatencyMetricsTool{})
		reg.Register(elbv2tools.DescribeTargetGroupHealthTool{})
		reg.Register(elbv2tools.Get5xxMetricTool{})
		reg.Register(elbv2tools.GetLatencyMetricTool{})
		reg.Register(elbv2tools.GetConnectionMetricsTool{})
	}
	if opts.EnableRDS {
		reg.Register(rdstools.DescribeInstanceTool{})
		reg.Register(rdstools.DescribeClusterTool{})
		reg.Register(rdstools.DescribeEventsTool{})
		reg.Register(rdstools.DescribePendingMaintenanceTool{})
		reg.Register(rdstools.GetConnectionsMetricTool{})
		reg.Register(rdstools.GetIOMetricsTool{})
		reg.Register(rdstools.GetCapacityMetricsTool{})
		// Performance Insights + log-backed root-cause tools (#193).
		reg.Register(rdstools.PIDBLoadTool{})
		reg.Register(rdstools.PITopSQLTool{})
		reg.Register(rdstools.PISQLTextTool{})
		reg.Register(rdstools.SlowLogTool{})
		reg.Register(rdstools.EnhancedOSMetricsTool{})
	}
	if opts.EnableSQS {
		reg.Register(sqstools.GetQueueDepthTool{})
		reg.Register(sqstools.GetAgeOfOldestMessageTool{})
		reg.Register(sqstools.GetThroughputMetricsTool{})
		reg.Register(sqstools.DescribeDLQTool{})
	}
	if opts.EnableElastiCache {
		reg.Register(elasticachetools.DescribeClusterTool{})
		reg.Register(elasticachetools.GetEvictionsMetricTool{})
		reg.Register(elasticachetools.GetReplicationLagMetricTool{})
		reg.Register(elasticachetools.GetCapacityMetricsTool{})
		reg.Register(elasticachetools.DescribeEventsTool{})
	}
	if opts.EnableEC2 {
		reg.Register(ec2tools.DescribeInstanceTool{})
		reg.Register(ec2tools.GetInstanceStatusTool{})
		reg.Register(ec2tools.GetConsoleOutputTool{})
		reg.Register(ec2tools.GetMetricsTool{})
		reg.Register(ec2tools.DescribeSpotInterruptionsTool{})
	}
	if opts.EnableECS {
		reg.Register(ecstools.DescribeServiceTool{})
		reg.Register(ecstools.ListStoppedTasksTool{})
		reg.Register(ecstools.DescribeTaskTool{})
		reg.Register(ecstools.DescribeTaskDefTool{})
		reg.Register(ecstools.GetServiceMetricsTool{})
	}
	if opts.EnableOpenSearch {
		reg.Register(opensearchtools.DescribeDomainTool{})
		reg.Register(opensearchtools.GetClusterHealthTool{})
		reg.Register(opensearchtools.GetCapacityMetricsTool{})
	}
	if opts.EnableMSK {
		reg.Register(msktools.DescribeClusterTool{})
		reg.Register(msktools.GetPartitionLagMetricTool{})
		reg.Register(msktools.GetBrokerMetricsTool{})
	}
	if opts.EnableLambda {
		reg.Register(lambdatools.GetFunctionTool{})
		reg.Register(lambdatools.GetInvocationMetricsTool{})
		reg.Register(lambdatools.DescribeEventSourceMappingsTool{})
		reg.Register(lambdatools.QueryErrorLogsTool{})
	}
}
