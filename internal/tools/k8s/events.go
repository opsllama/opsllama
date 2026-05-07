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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devops-thiago/opsllama/internal/tools"
)

type eventEntry struct {
	Namespace string     `json:"namespace"`
	Regarding string     `json:"regarding"`
	Reason    string     `json:"reason"`
	Note      string     `json:"note"`
	Type      string     `json:"type"`
	Count     int32      `json:"count"`
	FirstTime *time.Time `json:"first_time,omitempty"`
	LastTime  *time.Time `json:"last_time,omitempty"`
}

// GetPodEventsArgs holds the arguments for the k8s_get_pod_events tool.
type GetPodEventsArgs struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Limit     int    `json:"limit,omitempty"`
}

// GetPodEventsTool implements tools.Tool for k8s_get_pod_events.
type GetPodEventsTool struct{}

// Name returns the tool identifier.
func (GetPodEventsTool) Name() string { return "k8s_get_pod_events" }

// Description returns a short summary for the model.
func (GetPodEventsTool) Description() string {
	return "Get Kubernetes events for a specific pod. Prefers events.k8s.io/v1; falls back to core events."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetPodEventsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","minLength":1,"maxLength":63,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"},
			"pod":{"type":"string","minLength":1,"maxLength":253},
			"limit":{"type":"integer","description":"Max events (default 30)","minimum":1,"maximum":200}
		},
		"required":["namespace","pod"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetPodEventsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetPodEventsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONSummary, Error: err.Error()}
	}
	if a.Namespace == "" || a.Pod == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and pod are required"}
	}
	if env := validateNamespaceLabel(a.Namespace); env != nil {
		return nil, env
	}
	if env := validateDNS1123Subdomain("pod", a.Pod); env != nil {
		return nil, env
	}
	if a.Limit <= 0 {
		a.Limit = 30
	}
	if a.Limit > 200 {
		a.Limit = 200
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetPodEventsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetPodEventsArgs)
	entries, source, evErr := getPodEvents(ctx, deps, a.Namespace, a.Pod, a.Limit)
	if evErr != nil {
		return tools.TryMapKubeError(evErr)
	}
	data, truncated := tools.TruncateForModel(entries, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("%d event(s) for pod %s/%s (via %s)", len(entries), a.Namespace, a.Pod, source)
	if truncated {
		sum += truncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// getPodEvents tries events.k8s.io/v1 first, falls back to core v1.
// Returns the last error when both APIs fail.
func getPodEvents(ctx context.Context, deps tools.Deps, ns, pod string, limit int) ([]eventEntry, string, error) {
	fieldSel := fmt.Sprintf("regarding.kind=Pod,regarding.name=%s", pod)
	evList, err := deps.Kube.EventsV1().Events(ns).List(ctx, metav1.ListOptions{
		FieldSelector: fieldSel,
		Limit:         int64(limit),
	})
	if err == nil {
		return eventsV1ToEntries(evList.Items, limit), "events.k8s.io/v1", nil
	}
	// Do not fall back on context cancellation/deadline — propagate immediately.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, "unavailable", err
	}
	coreSel := fmt.Sprintf("involvedObject.kind=Pod,involvedObject.name=%s", pod)
	coreList, err2 := deps.Kube.CoreV1().Events(ns).List(ctx, metav1.ListOptions{
		FieldSelector: coreSel,
		Limit:         int64(limit),
	})
	if err2 != nil {
		return nil, "unavailable", err2
	}
	return coreEventsToEntries(coreList.Items, limit), "core/v1", nil
}

func eventsV1ToEntries(items []eventsv1.Event, limit int) []eventEntry {
	var out []eventEntry
	for i := range items {
		if i >= limit {
			break
		}
		e := &items[i]
		entry := eventEntry{
			Namespace: e.Namespace,
			Regarding: fmt.Sprintf("%s/%s", e.Regarding.Kind, e.Regarding.Name),
			Reason:    e.Reason,
			Note:      e.Note,
			Type:      e.Type,
			Count:     e.DeprecatedCount,
		}
		if !e.EventTime.IsZero() {
			t := e.EventTime.Time
			entry.FirstTime = &t
		}
		out = append(out, entry)
	}
	return out
}

func coreEventsToEntries(items []corev1.Event, limit int) []eventEntry {
	var out []eventEntry
	for i := range items {
		if i >= limit {
			break
		}
		e := &items[i]
		entry := eventEntry{
			Namespace: e.Namespace,
			Regarding: fmt.Sprintf("%s/%s", e.InvolvedObject.Kind, e.InvolvedObject.Name),
			Reason:    e.Reason,
			Note:      e.Message,
			Type:      e.Type,
			Count:     e.Count,
		}
		if !e.FirstTimestamp.IsZero() {
			t := e.FirstTimestamp.Time
			entry.FirstTime = &t
		}
		if !e.LastTimestamp.IsZero() {
			t := e.LastTimestamp.Time
			entry.LastTime = &t
		}
		out = append(out, entry)
	}
	return out
}

// ListWarningEventsArgs holds the arguments for the k8s_list_warning_events tool.
type ListWarningEventsArgs struct {
	Namespace string `json:"namespace"`
	Limit     int    `json:"limit,omitempty"`
}

// ListWarningEventsTool implements tools.Tool for k8s_list_warning_events.
type ListWarningEventsTool struct{}

// Name returns the tool identifier.
func (ListWarningEventsTool) Name() string { return "k8s_list_warning_events" }

// Description returns a short summary for the model.
func (ListWarningEventsTool) Description() string {
	return "List Warning-type Kubernetes events in a namespace."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListWarningEventsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"},
			"limit":{"type":"integer","description":"Max events (default 50)","minimum":1,"maximum":200}
		},
		"required":[]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (ListWarningEventsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ListWarningEventsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONSummary, Error: err.Error()}
	}
	if env := validateOptionalNamespaceLabel(a.Namespace); env != nil {
		return nil, env
	}
	if a.Limit <= 0 {
		a.Limit = 50
	}
	if a.Limit > 200 {
		a.Limit = 200
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ListWarningEventsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ListWarningEventsArgs)
	coreList, err := deps.Kube.CoreV1().Events(a.Namespace).List(ctx, metav1.ListOptions{
		FieldSelector: "type=Warning",
	})
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	entries := coreEventsToEntries(coreList.Items, a.Limit)
	data, truncated := tools.TruncateForModel(entries, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("%d warning event(s) in namespace %q", len(entries), coalesceNS(a.Namespace))
	if truncated {
		sum += truncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// GetPodRestartEvidenceArgs holds the arguments for the k8s_get_pod_restart_evidence tool.
type GetPodRestartEvidenceArgs struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Container string `json:"container,omitempty"`
}

// GetPodRestartEvidenceTool implements tools.Tool for k8s_get_pod_restart_evidence.
type GetPodRestartEvidenceTool struct{}

// Name returns the tool identifier.
func (GetPodRestartEvidenceTool) Name() string { return "k8s_get_pod_restart_evidence" }

// Description returns a short summary for the model.
func (GetPodRestartEvidenceTool) Description() string {
	return "Gather restart evidence for a pod: status, last termination state, events, and bounded previous logs."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetPodRestartEvidenceTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","minLength":1,"maxLength":63,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"},
			"pod":{"type":"string","minLength":1,"maxLength":253},
			"container":{"type":"string","description":"Container name (defaults to first container)","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"}
		},
		"required":["namespace","pod"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetPodRestartEvidenceTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetPodRestartEvidenceArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONSummary, Error: err.Error()}
	}
	if a.Namespace == "" || a.Pod == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and pod are required"}
	}
	if env := validateNamespaceLabel(a.Namespace); env != nil {
		return nil, env
	}
	if env := validateDNS1123Subdomain("pod", a.Pod); env != nil {
		return nil, env
	}
	if env := validateDNS1123LabelOptional("container", a.Container); env != nil {
		return nil, env
	}
	return a, nil
}

// restartEvidence is the Data payload returned by k8s_get_pod_restart_evidence.
type restartEvidence struct {
	PodStatus  podDetailView `json:"pod_status"`
	Events     []eventEntry  `json:"events"`
	PrevLogs   string        `json:"previous_logs,omitempty"`
	LogsNote   string        `json:"logs_note,omitempty"`
	EventsNote string        `json:"events_note,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (GetPodRestartEvidenceTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetPodRestartEvidenceArgs)
	pod, err := deps.Kube.CoreV1().Pods(a.Namespace).Get(ctx, a.Pod, metav1.GetOptions{})
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	container := resolveContainerName(pod, a.Container)

	events, evErr, ctxErr := fetchEventsForRestartEvidence(ctx, deps, a.Namespace, a.Pod)
	if ctxErr != nil {
		return tools.Envelope{}, ctxErr
	}

	prevLogs, ctxErr := fetchPreviousContainerLogs(ctx, deps, a.Namespace, a.Pod, container)
	if ctxErr != nil {
		return tools.Envelope{}, ctxErr
	}

	ev := buildRestartEvidence(pod, events, prevLogs, evErr)
	data, truncated := tools.TruncateForModel(ev, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("Restart evidence for pod %s/%s container=%q: %d events, previous logs=%v",
		a.Namespace, a.Pod, container, len(events), prevLogs != "")
	if truncated {
		sum += truncatedSuffix
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// resolveContainerName returns the requested container, or the pod's first
// container when none was specified. Returns "" if neither is available.
func resolveContainerName(pod *corev1.Pod, requested string) string {
	if requested != "" {
		return requested
	}
	if len(pod.Spec.Containers) > 0 {
		return pod.Spec.Containers[0].Name
	}
	return ""
}

// fetchEventsForRestartEvidence wraps getPodEvents and splits its error into
// two channels: ctx errors (caller must propagate) vs. transport errors
// (caller should fold into the response as a note).
func fetchEventsForRestartEvidence(
	ctx context.Context, deps tools.Deps, ns, pod string,
) (events []eventEntry, transportErr, ctxErr error) {
	events, _, err := getPodEvents(ctx, deps, ns, pod, 20)
	if err == nil {
		return events, nil, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, nil, err
	}
	return events, err, nil
}

// fetchPreviousContainerLogs returns bounded previous container logs on a
// best-effort basis. The byte cap is deps.Limits.MaxLogBytes (fallback 64 KiB)
// to keep the log slice within the overall MaxToolBytes budget once embedded
// in the evidence struct. ctx errors are propagated; "no previous logs"
// errors are folded into an empty string.
func fetchPreviousContainerLogs(
	ctx context.Context, deps tools.Deps, ns, pod, container string,
) (string, error) {
	maxBytes := deps.Limits.MaxLogBytes
	if maxBytes <= 0 {
		maxBytes = 64 * 1024
	}
	tailLines := int64(100)
	logReq := deps.Kube.CoreV1().Pods(ns).GetLogs(pod, &corev1.PodLogOptions{
		Container: container,
		Previous:  true,
		TailLines: &tailLines,
	})
	stream, err := logReq.Stream(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
		return "", nil // non-fatal: pod may not have a previous container yet
	}
	defer func() { _ = stream.Close() }()

	content, _, err := readBoundedStream(stream, maxBytes)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "", err
	}
	// Return whatever partial content was read on other errors (best-effort).
	return tools.ScrubRedact(content), nil
}

// buildRestartEvidence assembles the final restartEvidence payload, attaching
// human-readable notes when events couldn't be fetched or no previous logs
// were available.
func buildRestartEvidence(
	pod *corev1.Pod, events []eventEntry, prevLogs string, evErr error,
) restartEvidence {
	ev := restartEvidence{
		PodStatus: podDetail(pod),
		Events:    events,
		PrevLogs:  prevLogs,
	}
	if evErr != nil {
		ev.EventsNote = "events unavailable: " + evErr.Error()
	}
	if prevLogs == "" {
		ev.LogsNote = "Previous container logs not available (pod may not have restarted yet, or logs have been garbage collected)."
	}
	return ev
}
