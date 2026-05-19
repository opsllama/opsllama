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

package k8s

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devops-thiago/opsllama/internal/tools"
)

const resourcePageSize = 500

// ─── k8s_get_resource_quotas ─────────────────────────────────────────────────

// GetResourceQuotasArgs holds the arguments for the k8s_get_resource_quotas tool.
type GetResourceQuotasArgs struct {
	Namespace string `json:"namespace"`
}

// GetResourceQuotasTool implements tools.Tool for k8s_get_resource_quotas.
type GetResourceQuotasTool struct{}

// Name returns the tool identifier.
func (GetResourceQuotasTool) Name() string { return "k8s_get_resource_quotas" }

// Description returns a short summary for the model.
func (GetResourceQuotasTool) Description() string {
	return "List ResourceQuotas in a namespace (or all namespaces if omitted). Shows hard limits and current usage for CPU, memory, pods, and other quota-controlled resources."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetResourceQuotasTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Namespace to inspect. Omit or leave empty for all namespaces."}
		},
		"required":[]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetResourceQuotasTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetResourceQuotasArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONSummary, Error: err.Error()}
	}
	if env := validateOptionalNamespaceLabel(a.Namespace); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetResourceQuotasTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetResourceQuotasArgs)

	type quotaResource struct {
		Name    string `json:"name"`
		Hard    string `json:"hard"`
		Used    string `json:"used"`
		PctUsed string `json:"pct_used,omitempty"`
	}
	type quotaEntry struct {
		Name      string          `json:"name"`
		Namespace string          `json:"namespace"`
		Resources []quotaResource `json:"resources"`
	}

	var entries []quotaEntry
	opts := metav1.ListOptions{Limit: resourcePageSize}
	for {
		page, err := deps.Kube.CoreV1().ResourceQuotas(a.Namespace).List(ctx, opts)
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		for _, q := range page.Items {
			resources := make([]quotaResource, 0, len(q.Status.Hard))
			for resName, hardQty := range q.Status.Hard {
				usedQty := q.Status.Used[resName]
				r := quotaResource{
					Name: string(resName),
					Hard: hardQty.String(),
					Used: usedQty.String(),
				}
				if hardMillis := hardQty.MilliValue(); hardMillis > 0 {
					r.PctUsed = fmt.Sprintf("%d%%", usedQty.MilliValue()*100/hardMillis)
				}
				resources = append(resources, r)
			}
			slices.SortFunc(resources, func(a, b quotaResource) int { return cmp.Compare(a.Name, b.Name) })
			entries = append(entries, quotaEntry{
				Name:      q.Name,
				Namespace: q.Namespace,
				Resources: resources,
			})
		}
		if page.Continue == "" {
			break
		}
		opts.Continue = page.Continue
	}

	return okEnvelope(entries, fmt.Sprintf("%d quota(s) found", len(entries)), deps.Limits.MaxToolBytes)
}

// ─── k8s_list_pending_pvcs ───────────────────────────────────────────────────

// ListPendingPVCsArgs holds the arguments for the k8s_list_pending_pvcs tool.
type ListPendingPVCsArgs struct {
	Namespace string `json:"namespace"`
}

// ListPendingPVCsTool implements tools.Tool for k8s_list_pending_pvcs.
type ListPendingPVCsTool struct{}

// Name returns the tool identifier.
func (ListPendingPVCsTool) Name() string { return "k8s_list_pending_pvcs" }

// Description returns a short summary for the model.
func (ListPendingPVCsTool) Description() string {
	return "List PersistentVolumeClaims that are not Bound (Pending, Lost, or Unknown). Helps diagnose pods stuck waiting for storage to be provisioned or attached."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListPendingPVCsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Namespace to inspect. Omit or leave empty for all namespaces."}
		},
		"required":[]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (ListPendingPVCsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ListPendingPVCsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONSummary, Error: err.Error()}
	}
	if env := validateOptionalNamespaceLabel(a.Namespace); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ListPendingPVCsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ListPendingPVCsArgs)

	type pvcEntry struct {
		Name             string   `json:"name"`
		Namespace        string   `json:"namespace"`
		Phase            string   `json:"phase"`
		StorageClass     string   `json:"storage_class,omitempty"`
		AccessModes      []string `json:"access_modes,omitempty"`
		RequestedStorage string   `json:"requested_storage,omitempty"`
	}

	var entries []pvcEntry
	opts := metav1.ListOptions{Limit: resourcePageSize}
	for {
		page, err := deps.Kube.CoreV1().PersistentVolumeClaims(a.Namespace).List(ctx, opts)
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		for _, pvc := range page.Items {
			if pvc.Status.Phase == corev1.ClaimBound {
				continue
			}
			e := pvcEntry{
				Name:      pvc.Name,
				Namespace: pvc.Namespace,
				Phase:     string(pvc.Status.Phase),
			}
			if pvc.Spec.StorageClassName != nil {
				e.StorageClass = *pvc.Spec.StorageClassName
			}
			for _, am := range pvc.Spec.AccessModes {
				e.AccessModes = append(e.AccessModes, string(am))
			}
			if storage, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
				e.RequestedStorage = storage.String()
			}
			entries = append(entries, e)
		}
		if page.Continue == "" {
			break
		}
		opts.Continue = page.Continue
	}

	return okEnvelope(entries, fmt.Sprintf("%d non-Bound PVC(s)", len(entries)), deps.Limits.MaxToolBytes)
}

// ─── k8s_check_endpoints ─────────────────────────────────────────────────────

// CheckEndpointsArgs holds the arguments for the k8s_check_endpoints tool.
type CheckEndpointsArgs struct {
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
}

// CheckEndpointsTool implements tools.Tool for k8s_check_endpoints.
type CheckEndpointsTool struct{}

// Name returns the tool identifier.
func (CheckEndpointsTool) Name() string { return "k8s_check_endpoints" }

// Description returns a short summary for the model.
func (CheckEndpointsTool) Description() string {
	return "Check Kubernetes service endpoint health. Without a service name, lists only services with zero ready endpoints (traffic blackholes). With a service name, returns full endpoint detail including ready and not-ready addresses."
}

// Schema returns the JSON Schema for the tool's arguments.
func (CheckEndpointsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Namespace to inspect. Omit or leave empty for all namespaces."},
			"service":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$","description":"Service name. If provided, returns full endpoint detail for that service only. Omit or leave empty to list all services with zero ready endpoints."}
		},
		"required":[]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (CheckEndpointsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a CheckEndpointsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONSummary, Error: err.Error()}
	}
	if env := validateOptionalNamespaceLabel(a.Namespace); env != nil {
		return nil, env
	}
	if env := validateDNS1123LabelOptional("service", a.Service); env != nil {
		return nil, env
	}
	return a, nil
}

type endpointEntry struct {
	Name              string   `json:"name"`
	Namespace         string   `json:"namespace"`
	ReadyAddresses    int      `json:"ready_addresses"`
	NotReadyAddresses int      `json:"not_ready_addresses"`
	ReadyIPs          []string `json:"ready_ips,omitempty"`
	NotReadyIPs       []string `json:"not_ready_ips,omitempty"`
	Ports             []string `json:"ports,omitempty"`
}

// svcKey uniquely identifies a service by namespace and name.
type svcKey struct{ ns, name string }

func groupByService(items []discoveryv1.EndpointSlice) map[svcKey][]discoveryv1.EndpointSlice {
	m := map[svcKey][]discoveryv1.EndpointSlice{}
	for _, sl := range items {
		svc := sl.Labels[discoveryv1.LabelServiceName]
		if svc == "" {
			continue
		}
		k := svcKey{ns: sl.Namespace, name: svc}
		m[k] = append(m[k], sl)
	}
	return m
}

func countReadyAddresses(group []discoveryv1.EndpointSlice) int {
	n := 0
	for _, sl := range group {
		for _, ep := range sl.Endpoints {
			if ep.Conditions.Ready == nil || *ep.Conditions.Ready {
				n += len(ep.Addresses)
			}
		}
	}
	return n
}

func summariseEndpoints(serviceName, namespace string, group []discoveryv1.EndpointSlice) endpointEntry {
	e := endpointEntry{Name: serviceName, Namespace: namespace}
	portSet := map[string]struct{}{}
	for _, sl := range group {
		for _, ep := range sl.Endpoints {
			if ep.Conditions.Ready == nil || *ep.Conditions.Ready {
				e.ReadyAddresses += len(ep.Addresses)
				e.ReadyIPs = append(e.ReadyIPs, ep.Addresses...)
			} else {
				e.NotReadyAddresses += len(ep.Addresses)
				e.NotReadyIPs = append(e.NotReadyIPs, ep.Addresses...)
			}
		}
		for _, p := range sl.Ports {
			if p.Protocol != nil && p.Port != nil {
				key := fmt.Sprintf("%s/%d", *p.Protocol, *p.Port)
				if _, seen := portSet[key]; !seen {
					portSet[key] = struct{}{}
					e.Ports = append(e.Ports, key)
				}
			}
		}
	}
	slices.Sort(e.Ports)
	return e
}

// Execute runs the tool and returns an envelope.
func (CheckEndpointsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(CheckEndpointsArgs)

	if a.Service != "" {
		var matching []discoveryv1.EndpointSlice
		sliceOpts := metav1.ListOptions{
			LabelSelector: discoveryv1.LabelServiceName + "=" + a.Service,
			Limit:         resourcePageSize,
		}
		for {
			page, err := deps.Kube.DiscoveryV1().EndpointSlices(a.Namespace).List(ctx, sliceOpts)
			if err != nil {
				return tools.TryMapKubeError(err)
			}
			for _, sl := range page.Items {
				if sl.Labels[discoveryv1.LabelServiceName] == a.Service {
					matching = append(matching, sl)
				}
			}
			if page.Continue == "" {
				break
			}
			sliceOpts.Continue = page.Continue
		}

		if a.Namespace != "" {
			_, svcErr := deps.Kube.CoreV1().Services(a.Namespace).Get(ctx, a.Service, metav1.GetOptions{})
			if svcErr != nil {
				if k8serrors.IsNotFound(svcErr) {
					return tools.Envelope{Outcome: tools.OutcomeNotFound, Summary: "service " + a.Service + " not found in namespace " + a.Namespace, Error: "service not found"}, nil
				}
				return tools.TryMapKubeError(svcErr)
			}
			if len(matching) == 0 {
				return okEnvelope(
					endpointEntry{Name: a.Service, Namespace: a.Namespace},
					fmt.Sprintf("service %s/%s: 0 ready (no endpoint slices)", a.Namespace, a.Service),
					deps.Limits.MaxToolBytes,
				)
			}
			e := summariseEndpoints(a.Service, a.Namespace, matching)
			return okEnvelope(
				e,
				fmt.Sprintf("service %s/%s: %d ready, %d not-ready", a.Namespace, a.Service, e.ReadyAddresses, e.NotReadyAddresses),
				deps.Limits.MaxToolBytes,
			)
		}

		// All-namespaces: use Services as the authoritative source for which
		// namespaces have this service; slices without a corresponding Service
		// are stale/orphaned and must not appear in results.
		var matchingSvcs []corev1.Service
		allSvcsOpts := metav1.ListOptions{Limit: resourcePageSize}
		for {
			page, svcsErr := deps.Kube.CoreV1().Services("").List(ctx, allSvcsOpts)
			if svcsErr != nil {
				return tools.TryMapKubeError(svcsErr)
			}
			for _, svc := range page.Items {
				if svc.Name == a.Service {
					matchingSvcs = append(matchingSvcs, svc)
				}
			}
			if page.Continue == "" {
				break
			}
			allSvcsOpts.Continue = page.Continue
		}
		if len(matchingSvcs) == 0 {
			return tools.Envelope{Outcome: tools.OutcomeNotFound, Summary: "service " + a.Service + " not found", Error: "service not found"}, nil
		}
		byNS := map[string][]discoveryv1.EndpointSlice{}
		for _, sl := range matching {
			byNS[sl.Namespace] = append(byNS[sl.Namespace], sl)
		}
		entries := make([]endpointEntry, 0, len(matchingSvcs))
		for _, svc := range matchingSvcs {
			entries = append(entries, summariseEndpoints(a.Service, svc.Namespace, byNS[svc.Namespace]))
		}
		return okEnvelope(entries, fmt.Sprintf("service %s found in %d namespace(s)", a.Service, len(entries)), deps.Limits.MaxToolBytes)
	}

	// Join the Service list with EndpointSlices so that Services with no slices
	// are included as zero-ready entries (they are traffic blackholes too).
	var svcs []corev1.Service
	svcOpts := metav1.ListOptions{Limit: resourcePageSize}
	for {
		page, err := deps.Kube.CoreV1().Services(a.Namespace).List(ctx, svcOpts)
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		svcs = append(svcs, page.Items...)
		if page.Continue == "" {
			break
		}
		svcOpts.Continue = page.Continue
	}

	var endpointSlices []discoveryv1.EndpointSlice
	epOpts := metav1.ListOptions{Limit: resourcePageSize}
	for {
		page, err := deps.Kube.DiscoveryV1().EndpointSlices(a.Namespace).List(ctx, epOpts)
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		endpointSlices = append(endpointSlices, page.Items...)
		if page.Continue == "" {
			break
		}
		epOpts.Continue = page.Continue
	}

	byService := groupByService(endpointSlices)
	var unhealthy []endpointEntry
	var total int
	for _, svc := range svcs {
		if svc.Spec.Type == corev1.ServiceTypeExternalName {
			continue
		}
		total++
		k := svcKey{ns: svc.Namespace, name: svc.Name}
		if countReadyAddresses(byService[k]) == 0 {
			unhealthy = append(unhealthy, endpointEntry{Name: svc.Name, Namespace: svc.Namespace})
		}
	}

	return okEnvelope(
		unhealthy,
		fmt.Sprintf("%d service(s) with zero ready endpoints (out of %d total)", len(unhealthy), total),
		deps.Limits.MaxToolBytes,
	)
}
