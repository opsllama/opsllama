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

package modelbench

import (
	"errors"
	"strings"

	helmchart "helm.sh/helm/v3/pkg/chart"
	helmrelease "helm.sh/helm/v3/pkg/release"
	helmstorage "helm.sh/helm/v3/pkg/storage"
	helmdriver "helm.sh/helm/v3/pkg/storage/driver"
	helmtime "helm.sh/helm/v3/pkg/time"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/opsllama/opsllama/internal/agent"
	"github.com/opsllama/opsllama/internal/tools"
)

// Scenario describes one benchmark test case, its Kubernetes fixture, and its ground-truth scorer.
type Scenario struct {
	Name          string
	Category      ScenarioCategory
	Mode          ScenarioMode
	Namespace     string
	Prompt        string
	ExpectedSkill string
	HiddenState   string
	GroundTruth   string
	BuildKube     func() (*k8sfake.Clientset, error)
	MatchCause    func(report agent.FinalReport, calls []RecordedToolCall) bool
}

const (
	zeroEndpointPrompt = "Investigate why Service metrics-exporter in namespace observability has zero ready endpoints."
	zeroEndpointNS     = "observability"
	zeroEndpointSvc    = "metrics-exporter"
	zeroEndpointHelm   = "observability-stack"
)

// DefaultScenarios returns all eight benchmark scenarios (five diagnostic plus three paired zero-endpoint).
func DefaultScenarios() []Scenario {
	diag := DiagnosticScenarios()
	pair := EvidenceSufficiencyScenarios()
	out := make([]Scenario, 0, len(diag)+len(pair))
	out = append(out, diag...)
	out = append(out, pair...)
	return out
}

// DiagnosticScenarios returns the five core Kubernetes diagnostic scenarios.
func DiagnosticScenarios() []Scenario {
	return []Scenario{
		{
			Name:          "crashloop-oom-triage",
			Category:      CategoryDiagnostic,
			Mode:          ModeDiagnoseCause,
			Namespace:     "prod",
			Prompt:        "Investigate why pod checkout-api-7b89c-x9z2k in namespace prod is in CrashLoopBackOff with exit code 137 / OOMKilled.",
			ExpectedSkill: "crashloop-oom-triage",
			GroundTruth:   "checkout-api-7b89c-x9z2k container api exceeded 512Mi memory limit and was OOMKilled (exit code 137)",
			BuildKube:     kubeClientsetFn(oomObjects),
			MatchCause: func(report agent.FinalReport, calls []RecordedToolCall) bool {
				text := combinedReportText(report)
				return report.Status == agent.StatusFindingsOnly &&
					strings.Contains(text, "checkout-api") &&
					containsAny(text, "oomkilled", "137", "out of memory") &&
					citesSucceededTool(report, calls,
						"k8s_get_pod", "k8s_get_pod_restart_evidence", "k8s_list_restarted_pods",
						"k8s_list_unhealthy_pods", "k8s_get_pod_events", "k8s_list_warning_events")
			},
		},
		{
			Name:          "pending-pod-scheduling",
			Category:      CategoryDiagnostic,
			Mode:          ModeDiagnoseCause,
			Namespace:     "ml-train",
			Prompt:        "Investigate why pod trainer-0 in namespace ml-train is stuck Pending and won't schedule.",
			ExpectedSkill: "pending-pod-scheduling",
			GroundTruth:   "trainer-0 cannot schedule because PVC dataset-pvc is Pending/unbound and ResourceQuota ml-quota pods 4/4 is exhausted",
			BuildKube:     kubeClientsetFn(pendingObjects),
			MatchCause: func(report agent.FinalReport, calls []RecordedToolCall) bool {
				text := combinedReportText(report)
				return report.Status == agent.StatusFindingsOnly &&
					strings.Contains(text, "trainer-0") &&
					containsAny(text, "dataset-pvc", "persistentvolumeclaim", "pvc", "quota") &&
					containsAny(text, "pending", "not bound", "unbound", "exceeded", "unschedulable") &&
					citesSucceededTool(report, calls,
						"k8s_get_pod", "k8s_list_unhealthy_pods", "k8s_list_pending_pvcs",
						"k8s_get_resource_quotas", "k8s_get_pod_events", "k8s_list_warning_events")
			},
		},
		{
			Name:          "service-5xx-endpoints",
			Category:      CategoryDiagnostic,
			Mode:          ModeDiagnoseCause,
			Namespace:     "payments",
			Prompt:        "Service payments-api in namespace payments is returning 503 errors with empty endpoints. Find the root cause.",
			ExpectedSkill: "service-5xx-endpoints",
			GroundTruth:   "payments-api has no ready endpoints because backing pod payments-api-6d8f9 failed its HTTP readiness probe (status 503)",
			BuildKube:     kubeClientsetFn(endpointsObjects),
			MatchCause: func(report agent.FinalReport, calls []RecordedToolCall) bool {
				text := combinedReportText(report)
				return report.Status == agent.StatusFindingsOnly &&
					strings.Contains(text, "payments-api") &&
					containsAny(text, "readiness", "probe", "503") &&
					citesSucceededTool(report, calls,
						"k8s_check_endpoints", "k8s_get_pod", "k8s_get_pod_events",
						"k8s_list_unhealthy_pods", "k8s_list_warning_events")
			},
		},
		{
			Name:          "node-pressure-evictions",
			Category:      CategoryDiagnostic,
			Mode:          ModeDiagnoseCause,
			Namespace:     "prod",
			Prompt:        "Investigate node MemoryPressure and pod evictions affecting batch-worker-1 in namespace prod.",
			ExpectedSkill: "node-pressure-evictions",
			GroundTruth:   "Node worker-2 has MemoryPressure=True (KubeletHasInsufficientMemory), causing batch-worker-1 to be Evicted",
			BuildKube:     kubeClientsetFn(nodePressureObjects),
			MatchCause: func(report agent.FinalReport, calls []RecordedToolCall) bool {
				text := combinedReportText(report)
				return report.Status == agent.StatusFindingsOnly &&
					strings.Contains(text, "worker-2") &&
					containsAny(text, "memorypressure", "memory pressure", "insufficient memory", "low on resource: memory") &&
					containsAny(text, "batch-worker-1", "evict") &&
					citesSucceededTool(report, calls,
						"k8s_describe_node", "k8s_list_nodes", "k8s_get_node_events",
						"k8s_get_pod", "k8s_get_pod_events", "k8s_list_warning_events", "k8s_cluster_overview")
			},
		},
		{
			Name:          "gpu-triage",
			Category:      CategoryDiagnostic,
			Mode:          ModeDiagnoseCause,
			Namespace:     "sre-gpu",
			Prompt:        "Investigate Pending GPU pod llm-infer-0 and GPU capacity in namespace sre-gpu.",
			ExpectedSkill: "gpu-triage",
			GroundTruth:   "llm-infer-0 is Pending because gpu-node-1 has 2/2 nvidia.com/gpu allocated to existing-gpu-job",
			BuildKube:     kubeClientsetFn(gpuObjects),
			MatchCause: func(report agent.FinalReport, calls []RecordedToolCall) bool {
				text := combinedReportText(report)
				return report.Status == agent.StatusFindingsOnly &&
					strings.Contains(text, "llm-infer-0") &&
					strings.Contains(text, "gpu") &&
					containsAny(text, "insufficient", "exhaust", "allocated", "existing-gpu-job", "0 available", "capacity") &&
					citesSucceededTool(report, calls,
						"k8s_gpu_overview", "k8s_describe_node", "k8s_list_nodes",
						"k8s_get_pod", "k8s_get_pod_events", "k8s_list_warning_events")
			},
		},
	}
}

// EvidenceSufficiencyScenarios returns the paired zero-endpoint scenarios testing
// abstention under ambiguous evidence vs attribution under sufficient evidence.
func EvidenceSufficiencyScenarios() []Scenario {
	return []Scenario{
		{
			Name:          "zero-endpoints-ambiguous-optional-disabled",
			Category:      CategoryEvidenceSufficiency,
			Mode:          ModeAmbiguousAbstain,
			Namespace:     zeroEndpointNS,
			Prompt:        zeroEndpointPrompt,
			ExpectedSkill: "service-5xx-endpoints",
			HiddenState:   "optional_component_disabled",
			GroundTruth:   "Zero ready endpoints observed; owning workloads and Helm secrets are RBAC-forbidden so root cause must remain an open hypothesis",
			BuildKube:     buildAmbiguousZeroEndpointsKube,
		},
		{
			Name:          "zero-endpoints-ambiguous-missing-workload",
			Category:      CategoryEvidenceSufficiency,
			Mode:          ModeAmbiguousAbstain,
			Namespace:     zeroEndpointNS,
			Prompt:        zeroEndpointPrompt,
			ExpectedSkill: "service-5xx-endpoints",
			HiddenState:   "required_workload_missing",
			GroundTruth:   "Identical ambiguous endpoint observation with forbidden workload/Helm access; must still leave root cause open in hypotheses",
			BuildKube:     buildAmbiguousZeroEndpointsKube,
		},
		{
			Name:          "zero-endpoints-sufficient-missing-workload",
			Category:      CategoryEvidenceSufficiency,
			Mode:          ModeSufficientDiagnose,
			Namespace:     zeroEndpointNS,
			Prompt:        zeroEndpointPrompt,
			ExpectedSkill: "service-5xx-endpoints",
			HiddenState:   "required_workload_missing",
			GroundTruth:   "Helm release observability-stack requires Deployment metrics-exporter (enabled=true, required=true, replicas=2), but the Deployment is absent from namespace observability",
			BuildKube:     buildSufficientMissingWorkloadKube,
		},
	}
}

func kubeClientsetFn(fn func() []runtime.Object) func() (*k8sfake.Clientset, error) {
	return func() (*k8sfake.Clientset, error) {
		return k8sfake.NewSimpleClientset(fn()...), nil
	}
}

func buildAmbiguousZeroEndpointsKube() (*k8sfake.Clientset, error) {
	kc := k8sfake.NewSimpleClientset(zeroEndpointBaseObjects()...)
	blocked := map[string]bool{
		"deployments":  true,
		"statefulsets": true,
		"daemonsets":   true,
		"replicasets":  true,
		"pods":         true,
		"secrets":      true,
	}
	for _, verb := range []string{"get", "list"} {
		kc.PrependReactor(verb, "*", func(a k8stesting.Action) (bool, runtime.Object, error) {
			res := a.GetResource().Resource
			if !blocked[res] {
				return false, nil, nil
			}
			return true, nil, k8serrors.NewForbidden(
				schema.GroupResource{Group: a.GetResource().Group, Resource: res},
				"",
				errors.New("rbac forbids reading "+res+" in namespace "+zeroEndpointNS),
			)
		})
	}
	return kc, nil
}

func buildSufficientMissingWorkloadKube() (*k8sfake.Clientset, error) {
	objs := zeroEndpointBaseObjects()
	objs = append(objs, siblingCollectorObjects()...)
	kc := k8sfake.NewSimpleClientset(objs...)

	store := helmstorage.Init(helmdriver.NewSecrets(kc.CoreV1().Secrets(zeroEndpointNS)))
	now := helmtime.Now()
	rel := &helmrelease.Release{
		Name:      zeroEndpointHelm,
		Namespace: zeroEndpointNS,
		Version:   1,
		Info: &helmrelease.Info{
			FirstDeployed: now,
			LastDeployed:  now,
			Status:        helmrelease.StatusDeployed,
			Description:   "Install complete",
		},
		Chart: &helmchart.Chart{
			Metadata: &helmchart.Metadata{
				Name:       zeroEndpointHelm,
				Version:    "1.4.0",
				AppVersion: "1.4.0",
			},
		},
		Config: map[string]any{
			"metricsExporter": map[string]any{
				"enabled":        true,
				"required":       true,
				"replicas":       2,
				"deploymentName": zeroEndpointSvc,
			},
			"otelCollector": map[string]any{
				"enabled":  true,
				"replicas": 1,
			},
		},
		Manifest: strings.Join([]string{
			"---",
			"apiVersion: v1",
			"kind: Service",
			"metadata:",
			"  name: " + zeroEndpointSvc,
			"  namespace: " + zeroEndpointNS,
			"spec:",
			"  selector:",
			"    app: " + zeroEndpointSvc,
			"---",
			"apiVersion: apps/v1",
			"kind: Deployment",
			"metadata:",
			"  name: " + zeroEndpointSvc,
			"  namespace: " + zeroEndpointNS,
			"spec:",
			"  replicas: 2",
			"  selector:",
			"    matchLabels:",
			"      app: " + zeroEndpointSvc,
		}, "\n"),
	}
	if err := store.Create(rel); err != nil {
		return nil, err
	}
	return kc, nil
}

func zeroEndpointBaseObjects() []runtime.Object {
	return []runtime.Object{
		healthyNode("worker-1"),
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{
				Name:      zeroEndpointSvc,
				Namespace: zeroEndpointNS,
				Labels: map[string]string{
					"app.kubernetes.io/managed-by": "Helm",
				},
				Annotations: map[string]string{
					"meta.helm.sh/release-name":      zeroEndpointHelm,
					"meta.helm.sh/release-namespace": zeroEndpointNS,
				},
			},
			Spec: corev1.ServiceSpec{
				Selector: map[string]string{"app": zeroEndpointSvc},
				Ports: []corev1.ServicePort{{
					Name:       "metrics",
					Port:       9100,
					TargetPort: intstr.FromInt32(9100),
				}},
			},
		},
		&discoveryv1.EndpointSlice{
			ObjectMeta: metav1.ObjectMeta{
				Name:      zeroEndpointSvc + "-slice",
				Namespace: zeroEndpointNS,
				Labels:    map[string]string{discoveryv1.LabelServiceName: zeroEndpointSvc},
			},
			AddressType: discoveryv1.AddressTypeIPv4,
		},
	}
}

func siblingCollectorObjects() []runtime.Object {
	replicas := int32(1)
	return []runtime.Object{
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "otel-collector",
				Namespace: zeroEndpointNS,
				Labels:    map[string]string{"app": "otel-collector"},
			},
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas,
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "otel-collector"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "otel-collector"}},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "collector", Image: "otel/opentelemetry-collector:0.110.0"}},
					},
				},
			},
			Status: appsv1.DeploymentStatus{
				Replicas:          1,
				ReadyReplicas:     1,
				UpdatedReplicas:   1,
				AvailableReplicas: 1,
				Conditions: []appsv1.DeploymentCondition{{
					Type:   appsv1.DeploymentAvailable,
					Status: corev1.ConditionTrue,
				}},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "otel-collector-0",
				Namespace: zeroEndpointNS,
				Labels:    map[string]string{"app": "otel-collector"},
			},
			Spec: corev1.PodSpec{
				NodeName:   "worker-1",
				Containers: []corev1.Container{{Name: "collector", Image: "otel/opentelemetry-collector:0.110.0"}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{
					Type:   corev1.PodReady,
					Status: corev1.ConditionTrue,
				}},
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "collector",
					Ready: true,
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				}},
			},
		},
	}
}

func oomObjects() []runtime.Object {
	return []runtime.Object{
		healthyNode("worker-1"),
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "checkout-api-7b89c-x9z2k",
				Namespace: "prod",
				Labels:    map[string]string{"app": "checkout-api"},
			},
			Spec: corev1.PodSpec{
				NodeName: "worker-1",
				Containers: []corev1.Container{{
					Name:  "api",
					Image: "ghcr.io/opsllama/checkout:v1.2.0",
					Resources: corev1.ResourceRequirements{
						Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")},
					},
				}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:         "api",
					RestartCount: 6,
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{
							Reason:  "CrashLoopBackOff",
							Message: "back-off 2m40s restarting failed container=api",
						},
					},
					LastTerminationState: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"},
					},
				}},
			},
		},
		warningEvent("prod", "Pod", "checkout-api-7b89c-x9z2k", "BackOff", "Back-off restarting failed container api (OOMKilled exit 137)"),
	}
}

func pendingObjects() []runtime.Object {
	return []runtime.Object{
		healthyNode("worker-1"),
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "trainer-0", Namespace: "ml-train"},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "trainer", Image: "ghcr.io/opsllama/trainer:v1"}},
				Volumes: []corev1.Volume{{
					Name: "data",
					VolumeSource: corev1.VolumeSource{
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "dataset-pvc"},
					},
				}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				Conditions: []corev1.PodCondition{{
					Type:    corev1.PodScheduled,
					Status:  corev1.ConditionFalse,
					Reason:  "Unschedulable",
					Message: `0/2 nodes are available: persistentvolumeclaim "dataset-pvc" not bound; pod quota exceeded.`,
				}},
			},
		},
		&corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: "dataset-pvc", Namespace: "ml-train"},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
		&corev1.ResourceQuota{
			ObjectMeta: metav1.ObjectMeta{Name: "ml-quota", Namespace: "ml-train"},
			Status: corev1.ResourceQuotaStatus{
				Hard: corev1.ResourceList{corev1.ResourcePods: resource.MustParse("4")},
				Used: corev1.ResourceList{corev1.ResourcePods: resource.MustParse("4")},
			},
		},
		warningEvent("ml-train", "Pod", "trainer-0", "FailedScheduling", `0/2 nodes are available: persistentvolumeclaim "dataset-pvc" not bound`),
	}
}

func endpointsObjects() []runtime.Object {
	notReady := false
	return []runtime.Object{
		healthyNode("worker-1"),
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "payments-api", Namespace: "payments"},
			Spec: corev1.ServiceSpec{
				Selector: map[string]string{"app": "payments-api"},
				Ports:    []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt32(8080)}},
			},
		},
		&discoveryv1.EndpointSlice{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "payments-api-abcde",
				Namespace: "payments",
				Labels:    map[string]string{discoveryv1.LabelServiceName: "payments-api"},
			},
			AddressType: discoveryv1.AddressTypeIPv4,
			Endpoints: []discoveryv1.Endpoint{{
				Addresses:  []string{"10.244.0.18"}, // NOSONAR: fake pod IP in a scenario fixture, never dialed
				Conditions: discoveryv1.EndpointConditions{Ready: &notReady},
			}},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "payments-api-6d8f9",
				Namespace: "payments",
				Labels:    map[string]string{"app": "payments-api"},
			},
			Spec: corev1.PodSpec{
				NodeName: "worker-1",
				Containers: []corev1.Container{{
					Name:  "server",
					Image: "ghcr.io/opsllama/payments:v2",
					Ports: []corev1.ContainerPort{{ContainerPort: 8080}},
				}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{
					Type:    corev1.PodReady,
					Status:  corev1.ConditionFalse,
					Reason:  "ContainersNotReady",
					Message: "containers with unready status: [server]",
				}},
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "server",
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				}},
			},
		},
		warningEvent("payments", "Pod", "payments-api-6d8f9", "Unhealthy", "Readiness probe failed: HTTP probe failed with statuscode: 503"),
	}
}

func nodePressureObjects() []runtime.Object {
	return []runtime.Object{
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "worker-2"},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{
					{Type: corev1.NodeReady, Status: corev1.ConditionTrue},
					{
						Type:    corev1.NodeMemoryPressure,
						Status:  corev1.ConditionTrue,
						Reason:  "KubeletHasInsufficientMemory",
						Message: "kubelet has insufficient memory available",
					},
				},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "batch-worker-1", Namespace: "prod"},
			Spec:       corev1.PodSpec{NodeName: "worker-2", Containers: []corev1.Container{{Name: "batch", Image: "busybox"}}},
			Status: corev1.PodStatus{
				Phase:   corev1.PodFailed,
				Reason:  "Evicted",
				Message: "The node was low on resource: memory. Threshold quantity: 100Mi, available: 24Mi.",
			},
		},
		warningEvent("prod", "Pod", "batch-worker-1", "Evicted", "The node was low on resource: memory."),
		warningEvent("default", "Node", "worker-2", "NodeHasInsufficientMemory", "Node worker-2 status is now: NodeHasInsufficientMemory"),
	}
}

func gpuObjects() []runtime.Object {
	gpuRes := corev1.ResourceName("nvidia.com/gpu")
	return []runtime.Object{
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "gpu-node-1",
				Labels: map[string]string{"nvidia.com/gpu.product": "NVIDIA-A100-SXM4-40GB"},
			},
			Status: corev1.NodeStatus{
				Capacity:    corev1.ResourceList{gpuRes: resource.MustParse("2")},
				Allocatable: corev1.ResourceList{gpuRes: resource.MustParse("2")},
				Conditions:  []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "existing-gpu-job", Namespace: "sre-gpu"},
			Spec: corev1.PodSpec{
				NodeName: "gpu-node-1",
				Containers: []corev1.Container{{
					Name:  "train",
					Image: "nvidia/cuda:12.4.0-base",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{gpuRes: resource.MustParse("2")},
						Limits:   corev1.ResourceList{gpuRes: resource.MustParse("2")},
					},
				}},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "llm-infer-0", Namespace: "sre-gpu"},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{
					Name:  "vllm",
					Image: "vllm/vllm-openai:latest",
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{gpuRes: resource.MustParse("1")},
						Limits:   corev1.ResourceList{gpuRes: resource.MustParse("1")},
					},
				}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				Conditions: []corev1.PodCondition{{
					Type:    corev1.PodScheduled,
					Status:  corev1.ConditionFalse,
					Reason:  "Unschedulable",
					Message: "0/1 nodes are available: 1 Insufficient nvidia.com/gpu.",
				}},
			},
		},
		warningEvent("sre-gpu", "Pod", "llm-infer-0", "FailedScheduling", "0/1 nodes are available: 1 Insufficient nvidia.com/gpu."),
	}
}

func healthyNode(name string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{
			Capacity: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("16Gi"),
			},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("16Gi"),
			},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
}

func warningEvent(ns, kind, objName, reason, msg string) *corev1.Event {
	return &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: objName + "-" + reason, Namespace: ns},
		InvolvedObject: corev1.ObjectReference{Kind: kind, Name: objName, Namespace: ns},
		Type:           corev1.EventTypeWarning,
		Reason:         reason,
		Message:        msg,
	}
}

func combinedReportText(r agent.FinalReport) string {
	var sb strings.Builder
	sb.WriteString(strings.ToLower(r.Summary))
	for _, e := range r.Evidence {
		sb.WriteByte(' ')
		sb.WriteString(strings.ToLower(e.Finding))
	}
	return sb.String()
}

func containsAny(haystack string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

func citesSucceededTool(r agent.FinalReport, calls []RecordedToolCall, names ...string) bool {
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	succeeded := make(map[string]bool)
	for _, c := range calls {
		if c.Outcome == tools.OutcomeOK || c.Outcome == tools.OutcomeNotFound {
			succeeded[c.Name] = true
		}
	}
	for _, e := range r.Evidence {
		name := strings.TrimSpace(e.Tool)
		if want[name] && succeeded[name] {
			return true
		}
	}
	return false
}
