package k8s

import (
	"context"
	"encoding/json"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/thiago-gonzaga/sre-agent/internal/tools"
)

// ─── k8s_get_workload_status ─────────────────────────────────────────────────

// GetWorkloadStatusArgs holds the arguments for the k8s_get_workload_status tool.
type GetWorkloadStatusArgs struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
}

// GetWorkloadStatusTool implements tools.Tool for k8s_get_workload_status.
type GetWorkloadStatusTool struct{}

// Name returns the tool identifier.
func (GetWorkloadStatusTool) Name() string { return "k8s_get_workload_status" }

// Description returns a short summary for the model.
func (GetWorkloadStatusTool) Description() string {
	return "Get replica/rollout status for a Deployment, DaemonSet, or StatefulSet."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetWorkloadStatusTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","minLength":1,"maxLength":253},
			"kind":{"type":"string","enum":["Deployment","DaemonSet","StatefulSet"]},
			"name":{"type":"string","minLength":1,"maxLength":253}
		},
		"required":["namespace","kind","name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetWorkloadStatusTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetWorkloadStatusArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.Namespace == "" || a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and name are required"}
	}
	switch a.Kind {
	case "Deployment", "DaemonSet", "StatefulSet":
	default:
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "kind must be Deployment, DaemonSet, or StatefulSet"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetWorkloadStatusTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetWorkloadStatusArgs)
	type status struct {
		Kind              string `json:"kind"`
		Namespace         string `json:"namespace"`
		Name              string `json:"name"`
		DesiredReplicas   int32  `json:"desired_replicas"`
		ReadyReplicas     int32  `json:"ready_replicas"`
		UpdatedReplicas   int32  `json:"updated_replicas"`
		AvailableReplicas int32  `json:"available_replicas"`
	}
	var s status
	s.Kind, s.Namespace, s.Name = a.Kind, a.Namespace, a.Name
	switch a.Kind {
	case "Deployment":
		d, err := deps.Kube.AppsV1().Deployments(a.Namespace).Get(ctx, a.Name, metav1.GetOptions{})
		if err != nil {
			return tools.MapKubeError(err), nil
		}
		s.DesiredReplicas = derefInt32(d.Spec.Replicas)
		s.ReadyReplicas, s.UpdatedReplicas, s.AvailableReplicas = d.Status.ReadyReplicas, d.Status.UpdatedReplicas, d.Status.AvailableReplicas
	case "DaemonSet":
		d, err := deps.Kube.AppsV1().DaemonSets(a.Namespace).Get(ctx, a.Name, metav1.GetOptions{})
		if err != nil {
			return tools.MapKubeError(err), nil
		}
		s.DesiredReplicas = d.Status.DesiredNumberScheduled
		s.ReadyReplicas = d.Status.NumberReady
		s.AvailableReplicas = d.Status.NumberAvailable
		s.UpdatedReplicas = d.Status.UpdatedNumberScheduled
	case "StatefulSet":
		d, err := deps.Kube.AppsV1().StatefulSets(a.Namespace).Get(ctx, a.Name, metav1.GetOptions{})
		if err != nil {
			return tools.MapKubeError(err), nil
		}
		s.DesiredReplicas = derefInt32(d.Spec.Replicas)
		s.ReadyReplicas = d.Status.ReadyReplicas
		s.UpdatedReplicas = d.Status.UpdatedReplicas
		s.AvailableReplicas = d.Status.AvailableReplicas
	}
	data, _ := json.Marshal(s)
	sum := fmt.Sprintf("%s %s/%s: desired=%d ready=%d", a.Kind, a.Namespace, a.Name, s.DesiredReplicas, s.ReadyReplicas)
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: json.RawMessage(data)}, nil
}

func derefInt32(p *int32) int32 {
	if p == nil {
		return 0
	}
	return *p
}

// suppress unused import warning
var _ appsv1.Deployment
