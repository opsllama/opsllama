package k8s

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devops-thiago/opsllama/internal/tools"
)

type workloadReplicas struct {
	Desired, Ready, Updated, Available int32
}

func getWorkloadReplicas(ctx context.Context, deps tools.Deps, kind, ns, name string) (workloadReplicas, error) {
	var rep workloadReplicas
	switch kind {
	case "Deployment":
		d, err := deps.Kube.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return rep, err
		}
		rep.Desired = derefInt32(d.Spec.Replicas)
		rep.Ready = d.Status.ReadyReplicas
		rep.Updated = d.Status.UpdatedReplicas
		rep.Available = d.Status.AvailableReplicas
	case "DaemonSet":
		d, err := deps.Kube.AppsV1().DaemonSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return rep, err
		}
		rep.Desired = d.Status.DesiredNumberScheduled
		rep.Ready = d.Status.NumberReady
		rep.Available = d.Status.NumberAvailable
		rep.Updated = d.Status.UpdatedNumberScheduled
	case "StatefulSet":
		d, err := deps.Kube.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return rep, err
		}
		rep.Desired = derefInt32(d.Spec.Replicas)
		rep.Ready = d.Status.ReadyReplicas
		rep.Updated = d.Status.UpdatedReplicas
		rep.Available = d.Status.AvailableReplicas
	default:
		return rep, fmt.Errorf("unsupported kind: %q", kind)
	}
	return rep, nil
}

func isWorkloadRolloutReady(rep workloadReplicas, kind string) bool {
	switch kind {
	case "Deployment":
		return rep.Updated == rep.Desired && rep.Ready == rep.Desired
	case "DaemonSet":
		return rep.Ready == rep.Desired && rep.Updated == rep.Desired
	case "StatefulSet":
		return rep.Ready == rep.Desired && rep.Updated == rep.Desired
	default:
		return false
	}
}

func derefInt32(p *int32) int32 {
	if p == nil {
		return 0
	}
	return *p
}
