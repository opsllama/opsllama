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

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/testfakes"
	"github.com/devops-thiago/opsllama/internal/tools"
	k8stools "github.com/devops-thiago/opsllama/internal/tools/k8s"
)

func buildDepsWithAudit(auditSink *testfakes.CaptureAudit) tools.Deps {
	return makeTestDeps(nil, auditSink, "run-abc123")
}

func TestRolloutRestart_AuditEmitted(t *testing.T) {
	auditSink := &testfakes.CaptureAudit{}
	deps := buildDepsWithAudit(auditSink)

	tool := k8stools.RolloutRestartTool{}
	args, failEnv := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"api"}`))
	require.Nil(t, failEnv)

	env, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err)
	assert.Equal(t, tools.OutcomeNotFound, env.Outcome, "expected not_found for missing deployment")

	assertAuditEvent(t, auditSink, audit.Event{
		Action:    "k8s_rollout_restart",
		Cluster:   "test-cluster",
		Namespace: "default",
		Kind:      "Deployment",
		Name:      "api",
		RunID:     "run-abc123",
	})
	ev := auditSink.Events[0]
	assert.Empty(t, ev.TraceID)
	assert.Empty(t, ev.SpanID)
}

func TestRolloutRestart_AuditEmitted_WithSpan(t *testing.T) {
	auditSink := &testfakes.CaptureAudit{}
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

func TestRolloutRestart_NoAuditWithNilEmitter(t *testing.T) {
	deps := buildDepsWithAudit(nil)
	deps.Audit = nil

	tool := k8stools.RolloutRestartTool{}
	args, _ := tool.Validate(json.RawMessage(`{"namespace":"default","kind":"Deployment","name":"x"}`))
	_, err := tool.Execute(context.Background(), args, deps)
	require.NoError(t, err) // must not panic
}

func TestMetricsAvailability_CachedInState(t *testing.T) {
	logger, _ := testfakes.NewCaptureLogger()
	state := &tools.ToolState{}
	deps := tools.Deps{
		Kube:    k8sfake.NewSimpleClientset(),
		Metrics: metricsfake.NewSimpleClientset(),
		State:   state,
		Limits:  tools.Limits{MaxToolBytes: 64 * 1024},
		Clock:   tools.RealClocker{},
		Logger:  logger,
	}

	tool := k8stools.TopNodesTool{}
	_, err1 := tool.Execute(context.Background(), k8stools.TopNodesArgs{}, deps)
	_, err2 := tool.Execute(context.Background(), k8stools.TopNodesArgs{}, deps)
	require.NoError(t, err1)
	require.NoError(t, err2)

	avail, ok := state.CachedMetricsAvailable()
	require.True(t, ok, "MetricsAvailable should be cached in State after first call")
	assert.True(t, avail, "fake metrics client should probe as available")
}
