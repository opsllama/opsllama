package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/thiago-gonzaga/sre-agent/internal/tools"
)

// ─── k8s_list_unhealthy_pods ─────────────────────────────────────────────────

// ListUnhealthyPodsArgs holds the arguments for the k8s_list_unhealthy_pods tool.
type ListUnhealthyPodsArgs struct {
	Namespace string `json:"namespace"`
	Limit     int    `json:"limit,omitempty"`
}

// ListUnhealthyPodsTool implements tools.Tool for k8s_list_unhealthy_pods.
type ListUnhealthyPodsTool struct{}

// Name returns the tool identifier.
func (ListUnhealthyPodsTool) Name() string { return "k8s_list_unhealthy_pods" }

// Description returns a short summary for the model.
func (ListUnhealthyPodsTool) Description() string {
	return "List pods that are not Running/Succeeded: CrashLoopBackOff, ImagePullBackOff, Pending, Failed, OOMKilled, etc."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListUnhealthyPodsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","description":"Kubernetes namespace; empty string means all namespaces","maxLength":253},
			"limit":{"type":"integer","description":"Max number of pods to return (default 50)","minimum":1,"maximum":500}
		},
		"required":[]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (ListUnhealthyPodsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ListUnhealthyPodsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.Limit <= 0 {
		a.Limit = 50
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (t ListUnhealthyPodsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ListUnhealthyPodsArgs)
	ns := a.Namespace
	pods, err := deps.Kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	var unhealthy []podSummary
	for _, p := range pods.Items {
		if s := podHealthSummary(&p); s != nil {
			unhealthy = append(unhealthy, *s)
			if len(unhealthy) >= a.Limit {
				break
			}
		}
	}
	data, truncated := tools.TruncateForModel(unhealthy, deps.Limits.MaxToolBytes)
	sumText := fmt.Sprintf("%d unhealthy pod(s) found in namespace %q", len(unhealthy), coalesceNS(ns))
	if truncated {
		sumText += " (output truncated to byte limit; not all pods shown)"
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sumText, Data: data, Truncated: truncated}, nil
}

// ─── k8s_list_restarted_pods ─────────────────────────────────────────────────

// ListRestartedPodsArgs holds the arguments for the k8s_list_restarted_pods tool.
type ListRestartedPodsArgs struct {
	Namespace    string `json:"namespace"`
	MinRestarts  int    `json:"min_restarts,omitempty"`
	SinceMinutes int    `json:"since_minutes,omitempty"`
	Limit        int    `json:"limit,omitempty"`
}

// ListRestartedPodsTool implements tools.Tool for k8s_list_restarted_pods.
type ListRestartedPodsTool struct{}

// Name returns the tool identifier.
func (ListRestartedPodsTool) Name() string { return "k8s_list_restarted_pods" }

// Description returns a short summary for the model.
func (ListRestartedPodsTool) Description() string {
	return "List pods/containers that have restarted, including restart count, last termination reason, exit code, and time."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListRestartedPodsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","description":"Kubernetes namespace; empty = all","maxLength":253},
			"min_restarts":{"type":"integer","description":"Only include containers with at least this many restarts (default 1)","minimum":1},
			"since_minutes":{"type":"integer","description":"Only include restarts that finished within this many minutes (0 = any time)","minimum":0},
			"limit":{"type":"integer","description":"Max results (default 50)","minimum":1,"maximum":500}
		},
		"required":[]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (ListRestartedPodsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ListRestartedPodsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.MinRestarts <= 0 {
		a.MinRestarts = 1
	}
	if a.Limit <= 0 {
		a.Limit = 50
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (t ListRestartedPodsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(ListRestartedPodsArgs)
	pods, err := deps.Kube.CoreV1().Pods(a.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	var results []restartedContainer
	cutoff := time.Time{}
	if a.SinceMinutes > 0 {
		cutoff = deps.Clock.Now().Add(-time.Duration(a.SinceMinutes) * time.Minute)
	}
	for _, p := range pods.Items {
		for _, cs := range append(p.Status.ContainerStatuses, p.Status.InitContainerStatuses...) {
			if int(cs.RestartCount) < a.MinRestarts {
				continue
			}
			var lastReason, lastMsg string
			var lastFinished *time.Time
			var exitCode int32
			if cs.LastTerminationState.Terminated != nil {
				t := cs.LastTerminationState.Terminated
				lastReason = t.Reason
				lastMsg = t.Message
				exitCode = t.ExitCode
				ft := t.FinishedAt.Time
				lastFinished = &ft
			}
			if !cutoff.IsZero() && lastFinished != nil && lastFinished.Before(cutoff) {
				continue
			}
			results = append(results, restartedContainer{
				Namespace:    p.Namespace,
				Pod:          p.Name,
				Container:    cs.Name,
				RestartCount: cs.RestartCount,
				LastReason:   lastReason,
				LastMessage:  lastMsg,
				ExitCode:     exitCode,
				LastFinished: lastFinished,
				OwnerKind:    ownerKind(&p),
				OwnerName:    ownerName(&p),
			})
			if len(results) >= a.Limit {
				break
			}
		}
		if len(results) >= a.Limit {
			break
		}
	}
	data, truncated := tools.TruncateForModel(results, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("%d container(s) with ≥%d restarts found", len(results), a.MinRestarts)
	if truncated {
		sum += " (output truncated)"
	}
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// ─── k8s_get_pod ─────────────────────────────────────────────────────────────

// GetPodArgs holds the arguments for the k8s_get_pod tool.
type GetPodArgs struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// GetPodTool implements tools.Tool for k8s_get_pod.
type GetPodTool struct{}

// Name returns the tool identifier.
func (GetPodTool) Name() string { return "k8s_get_pod" }

// Description returns a short summary for the model.
func (GetPodTool) Description() string {
	return "Get detailed status of a specific pod including container states and restart info."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetPodTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"namespace":{"type":"string","minLength":1,"maxLength":253},"name":{"type":"string","minLength":1,"maxLength":253}},"required":["namespace","name"]}`)
}

// Validate parses and validates raw JSON arguments.
func (GetPodTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetPodArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.Namespace == "" || a.Name == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and name are required"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetPodTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetPodArgs)
	pod, err := deps.Kube.CoreV1().Pods(a.Namespace).Get(ctx, a.Name, metav1.GetOptions{})
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	data, _ := json.Marshal(podDetail(pod))
	return tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: fmt.Sprintf("Pod %s/%s phase=%s", a.Namespace, a.Name, pod.Status.Phase),
		Data:    json.RawMessage(data),
	}, nil
}

// ─── k8s_get_pod_logs ────────────────────────────────────────────────────────

// GetPodLogsArgs holds the arguments for the k8s_get_pod_logs tool.
type GetPodLogsArgs struct {
	Namespace    string `json:"namespace"`
	Pod          string `json:"pod"`
	Container    string `json:"container,omitempty"`
	TailLines    int64  `json:"tail_lines,omitempty"`
	SinceSeconds int64  `json:"since_seconds,omitempty"`
	Previous     bool   `json:"previous,omitempty"`
}

// GetPodLogsTool implements tools.Tool for k8s_get_pod_logs.
type GetPodLogsTool struct{}

// Name returns the tool identifier.
func (GetPodLogsTool) Name() string { return "k8s_get_pod_logs" }

// Description returns a short summary for the model.
func (GetPodLogsTool) Description() string {
	return "Fetch bounded pod logs. Optionally set tail_lines (default 100) or since_seconds. Set previous=true to get logs from a restarted container."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetPodLogsTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","minLength":1,"maxLength":253},
			"pod":{"type":"string","minLength":1,"maxLength":253},
			"container":{"type":"string","description":"Container name; omit for single-container pods","maxLength":63},
			"tail_lines":{"type":"integer","description":"Number of log lines from the end (default: 100 if omitted)","minimum":1,"maximum":500},
			"since_seconds":{"type":"integer","description":"Seconds of log history to fetch","minimum":1},
			"previous":{"type":"boolean","description":"Fetch previous terminated container logs"}
		},
		"required":["namespace","pod"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetPodLogsTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetPodLogsArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.Namespace == "" || a.Pod == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace and pod are required"}
	}
	if a.TailLines <= 0 && a.SinceSeconds <= 0 {
		a.TailLines = 100 // default to last 100 lines to stay bounded
	}
	if a.TailLines > 500 {
		a.TailLines = 500
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetPodLogsTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(GetPodLogsArgs)
	opts := &corev1.PodLogOptions{
		Container: a.Container,
		Previous:  a.Previous,
	}
	if a.TailLines > 0 {
		opts.TailLines = &a.TailLines
	}
	if a.SinceSeconds > 0 {
		opts.SinceSeconds = &a.SinceSeconds
	}
	req := deps.Kube.CoreV1().Pods(a.Namespace).GetLogs(a.Pod, opts)
	stream, err := req.Stream(ctx)
	if err != nil {
		return tools.TryMapKubeError(err)
	}
	defer func() { _ = stream.Close() }()

	maxBytes := int64(deps.Limits.MaxLogBytes)
	if maxBytes <= 0 {
		maxBytes = 256 * 1024
	}
	buf := make([]byte, maxBytes+1)
	n, _ := io.ReadFull(stream, buf)
	truncated := false
	if n > int(maxBytes) {
		n = int(maxBytes)
		truncated = true
	}
	text := tools.ScrubRedact(string(buf[:n]))
	prevLabel := ""
	if a.Previous {
		prevLabel = " (previous instance)"
	}
	sum := fmt.Sprintf("Logs for %s/%s%s container=%q", a.Namespace, a.Pod, prevLabel, a.Container)
	if truncated {
		sum += " (truncated to byte limit; earliest lines omitted)"
	}
	data, _ := json.Marshal(text)
	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: json.RawMessage(data), Truncated: truncated}, nil
}

// ─── helpers ─────────────────────────────────────────────────────────────────

type podSummary struct {
	Namespace  string           `json:"namespace"`
	Name       string           `json:"name"`
	Phase      string           `json:"phase"`
	Reason     string           `json:"reason,omitempty"`
	Containers []containerIssue `json:"containers,omitempty"`
}

type containerIssue struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type restartedContainer struct {
	Namespace    string     `json:"namespace"`
	Pod          string     `json:"pod"`
	Container    string     `json:"container"`
	RestartCount int32      `json:"restart_count"`
	LastReason   string     `json:"last_reason,omitempty"`
	LastMessage  string     `json:"last_message,omitempty"`
	ExitCode     int32      `json:"exit_code"`
	LastFinished *time.Time `json:"last_finished,omitempty"`
	OwnerKind    string     `json:"owner_kind,omitempty"`
	OwnerName    string     `json:"owner_name,omitempty"`
}

func podHealthSummary(p *corev1.Pod) *podSummary {
	switch p.Status.Phase {
	case corev1.PodRunning, corev1.PodSucceeded, corev1.PodFailed, corev1.PodPending:
		// proceed to container check
	case corev1.PodUnknown:
		// Unknown is unhealthy — report it immediately without a container check.
		return &podSummary{
			Namespace: p.Namespace,
			Name:      p.Name,
			Phase:     string(corev1.PodUnknown),
			Reason:    p.Status.Reason,
		}
	default:
		return nil
	}
	s := &podSummary{Namespace: p.Namespace, Name: p.Name, Phase: string(p.Status.Phase), Reason: p.Status.Reason}
	for _, cs := range append(p.Status.ContainerStatuses, p.Status.InitContainerStatuses...) {
		if w := cs.State.Waiting; w != nil {
			switch w.Reason {
			case "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "OOMKilled",
				"CreateContainerConfigError", "InvalidImageName", "RunContainerError":
				s.Containers = append(s.Containers, containerIssue{Name: cs.Name, State: "waiting", Reason: w.Reason})
			}
		}
		if t := cs.State.Terminated; t != nil && t.ExitCode != 0 {
			s.Containers = append(s.Containers, containerIssue{Name: cs.Name, State: "terminated", Reason: t.Reason})
		}
	}
	if len(s.Containers) == 0 && (s.Phase == string(corev1.PodRunning) || s.Phase == string(corev1.PodSucceeded)) {
		return nil
	}
	return s
}

type podDetailView struct {
	Namespace  string     `json:"namespace"`
	Name       string     `json:"name"`
	Phase      string     `json:"phase"`
	Containers []csDetail `json:"containers"`
}

type csDetail struct {
	Name         string `json:"name"`
	Ready        bool   `json:"ready"`
	RestartCount int32  `json:"restart_count"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	ExitCode     *int32 `json:"exit_code,omitempty"`
	LastReason   string `json:"last_reason,omitempty"`
	LastExitCode *int32 `json:"last_exit_code,omitempty"`
}

func podDetail(p *corev1.Pod) podDetailView {
	v := podDetailView{Namespace: p.Namespace, Name: p.Name, Phase: string(p.Status.Phase)}
	for _, cs := range append(p.Status.ContainerStatuses, p.Status.InitContainerStatuses...) {
		d := csDetail{Name: cs.Name, Ready: cs.Ready, RestartCount: cs.RestartCount}
		switch {
		case cs.State.Running != nil:
			d.State = "running"
		case cs.State.Waiting != nil:
			d.State = "waiting"
			d.Reason = cs.State.Waiting.Reason
		case cs.State.Terminated != nil:
			d.State = "terminated"
			d.Reason = cs.State.Terminated.Reason
			d.ExitCode = &cs.State.Terminated.ExitCode
		}
		if cs.LastTerminationState.Terminated != nil {
			d.LastReason = cs.LastTerminationState.Terminated.Reason
			d.LastExitCode = &cs.LastTerminationState.Terminated.ExitCode
		}
		v.Containers = append(v.Containers, d)
	}
	return v
}

func ownerKind(p *corev1.Pod) string {
	if len(p.OwnerReferences) > 0 {
		return p.OwnerReferences[0].Kind
	}
	return ""
}
func ownerName(p *corev1.Pod) string {
	if len(p.OwnerReferences) > 0 {
		return p.OwnerReferences[0].Name
	}
	return ""
}
func coalesceNS(ns string) string {
	if ns == "" {
		return "all"
	}
	return ns
}
