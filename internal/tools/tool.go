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

package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	prometheusv1 "github.com/prometheus/client_golang/api/prometheus/v1"

	metricsv1beta1 "k8s.io/metrics/pkg/client/clientset/versioned"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
)

// Tool is the interface every mapped tool must implement.
// Validate must return either (parsedArgs, nil) or (nil, *Envelope).
// Returning (nil, nil) is a programming error; the harness surfaces an
// internal error envelope.
type Tool interface {
	Name() string
	Description() string
	Schema() json.RawMessage
	Validate(raw json.RawMessage) (any, *Envelope)
	Execute(ctx context.Context, args any, deps Deps) (Envelope, error)
}

// ToolState holds mutable per-run cached state that must survive across
// sequential tool calls within the same agent run. Pass as a pointer so
// mutations are visible to all tools that share the same Deps.
type ToolState struct {
	// MetricsAvailable caches the metrics-server discovery probe result.
	// Nil means uncached; pointer to false means unavailable for this run.
	MetricsAvailable *bool
}

// Deps is the dependency bundle passed to every tool Execute call.
// Clients are read-only safe to share across goroutines; State is
// written only sequentially by the agent loop.
type Deps struct {
	Kube    kubernetes.Interface
	Metrics metricsv1beta1.Interface
	// Dynamic is used by CRD-based tools (gitops, etc.). May be nil in tests that don't need it.
	Dynamic dynamic.Interface

	// RESTConfig is a copy of the Kubernetes REST config used to build clients
	// (may include transport wrappers), used by tools that need direct REST
	// access (e.g. Helm action package). May be nil in tests.
	RESTConfig *rest.Config

	// AWS is non-nil only for EKS-backed runs.
	AWS *clients.AWSClients

	Target Target
	Limits Limits
	Clock  Clocker
	RunID  string // unique per agent run, for audit/log correlation

	// State is shared mutable per-run cache. May be nil; tools must nil-check
	// before use. The CLI always provides a non-nil pointer; test helpers may omit it.
	State *ToolState

	// Audit emits structured audit events for operational (write) tools.
	// May be nil; callers must nil-check or use audit.Nop{}.
	Audit audit.Emitter

	// Breakers holds dependency-level circuit breakers. May be nil; callers
	// that want breaker protection must nil-check before using.
	Breakers *guard.Breakers

	// Prometheus is the Prometheus v1 HTTP API client. Nil when
	// --enable-prometheus is not set; tools must nil-check before using.
	Prometheus prometheusv1.API

	// Observability — all may be nil; tools must nil-check before using.
	Tracer trace.Tracer
	Meter  metric.Meter
	Logger *slog.Logger
}

// Target holds the resolved cluster/namespace scope for the run.
type Target struct {
	Cluster   string
	Region    string
	Profile   string
	Namespace string
}

// Limits holds per-run output caps.
type Limits struct {
	MaxToolBytes int
	MaxLogBytes  int
	MaxItems     int
}

// Clocker is an interface for time operations, injected for deterministic tests.
type Clocker interface {
	Now() time.Time
}

// RealClocker implements Clocker using the system clock.
type RealClocker struct{}

// Now returns the current system time.
func (RealClocker) Now() time.Time { return time.Now() }

// ParseAuditParams extracts the scrubbed error string, short run hash, trace ID, and span ID.
func (d Deps) ParseAuditParams(ctx context.Context, err error) (errStr, runHash, traceID, spanID string) {
	if err != nil {
		errStr = ScrubRedact(err.Error())
	}
	if d.RunID != "" {
		sum := sha256.Sum256([]byte(d.RunID))
		runHash = fmt.Sprintf("%x", sum[:8])
	}
	sc := trace.SpanFromContext(ctx).SpanContext()
	if sc.IsValid() {
		traceID = sc.TraceID().String()
		spanID = sc.SpanID().String()
	}
	return
}
