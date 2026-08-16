package registry_test

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/registry"
	"github.com/devops-thiago/opsllama/internal/tools"
	helmtools "github.com/devops-thiago/opsllama/internal/tools/helm"
)

func TestRegisterStandard_BaselineTools(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{})

	alwaysPresent := []string{
		"target_preflight",
		"k8s_list_unhealthy_pods",
		"k8s_list_restarted_pods",
		"k8s_list_failing_workloads",
		"k8s_get_workload_status",
		"k8s_get_pod",
		"k8s_get_pod_events",
		"k8s_get_pod_restart_evidence",
		"k8s_get_pod_logs",
		"k8s_top_nodes",
		"k8s_top_pods",
		"k8s_list_warning_events",
		"k8s_list_nodes",
		"k8s_describe_node",
		"k8s_get_node_events",
		"k8s_get_resource_quotas",
		"k8s_list_pending_pvcs",
		"k8s_check_endpoints",
		"eks_list_clusters",
		"eks_describe_cluster",
		"helm_list_releases",
		"helm_get_values",
		"helm_get_manifest",
		"helm_release_history",
		"final_report",
	}
	for _, name := range alwaysPresent {
		_, ok := reg.Lookup(name)
		require.True(t, ok, "tool %q should always be registered", name)
	}
}

func TestRegisterStandard_RolloutToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableRolloutRestart: false})

	_, ok := reg.Lookup("k8s_rollout_restart")
	require.False(t, ok, "k8s_rollout_restart must be absent without EnableRolloutRestart")
}

func TestRegisterStandard_RolloutToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableRolloutRestart: true})

	_, ok := reg.Lookup("k8s_rollout_restart")
	require.True(t, ok)
	_, ok = reg.Lookup("k8s_watch_rollout_status")
	require.True(t, ok)
}

func TestRegisterStandard_RolloutUndoGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableRolloutUndo: false})

	_, ok := reg.Lookup("k8s_rollout_undo")
	require.False(t, ok, "k8s_rollout_undo must be absent without EnableRolloutUndo")
}

func TestRegisterStandard_RolloutUndoEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableRolloutUndo: true})

	_, ok := reg.Lookup("k8s_rollout_undo")
	require.True(t, ok)
}

func TestRegisterStandard_ArgoCDToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableArgoCD: false})

	_, ok := reg.Lookup("argo_list_apps")
	require.False(t, ok, "argo_list_apps must be absent without EnableArgoCD")
}

func TestRegisterStandard_ArgoCDToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableArgoCD: true})

	_, ok := reg.Lookup("argo_list_apps")
	require.True(t, ok)
	_, ok = reg.Lookup("argo_get_app")
	require.True(t, ok)
}

func TestRegisterStandard_FluxToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableFlux: false})

	_, ok := reg.Lookup("flux_list_kustomizations")
	require.False(t, ok, "flux_list_kustomizations must be absent without EnableFlux")
}

func TestRegisterStandard_FluxToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableFlux: true})

	_, ok := reg.Lookup("flux_list_kustomizations")
	require.True(t, ok)
	_, ok = reg.Lookup("flux_list_helmreleases")
	require.True(t, ok)
}

func TestRegisterStandard_KEDAToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableKEDA: false})

	_, ok := reg.Lookup("keda_list_scaledobjects")
	require.False(t, ok, "keda_list_scaledobjects must be absent without EnableKEDA")
}

func TestRegisterStandard_KEDAToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableKEDA: true})

	_, ok := reg.Lookup("keda_list_scaledobjects")
	require.True(t, ok)
	_, ok = reg.Lookup("keda_list_scaledjobs")
	require.True(t, ok)
	_, ok = reg.Lookup("keda_get_scaledobject")
	require.True(t, ok)
}

func TestRegisterStandard_KarpenterToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableKarpenter: false})

	_, ok := reg.Lookup("karpenter_list_nodepools")
	require.False(t, ok, "karpenter_list_nodepools must be absent without EnableKarpenter")
	_, ok = reg.Lookup("karpenter_list_nodeclaims")
	require.False(t, ok, "karpenter_list_nodeclaims must be absent without EnableKarpenter")
	_, ok = reg.Lookup("karpenter_get_nodepool")
	require.False(t, ok, "karpenter_get_nodepool must be absent without EnableKarpenter")
}

func TestRegisterStandard_KarpenterToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableKarpenter: true})

	_, ok := reg.Lookup("karpenter_list_nodepools")
	require.True(t, ok)
	_, ok = reg.Lookup("karpenter_list_nodeclaims")
	require.True(t, ok)
	_, ok = reg.Lookup("karpenter_get_nodepool")
	require.True(t, ok)
}

func TestRegisterStandard_HelmRollbackGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableHelmRollback: false})

	_, ok := reg.Lookup("helm_rollback")
	require.False(t, ok, "helm_rollback must be absent without EnableHelmRollback")
}

func TestRegisterStandard_HelmRollbackEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableHelmRollback: true})

	tool, ok := reg.Lookup("helm_rollback")
	require.True(t, ok)
	rb, isRollback := tool.(helmtools.RollbackTool)
	require.True(t, isRollback, "helm_rollback must be a RollbackTool")
	require.False(t, rb.DeleteStale, "DeleteStale must be off unless explicitly enabled")
}

func TestRegisterStandard_HelmRollbackDeleteStaleEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{
		EnableHelmRollback:            true,
		EnableHelmRollbackDeleteStale: true,
	})

	tool, ok := reg.Lookup("helm_rollback")
	require.True(t, ok)
	rb, isRollback := tool.(helmtools.RollbackTool)
	require.True(t, isRollback, "helm_rollback must be a RollbackTool")
	require.True(t, rb.DeleteStale, "DeleteStale must be set when EnableHelmRollbackDeleteStale is true")
}

func TestRegisterStandard_DatadogToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableDatadog: false})

	_, ok := reg.Lookup("datadog_query_metrics")
	require.False(t, ok, "datadog_query_metrics must be absent without EnableDatadog")
	_, ok = reg.Lookup("datadog_list_monitors")
	require.False(t, ok, "datadog_list_monitors must be absent without EnableDatadog")
}

func TestRegisterStandard_DatadogToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableDatadog: true})

	_, ok := reg.Lookup("datadog_query_metrics")
	require.True(t, ok)
	_, ok = reg.Lookup("datadog_list_monitors")
	require.True(t, ok)
}

func TestRegisterStandard_NewRelicToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableNewRelic: false})

	_, ok := reg.Lookup("newrelic_nrql_query")
	require.False(t, ok, "newrelic_nrql_query must be absent without EnableNewRelic")
}

func TestRegisterStandard_NewRelicToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableNewRelic: true})

	_, ok := reg.Lookup("newrelic_nrql_query")
	require.True(t, ok)
}

func TestRegisterStandard_PrometheusToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnablePrometheus: false})

	_, ok := reg.Lookup("prometheus_query")
	require.False(t, ok, "prometheus_query must be absent without EnablePrometheus")
}

func TestRegisterStandard_PrometheusToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnablePrometheus: true})

	_, ok := reg.Lookup("prometheus_query")
	require.True(t, ok)
	_, ok = reg.Lookup("prometheus_list_metrics")
	require.True(t, ok)
}

func TestRegisterStandard_CloudWatchToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableCloudWatch: false})

	gatedTools := []string{
		"cloudwatch_get_metric", "cloudwatch_describe_alarms", "cloudwatch_logs_query",
		"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_capacity_metrics", "dynamodb_get_latency_metrics",
		"elbv2_describe_target_group_health", "elbv2_get_5xx_metric", "elbv2_get_latency_metric", "elbv2_get_connection_metrics",
	}
	for _, name := range gatedTools {
		_, ok := reg.Lookup(name)
		require.False(t, ok, name+" must be absent without EnableCloudWatch")
	}
}

func TestRegisterStandard_CloudWatchToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableCloudWatch: true})

	enabled := []string{
		"cloudwatch_get_metric", "cloudwatch_describe_alarms", "cloudwatch_logs_query",
		"dynamodb_describe_table", "dynamodb_get_throttle_metrics", "dynamodb_get_capacity_metrics", "dynamodb_get_latency_metrics",
		"elbv2_describe_target_group_health", "elbv2_get_5xx_metric", "elbv2_get_latency_metric", "elbv2_get_connection_metrics",
	}
	for _, name := range enabled {
		_, ok := reg.Lookup(name)
		require.True(t, ok, name+" must be present when EnableCloudWatch is true")
	}
}

var rdsToolNames = []string{
	"rds_describe_instance",
	"rds_describe_cluster",
	"rds_describe_events",
	"rds_describe_pending_maintenance",
	"rds_get_connections_metric",
	"rds_get_io_metrics",
	"rds_get_capacity_metrics",
	// Performance Insights + log-backed tools (#193).
	"rds_pi_db_load",
	"rds_pi_top_sql",
	"rds_pi_sql_text",
	"rds_query_slow_log",
	"rds_enhanced_os_metrics",
}

func TestRegisterStandard_RDSToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableRDS: false})

	for _, name := range rdsToolNames {
		_, ok := reg.Lookup(name)
		require.False(t, ok, name+" must be absent without EnableRDS")
	}
}

func TestRegisterStandard_RDSToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableRDS: true})

	for _, name := range rdsToolNames {
		_, ok := reg.Lookup(name)
		require.True(t, ok, name+" must be present with EnableRDS")
	}
}

func TestRegisterStandard_SQSToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableSQS: false})

	for _, name := range []string{"sqs_get_queue_depth", "sqs_get_age_of_oldest_message", "sqs_get_throughput_metrics", "sqs_describe_dlq"} {
		_, ok := reg.Lookup(name)
		require.False(t, ok, name+" must be absent without EnableSQS")
	}
}

func TestRegisterStandard_SQSToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableSQS: true})

	for _, name := range []string{"sqs_get_queue_depth", "sqs_get_age_of_oldest_message", "sqs_get_throughput_metrics", "sqs_describe_dlq"} {
		_, ok := reg.Lookup(name)
		require.True(t, ok)
	}
}

func TestRegisterStandard_ElastiCacheToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableElastiCache: false})

	for _, name := range []string{
		"elasticache_describe_cluster",
		"elasticache_get_evictions_metric",
		"elasticache_get_replication_lag_metric",
		"elasticache_get_capacity_metrics",
		"elasticache_describe_events",
	} {
		_, ok := reg.Lookup(name)
		require.False(t, ok, name+" must be absent without EnableElastiCache")
	}
}

func TestRegisterStandard_ElastiCacheToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableElastiCache: true})

	for _, name := range []string{
		"elasticache_describe_cluster",
		"elasticache_get_evictions_metric",
		"elasticache_get_replication_lag_metric",
		"elasticache_get_capacity_metrics",
		"elasticache_describe_events",
	} {
		_, ok := reg.Lookup(name)
		require.True(t, ok)
	}
}

func TestRegisterStandard_ECSToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableECS: false})

	ecsTools := []string{
		"ecs_describe_service",
		"ecs_list_stopped_tasks",
		"ecs_describe_task",
		"ecs_describe_task_definition",
		"ecs_get_service_metrics",
	}
	for _, name := range ecsTools {
		_, ok := reg.Lookup(name)
		require.False(t, ok, name+" must be absent without EnableECS")
	}
}

func TestRegisterStandard_ECSToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableECS: true})

	ecsTools := []string{
		"ecs_describe_service",
		"ecs_list_stopped_tasks",
		"ecs_describe_task",
		"ecs_describe_task_definition",
		"ecs_get_service_metrics",
	}
	for _, name := range ecsTools {
		_, ok := reg.Lookup(name)
		require.True(t, ok, name+" must be registered with EnableECS")
	}
}

func TestRegisterStandard_AllGatesEnabled(t *testing.T) {
	// This previously asserted Greater(reg.Len(), 14) while ~100 tools are
	// registered — it would have passed with 85% of registrations broken.
	// Instead: pin the ungated baseline, pin the all-gates total, and assert the
	// exact set of tools the gates add, so a dropped registration fails here by
	// name.
	wantGated := []string{
		"argo_get_app",
		"argo_list_apps",
		"cloudwatch_describe_alarms",
		"cloudwatch_get_metric",
		"cloudwatch_logs_query",
		"datadog_list_monitors",
		"datadog_query_metrics",
		"dynamodb_describe_table",
		"dynamodb_get_capacity_metrics",
		"dynamodb_get_latency_metrics",
		"dynamodb_get_throttle_metrics",
		"ec2_describe_instance",
		"ec2_describe_spot_interruptions",
		"ec2_get_console_output",
		"ec2_get_instance_status",
		"ec2_get_metrics",
		"ecs_describe_service",
		"ecs_describe_task",
		"ecs_describe_task_definition",
		"ecs_get_service_metrics",
		"ecs_list_stopped_tasks",
		"elasticache_describe_cluster",
		"elasticache_describe_events",
		"elasticache_get_capacity_metrics",
		"elasticache_get_evictions_metric",
		"elasticache_get_replication_lag_metric",
		"elbv2_describe_target_group_health",
		"elbv2_get_5xx_metric",
		"elbv2_get_connection_metrics",
		"elbv2_get_latency_metric",
		"flux_list_helmreleases",
		"flux_list_kustomizations",
		"helm_rollback",
		"k8s_poll_operation",
		"k8s_rollout_restart",
		"k8s_rollout_undo",
		"k8s_watch_rollout_status",
		"karpenter_get_nodepool",
		"karpenter_list_nodeclaims",
		"karpenter_list_nodepools",
		"keda_get_scaledobject",
		"keda_list_scaledjobs",
		"keda_list_scaledobjects",
		"lambda_describe_event_source_mappings",
		"lambda_get_function",
		"lambda_get_invocation_metrics",
		"lambda_query_error_logs",
		"msk_describe_cluster",
		"msk_get_broker_metrics",
		"msk_get_partition_lag_metric",
		"newrelic_nrql_query",
		"opensearch_describe_domain",
		"opensearch_get_capacity_metrics",
		"opensearch_get_cluster_health",
		"prometheus_get_label_names",
		"prometheus_get_label_values",
		"prometheus_list_alerts",
		"prometheus_list_metrics",
		"prometheus_list_rules",
		"prometheus_query",
		"prometheus_query_range",
		"rds_describe_cluster",
		"rds_describe_events",
		"rds_describe_instance",
		"rds_describe_pending_maintenance",
		"rds_enhanced_os_metrics",
		"rds_get_capacity_metrics",
		"rds_get_connections_metric",
		"rds_get_io_metrics",
		"rds_pi_db_load",
		"rds_pi_sql_text",
		"rds_pi_top_sql",
		"rds_query_slow_log",
		"sqs_describe_dlq",
		"sqs_get_age_of_oldest_message",
		"sqs_get_queue_depth",
		"sqs_get_throughput_metrics",
	}

	baseline := tools.NewRegistry()
	registry.RegisterStandard(baseline, registry.StandardOptions{})
	baseNames := make(map[string]bool, baseline.Len())
	for _, tl := range baseline.All() {
		baseNames[tl.Name()] = true
	}
	require.Len(t, baseline.All(), 26, "ungated baseline tool count changed")

	all := tools.NewRegistry()
	registry.RegisterStandard(all, registry.StandardOptions{
		EnableRolloutRestart: true,
		EnableRolloutUndo:    true,
		EnableHelmRollback:   true,
		EnableArgoCD:         true,
		EnableFlux:           true,
		EnableKEDA:           true,
		EnableKarpenter:      true,
		EnablePrometheus:     true,
		EnableDatadog:        true,
		EnableNewRelic:       true,
		EnableCloudWatch:     true,
		EnableRDS:            true,
		EnableSQS:            true,
		EnableElastiCache:    true,
		EnableEC2:            true,
		EnableECS:            true,
		EnableOpenSearch:     true,
		EnableMSK:            true,
		EnableLambda:         true,
	})

	var gotGated []string
	for _, tl := range all.All() {
		if !baseNames[tl.Name()] {
			gotGated = append(gotGated, tl.Name())
		}
	}
	sort.Strings(gotGated)

	require.Equal(t, wantGated, gotGated,
		"the set of tools added by the gates changed; update this list deliberately")
	require.Len(t, all.All(), len(baseNames)+len(wantGated),
		"all-gates registry must be exactly baseline plus the gated set")

	// Every ungated tool must survive with the gates on.
	for name := range baseNames {
		_, ok := all.Lookup(name)
		require.Truef(t, ok, "ungated tool %s disappeared when gates were enabled", name)
	}
}

func TestRegisterStandard_OpenSearchToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableOpenSearch: false})

	for _, name := range []string{
		"opensearch_describe_domain",
		"opensearch_get_cluster_health",
		"opensearch_get_capacity_metrics",
	} {
		_, ok := reg.Lookup(name)
		require.False(t, ok, name+" must be absent without EnableOpenSearch")
	}
}

func TestRegisterStandard_OpenSearchToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableOpenSearch: true})

	for _, name := range []string{
		"opensearch_describe_domain",
		"opensearch_get_cluster_health",
		"opensearch_get_capacity_metrics",
	} {
		_, ok := reg.Lookup(name)
		require.True(t, ok)
	}
}

func TestRegisterStandard_EC2ToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableEC2: false})

	for _, name := range []string{
		"ec2_describe_instance",
		"ec2_get_instance_status",
		"ec2_get_console_output",
		"ec2_get_metrics",
		"ec2_describe_spot_interruptions",
	} {
		_, ok := reg.Lookup(name)
		require.False(t, ok, name+" must be absent without EnableEC2")
	}
}

func TestRegisterStandard_EC2ToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableEC2: true})

	for _, name := range []string{
		"ec2_describe_instance",
		"ec2_get_instance_status",
		"ec2_get_console_output",
		"ec2_get_metrics",
		"ec2_describe_spot_interruptions",
	} {
		_, ok := reg.Lookup(name)
		require.True(t, ok)
	}
}

func TestRegisterStandard_MSKToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableMSK: false})

	for _, name := range []string{
		"msk_describe_cluster",
		"msk_get_partition_lag_metric",
		"msk_get_broker_metrics",
	} {
		_, ok := reg.Lookup(name)
		require.False(t, ok, name+" must be absent without EnableMSK")
	}
}

func TestRegisterStandard_MSKToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableMSK: true})

	for _, name := range []string{
		"msk_describe_cluster",
		"msk_get_partition_lag_metric",
		"msk_get_broker_metrics",
	} {
		_, ok := reg.Lookup(name)
		require.True(t, ok)
	}
}

func TestRegisterStandard_LambdaToolsGated(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableLambda: false})

	for _, name := range []string{
		"lambda_get_function",
		"lambda_get_invocation_metrics",
		"lambda_describe_event_source_mappings",
		"lambda_query_error_logs",
	} {
		_, ok := reg.Lookup(name)
		require.False(t, ok, name+" must be absent without EnableLambda")
	}
}

func TestRegisterStandard_LambdaToolsEnabled(t *testing.T) {
	reg := tools.NewRegistry()
	registry.RegisterStandard(reg, registry.StandardOptions{EnableLambda: true})

	for _, name := range []string{
		"lambda_get_function",
		"lambda_get_invocation_metrics",
		"lambda_describe_event_source_mappings",
		"lambda_query_error_logs",
	} {
		_, ok := reg.Lookup(name)
		require.True(t, ok, name+" must be registered with EnableLambda")
	}
}
