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

package integration

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

// podSummary mirrors the JSON shape returned by k8s_list_unhealthy_pods so the
// test can inspect tool output without importing unexported tool types.
type podSummary struct {
	Namespace  string           `json:"namespace"`
	Name       string           `json:"name"`
	Phase      string           `json:"phase"`
	Reason     string           `json:"reason"`
	Containers []containerIssue `json:"containers"`
}

type containerIssue struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Reason string `json:"reason"`
}

// csDetail mirrors the per-container shape returned by k8s_get_pod.
type csDetail struct {
	Name         string `json:"name"`
	State        string `json:"state"`
	Reason       string `json:"reason"`
	LastReason   string `json:"last_reason"`
	RestartCount int32  `json:"restart_count"`
}

type podDetailView struct {
	Namespace  string     `json:"namespace"`
	Name       string     `json:"name"`
	Phase      string     `json:"phase"`
	Containers []csDetail `json:"containers"`
}

// scenarioReadyTimeout bounds how long we wait for a fixture pod to reach its
// expected unhealthy state. Image pulls + crash backoff can take a while.
const scenarioReadyTimeout = 4 * time.Minute

// TestScenarios drives every deploy/scenarios fixture against the live cluster
// and asserts the agent tools observe the expected failure mode. There is one
// sub-test per scenario manifest, satisfying the acceptance criterion that each
// scenario has a corresponding integration test case.
func TestScenarios(t *testing.T) {
	requireEnabled(t)

	cases := []struct {
		name      string
		podPrefix string
		ready     func(podSummary) bool
		verify    func(t *testing.T, pod podSummary)
	}{
		{
			name:      "crashloop",
			podPrefix: "crashloop-app",
			ready:     hasContainerReason("CrashLoopBackOff"),
			verify:    verifyCrashloop,
		},
		{
			name:      "imagepull",
			podPrefix: "imagepull-app",
			ready:     hasAnyContainerReason("ImagePullBackOff", "ErrImagePull", "InvalidImageName"),
			verify:    verifyImagePull,
		},
		{
			name:      "init-fail",
			podPrefix: "init-fail-app",
			ready:     phaseIs("Pending"),
			verify:    verifyGenericEvents,
		},
		{
			name:      "oomkilled",
			podPrefix: "oom-app",
			ready:     isUnhealthy,
			verify:    verifyOOMKilled,
		},
		{
			name:      "pending",
			podPrefix: "pending-app",
			ready:     phaseIs("Pending"),
			verify:    verifyPending,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pod := waitForUnhealthy(t, tc.podPrefix, tc.ready)
			t.Logf("scenario %s observed pod %s/%s phase=%s", tc.name, pod.Namespace, pod.Name, pod.Phase)
			if tc.verify != nil {
				tc.verify(t, pod)
			}
		})
	}
}

// waitForUnhealthy polls k8s_list_unhealthy_pods until a pod whose name starts
// with prefix satisfies ready, or the timeout elapses.
func waitForUnhealthy(t *testing.T, prefix string, ready func(podSummary) bool) podSummary {
	t.Helper()
	deadline := time.Now().Add(scenarioReadyTimeout)
	var last podSummary
	var seen bool
	for time.Now().Before(deadline) {
		for _, p := range listUnhealthy(t) {
			if !strings.HasPrefix(p.Name, prefix) {
				continue
			}
			seen = true
			last = p
			if ready(p) {
				return p
			}
		}
		time.Sleep(5 * time.Second)
	}
	if seen {
		t.Fatalf("pod %s* never reached expected state; last seen phase=%q containers=%+v",
			prefix, last.Phase, last.Containers)
	}
	t.Fatalf("no unhealthy pod with prefix %q appeared within %s", prefix, scenarioReadyTimeout)
	return podSummary{}
}

// listUnhealthy runs k8s_list_unhealthy_pods in the test namespace and decodes
// the result.
func listUnhealthy(t *testing.T) []podSummary {
	t.Helper()
	out := runTool(t, k8stools.ListUnhealthyPodsTool{}, map[string]any{"namespace": testNamespace})
	if out.Outcome != "ok" {
		t.Fatalf("list_unhealthy_pods outcome=%s summary=%s", out.Outcome, out.Summary)
	}
	if len(out.Data) == 0 {
		return nil
	}
	var pods []podSummary
	if err := json.Unmarshal(out.Data, &pods); err != nil {
		t.Fatalf("decode unhealthy pods: %v (data=%s)", err, out.Data)
	}
	return pods
}

// getPodDetail runs k8s_get_pod and decodes the detail view.
func getPodDetail(t *testing.T, name string) podDetailView {
	t.Helper()
	out := runTool(t, k8stools.GetPodTool{}, map[string]any{"namespace": testNamespace, "name": name})
	if out.Outcome != "ok" {
		t.Fatalf("get_pod outcome=%s summary=%s", out.Outcome, out.Summary)
	}
	var d podDetailView
	if err := json.Unmarshal(out.Data, &d); err != nil {
		t.Fatalf("decode pod detail: %v (data=%s)", err, out.Data)
	}
	return d
}

// --- ready predicates ------------------------------------------------------

func isUnhealthy(podSummary) bool { return true }

func phaseIs(phase string) func(podSummary) bool {
	return func(p podSummary) bool { return p.Phase == phase }
}

func hasContainerReason(reason string) func(podSummary) bool {
	return hasAnyContainerReason(reason)
}

func hasAnyContainerReason(reasons ...string) func(podSummary) bool {
	return func(p podSummary) bool {
		for _, c := range p.Containers {
			for _, r := range reasons {
				if c.Reason == r {
					return true
				}
			}
		}
		return false
	}
}

// --- verifiers -------------------------------------------------------------

// verifyCrashloop confirms events and previous-instance logs are retrievable
// and surface the application's failure output.
func verifyCrashloop(t *testing.T, pod podSummary) {
	ev := runTool(t, k8stools.GetPodEventsTool{}, map[string]any{"namespace": pod.Namespace, "pod": pod.Name})
	if ev.Outcome != "ok" {
		t.Fatalf("get_pod_events outcome=%s summary=%s", ev.Outcome, ev.Summary)
	}

	// Previous-instance logs should contain the simulated failure message. Poll
	// briefly because the first crash must complete before previous logs exist.
	deadline := time.Now().Add(2 * time.Minute)
	for {
		logs := runTool(t, k8stools.GetPodLogsTool{}, map[string]any{
			"namespace": pod.Namespace, "pod": pod.Name, "previous": true,
		})
		if logs.Outcome == "ok" && strings.Contains(string(logs.Data), "database connection refused") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("crashloop previous logs never contained expected error; last outcome=%s data=%s",
				logs.Outcome, truncate(string(logs.Data)))
		}
		time.Sleep(5 * time.Second)
	}
}

// verifyImagePull confirms pod events explain the image pull failure.
func verifyImagePull(t *testing.T, pod podSummary) {
	ev := runTool(t, k8stools.GetPodEventsTool{}, map[string]any{"namespace": pod.Namespace, "pod": pod.Name})
	if ev.Outcome != "ok" {
		t.Fatalf("get_pod_events outcome=%s summary=%s", ev.Outcome, ev.Summary)
	}
	data := string(ev.Data)
	if !containsAny(data, "ImagePullBackOff", "ErrImagePull", "pull", "Failed") {
		t.Fatalf("image pull events missing expected reason; data=%s", truncate(data))
	}
}

// verifyOOMKilled polls pod detail until a container reports an OOMKilled
// termination (current or last).
func verifyOOMKilled(t *testing.T, pod podSummary) {
	deadline := time.Now().Add(scenarioReadyTimeout)
	for {
		d := getPodDetail(t, pod.Name)
		for _, c := range d.Containers {
			if c.Reason == "OOMKilled" || c.LastReason == "OOMKilled" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("oom pod never reported OOMKilled; last detail=%+v", d.Containers)
		}
		time.Sleep(5 * time.Second)
	}
}

// verifyPending confirms scheduling-failure events are surfaced for the
// unschedulable pod.
func verifyPending(t *testing.T, pod podSummary) {
	ev := runTool(t, k8stools.GetPodEventsTool{}, map[string]any{"namespace": pod.Namespace, "pod": pod.Name})
	if ev.Outcome != "ok" {
		t.Fatalf("get_pod_events outcome=%s summary=%s", ev.Outcome, ev.Summary)
	}
	if !containsAny(string(ev.Data), "FailedScheduling", "Insufficient", "untolerated") {
		t.Fatalf("pending pod events missing scheduling failure; data=%s", truncate(string(ev.Data)))
	}
}

// verifyGenericEvents asserts events are retrievable for a pod (used by
// scenarios whose primary assertion is the unhealthy state itself).
func verifyGenericEvents(t *testing.T, pod podSummary) {
	ev := runTool(t, k8stools.GetPodEventsTool{}, map[string]any{"namespace": pod.Namespace, "pod": pod.Name})
	if ev.Outcome != "ok" {
		t.Fatalf("get_pod_events outcome=%s summary=%s", ev.Outcome, ev.Summary)
	}
}

// --- small string helpers --------------------------------------------------

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func truncate(s string) string {
	const maxLen = 600
	if len(s) > maxLen {
		return s[:maxLen] + "…"
	}
	return s
}
