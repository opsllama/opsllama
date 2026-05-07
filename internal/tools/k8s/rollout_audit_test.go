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

package k8s_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	metricsfake "k8s.io/metrics/pkg/client/clientset/versioned/fake"

	"github.com/devops-thiago/opsllama/internal/testutil"
	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

func buildDepsWithAudit(auditSink *testutil.CaptureAudit) tools.Deps {
	logger, _ := testutil.NewCaptureLogger()
	return tools.Deps{
		Kube:    k8sfake.NewSimpleClientset(),
		Metrics: metricsfake.NewSimpleClientset(),
		Target:  tools.Target{Cluster: "test-cluster", Namespace: "default"},
		Limits:  tools.Limits{MaxToolBytes: 64 * 1024, MaxLogBytes: 64 * 1024, MaxItems: 50},
		Clock:   tools.RealClock{},
		State:   &tools.ToolState{},
		Audit:   auditSink,
		RunID:   "run-abc123",
		Logger:  logger,
	}
}

// TestRolloutRestart_AuditEmitted verifies that a rollout restart always emits
// an audit event, regardless of whether the Deployment exists. The fake client
// has no seeded Deployment, so the Patch call returns NotFound; the test
// asserts that an audit event is emitted and carries the expected non-ok outcome.
func TestRolloutRestart_AuditEmitted(t *testing.T) {
	auditSink := &testutil.CaptureAudit{}
	deps := buildDepsWithAudit(auditSink)

	tool := k8stools.RolloutRestartTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	// The fake client has no "api" Deployment, so the outcome is not_found.
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome, "expected not_found for missing deployment")

	// Audit event must have been emitted regardless of outcome.
	require.Len(t, auditSink.Events, 1, "rollout restart should emit one audit event")
	ev := auditSink.Events[0]
	assert.Equal(t, "k8s_rollout_restart", ev.Action)
	assert.Equal(t, "test-cluster", ev.Cluster)
	assert.Equal(t, "default", ev.Namespace)
	assert.Equal(t, "Deployment", ev.Kind)
	assert.Equal(t, "api", ev.Name)
	assert.NotEmpty(t, ev.PromptHash, "prompt hash should be derived from run_id")
	assert.Equal(t, "run-abc123", ev.RunID, "run_id should be propagated to audit event")
	// No active OTel span in background context — trace/span IDs stay empty.
	assert.Empty(t, ev.TraceID)
	assert.Empty(t, ev.SpanID)
}

// TestRolloutRestart_AuditEmitted_WithSpan verifies that when an active OTel span
// is present in the context, its trace_id and span_id are captured in the audit event.
func TestRolloutRestart_AuditEmitted_WithSpan(t *testing.T) {
	auditSink := &testutil.CaptureAudit{}
	deps := buildDepsWithAudit(auditSink)

	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()
	ctx, span := tp.Tracer("test").Start(context.Background(), "test-op")
	defer span.End()

	tool := k8stools.RolloutRestartTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api"}`))
	require.Nil(t, failEnv)

	_, err := tool.Execute(ctx, args, deps)
	require.NoError(t, err)

	require.Len(t, auditSink.Events, 1)
	ev := auditSink.Events[0]
	assert.NotEmpty(t, ev.TraceID, "trace_id should be set when an active span exists")
	assert.NotEmpty(t, ev.SpanID, "span_id should be set when an active span exists")
	assert.Equal(t, "run-abc123", ev.RunID)
}

// TestRolloutRestart_NoAuditWithNilEmitter verifies the tool does not panic
// when deps.Audit is nil.
func TestRolloutRestart_NoAuditWithNilEmitter(t *testing.T) {
	deps := buildDepsWithAudit(nil)
	deps.Audit = nil

	tool := k8stools.RolloutRestartTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"x"}`))
	_, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err) // must not panic
}

// TestMetricsAvailability_CachedInState verifies that a probe result is stored
// in deps.State and returned without re-probing on subsequent calls.
func TestMetricsAvailability_CachedInState(t *testing.T) {
	logger, _ := testutil.NewCaptureLogger()
	state := &tools.ToolState{}
	deps := tools.Deps{
		Kube:    k8sfake.NewSimpleClientset(),
		Metrics: metricsfake.NewSimpleClientset(),
		State:   state,
		Limits:  tools.Limits{MaxToolBytes: 64 * 1024},
		Clock:   tools.RealClock{},
		Logger:  logger,
	}

	tool := k8stools.TopNodesTool{}
	// Execute twice — both calls share the same State.
	_, err1 := tool.Execute(context.Background(), struct{}{}, deps)
	_, err2 := tool.Execute(context.Background(), struct{}{}, deps)
	require.NoError(t, err1)
	require.NoError(t, err2)

	// The fake metrics client returns an empty list with no error, so the probe
	// succeeds and MetricsAvailable is cached as true.
	require.NotNil(t, state.MetricsAvailable, "MetricsAvailable should be cached in State after first call")
	assert.True(t, *state.MetricsAvailable, "fake metrics client should probe as available")
}
