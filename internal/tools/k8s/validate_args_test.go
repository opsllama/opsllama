package k8s

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestUnmarshalArgs_InvalidJSON(t *testing.T) {
	type args struct{ N string }
	_, env := unmarshalArgs[args](json.RawMessage(`{`))
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	wantSummary := invalidJSONSummary
	require.Equal(t, wantSummary, env.Summary)
}

func TestValidateRequiredNamespaceAndName(t *testing.T) {
	require.Nil(t, validateRequiredNamespaceAndName("default", "my-deploy"))
	require.NotNil(t, validateRequiredNamespaceAndName("", "x"))
	require.NotNil(t, validateRequiredNamespaceAndName("default", ""))
}

func TestValidateWorkloadKind(t *testing.T) {
	require.Nil(t, validateWorkloadKind("Deployment"))
	require.NotNil(t, validateWorkloadKind("Job"))
}

func TestNormalizeLimit(t *testing.T) {
	require.Equal(t, 50, normalizeLimit(0, 50, 500))
	require.Equal(t, 500, normalizeLimit(999, 50, 500))
	require.Equal(t, 30, normalizeLimit(30, 50, 500))
}

func TestValidateOptionalNamespaceAndLimit(t *testing.T) {
	limit := 0
	require.Nil(t, validateOptionalNamespaceAndLimit("kube-system", &limit, 50, 200))
	require.Equal(t, 50, limit)
	limit = 999
	require.Nil(t, validateOptionalNamespaceAndLimit("", &limit, 50, 200))
	require.Equal(t, 200, limit)
}

func TestValidateOptionalNamespaceAndLimit_NilLimit(t *testing.T) {
	require.Nil(t, validateOptionalNamespaceAndLimit("default", nil, 50, 200))
	require.NotNil(t, validateOptionalNamespaceAndLimit("-bad-ns", nil, 50, 200))
}

func TestValidateRequiredNamespaceAndPod(t *testing.T) {
	require.Nil(t, validateRequiredNamespaceAndPod("default", "mypod"))
	require.NotNil(t, validateRequiredNamespaceAndPod("", "mypod"))
	require.NotNil(t, validateRequiredNamespaceAndPod("default", ""))
	require.NotNil(t, validateRequiredNamespaceAndPod("-bad", "mypod"))
}

func TestValidateRequiredNamespacePodOptionalContainer(t *testing.T) {
	require.Nil(t, validateRequiredNamespacePodOptionalContainer("default", "mypod", ""))
	require.Nil(t, validateRequiredNamespacePodOptionalContainer("default", "mypod", "app"))
	require.NotNil(t, validateRequiredNamespacePodOptionalContainer("", "mypod", ""))
	require.NotNil(t, validateRequiredNamespacePodOptionalContainer("default", "mypod", "-bad"))
}

func TestValidateWorkloadRef(t *testing.T) {
	require.Nil(t, validateWorkloadRef("default", "Deployment", "my-deploy"))
	require.NotNil(t, validateWorkloadRef("", "Deployment", "my-deploy"))
	require.NotNil(t, validateWorkloadRef("default", "Job", "myjob"))
}

// ─── workload_status.go internal paths ───────────────────────────────────────

func makeInternalDeps(kube *k8sfake.Clientset) tools.Deps {
	return tools.Deps{
		Kube:   kube,
		Limits: tools.Limits{MaxToolBytes: 1024 * 1024},
		Clock:  tools.RealClocker{},
	}
}

func TestGetWorkloadReplicas_UnsupportedKind(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := makeInternalDeps(kube)
	_, err := getWorkloadReplicas(context.Background(), deps, "CronJob", "default", "test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported kind")
}

func TestGetWorkloadReplicas_DaemonSetNotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := makeInternalDeps(kube)
	_, err := getWorkloadReplicas(context.Background(), deps, "DaemonSet", "default", "missing")
	require.Error(t, err)
}

func TestGetWorkloadReplicas_StatefulSetNotFound(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := makeInternalDeps(kube)
	_, err := getWorkloadReplicas(context.Background(), deps, "StatefulSet", "default", "missing")
	require.Error(t, err)
}

func TestIsWorkloadRolloutReady_UnsupportedKind(t *testing.T) {
	rep := workloadReplicas{Desired: 1, Ready: 1, Updated: 1}
	assert.False(t, isWorkloadRolloutReady(rep, "CronJob"))
}

func TestValidateOptionalClusterName_Empty(t *testing.T) {
	require.Nil(t, validateOptionalClusterName(""))
}

func TestValidateOptionalClusterName_Valid(t *testing.T) {
	require.Nil(t, validateOptionalClusterName("prod-us-east-1"))
	require.Nil(t, validateOptionalClusterName("staging"))
	require.Nil(t, validateOptionalClusterName("my.cluster.name"))
}

func TestValidateOptionalClusterName_Invalid(t *testing.T) {
	env := validateOptionalClusterName("-bad-name")
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "cluster")
}
