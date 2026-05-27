package k8s

import (
	"encoding/json"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

func unmarshalArgs[T any](raw json.RawMessage) (T, *tools.Envelope) {
	var a T
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONSummary, Error: err.Error()}
	}
	return a, nil
}

func validateRequiredNamespaceAndName(ns, name string) *tools.Envelope {
	if ns == "" || name == "" {
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and name are required"}
	}
	if env := validateNamespaceLabel(ns); env != nil {
		return env
	}
	if env := validateDNS1123Subdomain("name", name); env != nil {
		return env
	}
	return nil
}

func validateRequiredNamespaceAndPod(ns, pod string) *tools.Envelope {
	if ns == "" || pod == "" {
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and pod are required"}
	}
	if env := validateNamespaceLabel(ns); env != nil {
		return env
	}
	if env := validateDNS1123Subdomain("pod", pod); env != nil {
		return env
	}
	return nil
}

func validateRequiredNamespacePodOptionalContainer(ns, pod, container string) *tools.Envelope {
	if env := validateRequiredNamespaceAndPod(ns, pod); env != nil {
		return env
	}
	return validateDNS1123LabelOptional("container", container)
}

func validateWorkloadRef(ns, kind, name string) *tools.Envelope {
	if env := validateRequiredNamespaceAndName(ns, name); env != nil {
		return env
	}
	return validateWorkloadKind(kind)
}

func validateWorkloadKind(kind string) *tools.Envelope {
	switch kind {
	case "Deployment", "DaemonSet", "StatefulSet":
		return nil
	default:
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "kind must be Deployment, DaemonSet, or StatefulSet"}
	}
}

func normalizeLimit(limit, defaultVal, maxLimit int) int {
	if limit <= 0 {
		return defaultVal
	}
	if limit > maxLimit {
		return maxLimit
	}
	return limit
}

func withKubeBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil {
		return guard.Execute(deps.Breakers.Kubernetes, fn)
	}
	return fn()
}

func validateOptionalNamespaceAndLimit(ns string, limit *int, defaultLimit, maxLimit int) *tools.Envelope {
	if env := validateOptionalNamespaceLabel(ns); env != nil {
		return env
	}
	if limit != nil {
		*limit = normalizeLimit(*limit, defaultLimit, maxLimit)
	}
	return nil
}

func validateOptionalNamespaceAndService(ns, service string) *tools.Envelope {
	if env := validateOptionalNamespaceLabel(ns); env != nil {
		return env
	}
	return validateDNS1123LabelOptional("service", service)
}

// validateOptionalClusterName validates the cluster field when non-empty.
// Empty string means "primary cluster" and is always valid.
func validateOptionalClusterName(cluster string) *tools.Envelope {
	if cluster == "" {
		return nil
	}
	if errs := validation.IsDNS1123Subdomain(cluster); len(errs) > 0 {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "cluster is not a valid DNS subdomain: " + strings.Join(errs, "; "),
		}
	}
	return nil
}

func validateNamespaceOnly[T any](raw json.RawMessage, getNS func(*T) string) (any, *tools.Envelope) {
	a, env := unmarshalArgs[T](raw)
	if env != nil {
		return nil, env
	}
	if env := validateOptionalNamespaceLabel(getNS(&a)); env != nil {
		return nil, env
	}
	return a, nil
}
