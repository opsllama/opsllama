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

	"github.com/opsllama/opsllama/internal/tools"
)

const resourcePageSize = 500

func paginateList[List any](
	listFn func(metav1.ListOptions) (List, error),
	getContinue func(List) string,
	process func(List) bool,
) error {
	return paginateListWithPageSize(resourcePageSize, listFn, getContinue, process)
}

func paginateListWithPageSize[List any](
	pageSize int64,
	listFn func(metav1.ListOptions) (List, error),
	getContinue func(List) string,
	process func(List) bool,
) error {
	opts := metav1.ListOptions{Limit: pageSize}
	for {
		page, err := listFn(opts)
		if err != nil {
			return err
		}
		keepGoing := process(page)
		if !keepGoing {
			break
		}
		cont := getContinue(page)
		if cont == "" {
			break
		}
		opts.Continue = cont
	}
	return nil
}

// paginateLimited pages through a Kubernetes list using paginateListWithPageSize,
// capping the per-page Limit at min(limit, maxPageSize) and collecting at most
// limit converted items. It reports truncated=true when the server returns more
// items than fit in the remaining limit (e.g. ignores Limit) or returns a
// non-empty Continue token after limit is reached.
func paginateLimited[List, Item, Out any](
	limit int,
	maxPageSize int64,
	listFn func(metav1.ListOptions) (List, error),
	getContinue func(List) string,
	getItems func(List) []Item,
	convert func(*Item) Out,
) ([]Out, bool, error) {
	if limit <= 0 {
		return nil, false, nil
	}
	pageSize := min(int64(limit), maxPageSize)
	var out []Out
	var truncated bool
	err := paginateListWithPageSize(
		pageSize,
		listFn,
		getContinue,
		func(page List) bool {
			items := getItems(page)
			remaining := limit - len(out)
			if len(items) > remaining {
				items = items[:remaining]
				truncated = true
			}
			for i := range items {
				out = append(out, convert(&items[i]))
			}
			if len(out) >= limit {
				if getContinue(page) != "" {
					truncated = true
				}
				return false
			}
			return true
		},
	)
	if err != nil {
		return nil, false, err
	}
	return out, truncated, nil
}

// ─── k8s_get_resource_quotas ─────────────────────────────────────────────────

// GetResourceQuotasArgs holds the arguments for the k8s_get_resource_quotas tool.
type GetResourceQuotasArgs struct {
	Namespace string `json:"namespace"`
	Cluster   string `json:"cluster,omitempty"`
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
	return json.RawMessage(schemaOptionalNamespaceOnly)
}

// Validate parses and validates raw JSON arguments.
func (GetResourceQuotasTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[GetResourceQuotasArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateOptionalNamespaceLabel(a.Namespace); env != nil {
		return nil, env
	}
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	return a, nil
}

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

func buildQuotaEntry(q corev1.ResourceQuota) quotaEntry {
	resourceNames := make(map[corev1.ResourceName]struct{})
	for resName := range q.Spec.Hard {
		resourceNames[resName] = struct{}{}
	}
	for resName := range q.Status.Hard {
		resourceNames[resName] = struct{}{}
	}
	for resName := range q.Status.Used {
		resourceNames[resName] = struct{}{}
	}

	resources := make([]quotaResource, 0, len(resourceNames))
	for resName := range resourceNames {
		hardQty, ok := q.Spec.Hard[resName]
		if !ok {
			hardQty = q.Status.Hard[resName]
		}
		usedQty := q.Status.Used[resName]
		r := quotaResource{
			Name: string(resName),
			Hard: hardQty.String(),
			Used: usedQty.String(),
		}
		if hardMillis := hardQty.MilliValue(); hardMillis > 0 {
			r.PctUsed = fmt.Sprintf("%.0f%%", float64(usedQty.MilliValue())*100/float64(hardMillis))
		}
		resources = append(resources, r)
	}
	slices.SortFunc(resources, func(a, b quotaResource) int { return cmp.Compare(a.Name, b.Name) })
	return quotaEntry{
		Name:      q.Name,
		Namespace: q.Namespace,
		Resources: resources,
	}
}

// Execute runs the tool and returns an envelope.
func (GetResourceQuotasTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetResourceQuotasArgs)
	deps, env := deps.ForCluster(a.Cluster)
	if env != nil {
		return *env, nil
	}

	limit := effectiveLimit(deps)
	pageSize := int64(limit)
	if pageSize > resourcePageSize {
		pageSize = resourcePageSize
	}
	var entries []quotaEntry
	var truncated bool
	err := paginateListWithPageSize(
		pageSize,
		func(opts metav1.ListOptions) (*corev1.ResourceQuotaList, error) {
			return deps.Kube.CoreV1().ResourceQuotas(a.Namespace).List(ctx, opts)
		},
		func(l *corev1.ResourceQuotaList) string { return l.Continue },
		func(l *corev1.ResourceQuotaList) bool {
			for _, q := range l.Items {
				entries = append(entries, buildQuotaEntry(q))
				if len(entries) >= limit {
					truncated = true
					return false
				}
			}
			return true
		},
	)
	if err != nil {
		return tools.TryMapKubeError(err)
	}

	retEnv := okEnvelope(entries, fmt.Sprintf("%d quota(s) found", len(entries)), deps.Limits.MaxToolBytes)
	if truncated && !retEnv.Truncated {
		retEnv.Truncated = true
		retEnv.Summary += truncatedSuffix
	}
	return retEnv, nil
}

// ─── k8s_list_pending_pvcs ───────────────────────────────────────────────────

// ListPendingPVCsArgs holds the arguments for the k8s_list_pending_pvcs tool.
type ListPendingPVCsArgs struct {
	Namespace string `json:"namespace"`
	Cluster   string `json:"cluster,omitempty"`
}

// ListPendingPVCsTool implements tools.Tool for k8s_list_pending_pvcs.
type ListPendingPVCsTool struct{}

// Name returns the tool identifier.
func (ListPendingPVCsTool) Name() string { return "k8s_list_pending_pvcs" }

// Description returns a short summary for the model.
func (ListPendingPVCsTool) Description() string {
	return "List PersistentVolumeClaims in Pending or Lost phase. Helps diagnose pods stuck waiting for storage to be provisioned or attached."
}

type pvcEntry struct {
	Name             string   `json:"name"`
	Namespace        string   `json:"namespace"`
	Phase            string   `json:"phase"`
	StorageClass     string   `json:"storage_class,omitempty"`
	AccessModes      []string `json:"access_modes,omitempty"`
	RequestedStorage string   `json:"requested_storage,omitempty"`
}

func buildPVCEntry(pvc corev1.PersistentVolumeClaim) pvcEntry {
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
	return e
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListPendingPVCsTool) Schema() json.RawMessage {
	return json.RawMessage(schemaOptionalNamespaceOnly)
}

// Validate parses and validates raw JSON arguments.
func (ListPendingPVCsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[ListPendingPVCsArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateOptionalNamespaceLabel(a.Namespace); env != nil {
		return nil, env
	}
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ListPendingPVCsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ListPendingPVCsArgs)
	deps, env := deps.ForCluster(a.Cluster)
	if env != nil {
		return *env, nil
	}

	limit := effectiveLimit(deps)
	pageSize := int64(limit)
	if pageSize > resourcePageSize {
		pageSize = resourcePageSize
	}
	var entries []pvcEntry
	var truncated bool
	err := paginateListWithPageSize(
		pageSize,
		func(opts metav1.ListOptions) (*corev1.PersistentVolumeClaimList, error) {
			return deps.Kube.CoreV1().PersistentVolumeClaims(a.Namespace).List(ctx, opts)
		},
		func(l *corev1.PersistentVolumeClaimList) string { return l.Continue },
		func(l *corev1.PersistentVolumeClaimList) bool {
			for _, pvc := range l.Items {
				if pvc.Status.Phase == corev1.ClaimPending || pvc.Status.Phase == corev1.ClaimLost {
					entries = append(entries, buildPVCEntry(pvc))
					if len(entries) >= limit {
						truncated = true
						return false
					}
				}
			}
			return true
		},
	)
	if err != nil {
		return tools.TryMapKubeError(err)
	}

	retEnv := okEnvelope(entries, fmt.Sprintf("%d Pending/Lost PVC(s)", len(entries)), deps.Limits.MaxToolBytes)
	if truncated && !retEnv.Truncated {
		retEnv.Truncated = true
		retEnv.Summary += truncatedSuffix
	}
	return retEnv, nil
}

// ─── k8s_check_endpoints ─────────────────────────────────────────────────────

// CheckEndpointsArgs holds the arguments for the k8s_check_endpoints tool.
type CheckEndpointsArgs struct {
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
	Cluster   string `json:"cluster,omitempty"`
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
	return json.RawMessage(schemaCheckEndpoints)
}

// Validate parses and validates raw JSON arguments.
func (CheckEndpointsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	a, env := unmarshalArgs[CheckEndpointsArgs](raw)
	if env != nil {
		return nil, env
	}
	if env := validateOptionalNamespaceAndService(a.Namespace, a.Service); env != nil {
		return nil, env
	}
	if env := validateOptionalClusterName(a.Cluster); env != nil {
		return nil, env
	}
	return a, nil
}

type endpointEntry struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace"`
	Selector          map[string]string `json:"selector,omitempty"`
	ReadyAddresses    int               `json:"ready_addresses"`
	NotReadyAddresses int               `json:"not_ready_addresses"`
	ReadyIPs          []string          `json:"ready_ips,omitempty"`
	NotReadyIPs       []string          `json:"not_ready_ips,omitempty"`
	Ports             []string          `json:"ports,omitempty"`
	ExternalName      string            `json:"external_name,omitempty"`
}

// svcKey uniquely identifies a service by namespace and name.
type svcKey struct{ ns, name string }

// buildReadyCounts paginates all EndpointSlices in the namespace and aggregates
// ready-address counts per service key in a single pass, avoiding the need to
// hold the full slice list in memory before processing (O(endpoints) time and
// O(services) peak memory instead of O(services × endpoints) / O(all slices)).
func buildReadyCounts(ctx context.Context, deps tools.Deps, namespace string) (map[svcKey]int, error) {
	counts := map[svcKey]int{}
	err := paginateList(
		func(opts metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
			return deps.Kube.DiscoveryV1().EndpointSlices(namespace).List(ctx, opts)
		},
		func(l *discoveryv1.EndpointSliceList) string { return l.Continue },
		func(l *discoveryv1.EndpointSliceList) bool {
			for _, sl := range l.Items {
				svc := sl.Labels[discoveryv1.LabelServiceName]
				if svc == "" {
					continue
				}
				k := svcKey{ns: sl.Namespace, name: svc}
				for _, ep := range sl.Endpoints {
					if ep.Conditions.Ready != nil && *ep.Conditions.Ready {
						counts[k] += len(ep.Addresses)
					}
				}
			}
			return true
		},
	)
	return counts, err
}

func processEndpoint(ep discoveryv1.Endpoint, e *endpointEntry) {
	if ep.Conditions.Ready != nil && *ep.Conditions.Ready {
		e.ReadyAddresses += len(ep.Addresses)
		e.ReadyIPs = append(e.ReadyIPs, ep.Addresses...)
	} else {
		e.NotReadyAddresses += len(ep.Addresses)
		e.NotReadyIPs = append(e.NotReadyIPs, ep.Addresses...)
	}
}

func processPorts(ports []discoveryv1.EndpointPort, portSet map[string]struct{}, e *endpointEntry) {
	for _, p := range ports {
		if p.Protocol != nil && p.Port != nil {
			key := fmt.Sprintf("%s/%d", *p.Protocol, *p.Port)
			if _, seen := portSet[key]; !seen {
				portSet[key] = struct{}{}
				e.Ports = append(e.Ports, key)
			}
		}
	}
}

func summariseEndpoints(serviceName, namespace string, group []discoveryv1.EndpointSlice) endpointEntry {
	e := endpointEntry{Name: serviceName, Namespace: namespace}
	portSet := map[string]struct{}{}
	for _, sl := range group {
		for _, ep := range sl.Endpoints {
			processEndpoint(ep, &e)
		}
		processPorts(sl.Ports, portSet, &e)
	}
	slices.Sort(e.Ports)
	return e
}

func listMatchingSlices(ctx context.Context, deps tools.Deps, namespace, service string) ([]discoveryv1.EndpointSlice, error) {
	var matching []discoveryv1.EndpointSlice
	err := paginateList(
		func(opts metav1.ListOptions) (*discoveryv1.EndpointSliceList, error) {
			opts.LabelSelector = discoveryv1.LabelServiceName + "=" + service
			return deps.Kube.DiscoveryV1().EndpointSlices(namespace).List(ctx, opts)
		},
		func(l *discoveryv1.EndpointSliceList) string { return l.Continue },
		func(l *discoveryv1.EndpointSliceList) bool {
			for _, sl := range l.Items {
				if sl.Labels[discoveryv1.LabelServiceName] == service {
					matching = append(matching, sl)
				}
			}
			return true
		},
	)
	return matching, err
}

// executeSpecificServiceAllNamespaces handles the no-namespace case: lists all services matching
// the given name across all namespaces, then lists EndpointSlices only for non-ExternalName services.
func executeSpecificServiceAllNamespaces(ctx context.Context, service string, deps tools.Deps) (tools.Envelope, error) {
	var matchingSvcs []corev1.Service
	err := paginateList(
		func(opts metav1.ListOptions) (*corev1.ServiceList, error) {
			opts.FieldSelector = "metadata.name=" + service
			return deps.Kube.CoreV1().Services("").List(ctx, opts)
		},
		func(l *corev1.ServiceList) string { return l.Continue },
		func(l *corev1.ServiceList) bool {
			matchingSvcs = append(matchingSvcs, l.Items...)
			return true
		},
	)
	if err != nil {
		return tools.Envelope{}, err
	}
	if len(matchingSvcs) == 0 {
		return tools.Envelope{Outcome: tools.OutcomeNotFound, Summary: "service " + service + " not found", Error: "service not found"}, nil
	}

	// Only list EndpointSlices if at least one non-ExternalName service exists.
	// This avoids RBAC failures on ExternalName services that have no endpoints.
	needsSlices := false
	for _, svc := range matchingSvcs {
		if svc.Spec.Type != corev1.ServiceTypeExternalName {
			needsSlices = true
			break
		}
	}

	byNS := map[string][]discoveryv1.EndpointSlice{}
	if needsSlices {
		matching, sliceErr := listMatchingSlices(ctx, deps, "", service)
		if sliceErr != nil {
			return tools.Envelope{}, sliceErr
		}
		for _, sl := range matching {
			byNS[sl.Namespace] = append(byNS[sl.Namespace], sl)
		}
	}

	entries := make([]endpointEntry, 0, len(matchingSvcs))
	for _, svc := range matchingSvcs {
		if svc.Spec.Type == corev1.ServiceTypeExternalName {
			entries = append(entries, endpointEntry{Name: service, Namespace: svc.Namespace, ExternalName: svc.Spec.ExternalName})
		} else {
			e := summariseEndpoints(service, svc.Namespace, byNS[svc.Namespace])
			e.Selector = svc.Spec.Selector
			entries = append(entries, e)
		}
	}
	return okEnvelope(entries, fmt.Sprintf("service %s found in %d namespace(s)", service, len(entries)), deps.Limits.MaxToolBytes), nil
}

// executeSpecificService looks up a named service and its endpoint health.
// The Service object is fetched first so that ExternalName services and NotFound
// cases are resolved without an unnecessary (and RBAC-gated) EndpointSlice list.
func executeSpecificService(ctx context.Context, a CheckEndpointsArgs, deps tools.Deps) (tools.Envelope, error) {
	if a.Namespace != "" {
		svc, svcErr := deps.Kube.CoreV1().Services(a.Namespace).Get(ctx, a.Service, metav1.GetOptions{})
		if svcErr != nil {
			if k8serrors.IsNotFound(svcErr) {
				return tools.Envelope{Outcome: tools.OutcomeNotFound, Summary: "service " + a.Service + " not found in namespace " + a.Namespace, Error: "service not found"}, nil
			}
			return tools.TryMapKubeError(svcErr)
		}
		if svc.Spec.Type == corev1.ServiceTypeExternalName {
			return okEnvelope(
				endpointEntry{Name: a.Service, Namespace: a.Namespace, ExternalName: svc.Spec.ExternalName},
				fmt.Sprintf("service %s/%s is an ExternalName service pointing to %s (no Kubernetes endpoints)", a.Namespace, a.Service, svc.Spec.ExternalName),
				deps.Limits.MaxToolBytes,
			), nil
		}
		matching, err := listMatchingSlices(ctx, deps, a.Namespace, a.Service)
		if err != nil {
			return tools.TryMapKubeError(err)
		}
		if len(matching) == 0 {
			return okEnvelope(
				endpointEntry{Name: a.Service, Namespace: a.Namespace, Selector: svc.Spec.Selector},
				fmt.Sprintf("service %s/%s: 0 ready (no endpoint slices)", a.Namespace, a.Service),
				deps.Limits.MaxToolBytes,
			), nil
		}
		e := summariseEndpoints(a.Service, a.Namespace, matching)
		e.Selector = svc.Spec.Selector
		return okEnvelope(
			e,
			fmt.Sprintf("service %s/%s: %d ready, %d not-ready", a.Namespace, a.Service, e.ReadyAddresses, e.NotReadyAddresses),
			deps.Limits.MaxToolBytes,
		), nil
	}

	env, err := executeSpecificServiceAllNamespaces(ctx, a.Service, deps)
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	return env, nil
}

func executeListUnhealthyServices(ctx context.Context, a CheckEndpointsArgs, deps tools.Deps) (tools.Envelope, error) {
	readyCounts, err := buildReadyCounts(ctx, deps, a.Namespace)
	if err != nil {
		return tools.TryMapKubeError(err)
	}

	var unhealthy []endpointEntry
	var total int
	err = paginateList(
		func(opts metav1.ListOptions) (*corev1.ServiceList, error) {
			return deps.Kube.CoreV1().Services(a.Namespace).List(ctx, opts)
		},
		func(l *corev1.ServiceList) string { return l.Continue },
		func(l *corev1.ServiceList) bool {
			for _, svc := range l.Items {
				if svc.Spec.Type == corev1.ServiceTypeExternalName {
					continue
				}
				total++
				k := svcKey{ns: svc.Namespace, name: svc.Name}
				if readyCounts[k] == 0 {
					unhealthy = append(unhealthy, endpointEntry{Name: svc.Name, Namespace: svc.Namespace, Selector: svc.Spec.Selector})
				}
			}
			return true
		},
	)
	if err != nil {
		return tools.TryMapKubeError(err)
	}

	return okEnvelope(
		unhealthy,
		fmt.Sprintf("%d service(s) with zero ready endpoints (out of %d total)", len(unhealthy), total),
		deps.Limits.MaxToolBytes,
	), nil
}

// Execute runs the tool and returns an envelope.
func (CheckEndpointsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(CheckEndpointsArgs)
	deps, env := deps.ForCluster(a.Cluster)
	if env != nil {
		return *env, nil
	}
	if a.Service != "" {
		return executeSpecificService(ctx, a, deps)
	}
	return executeListUnhealthyServices(ctx, a, deps)
}
