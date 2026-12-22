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
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	prometheusv1 "github.com/prometheus/client_golang/api/prometheus/v1"

	metricsv1beta1 "k8s.io/metrics/pkg/client/clientset/versioned"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/opsllama/opsllama/internal/audit"
	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/guard"
)

// MaxOutputHinter is optionally implemented by tools that declare an output hint.
// Return a positive byte upper bound on len(json.Marshal(Envelope{...})) for a fixed
// limit, or an OutputHintCategory* constant for category-based tools whose bound
// depends on runtime deps.Limits. EffectiveMaxOutputHint resolves the safe upper
// bound used for pre-execution budget checks.
type MaxOutputHinter interface {
	MaxOutputHint() int
}

const (
	envelopeOverheadBytes    = 4096
	defaultMaxLogBytes       = 256 * 1024
	truncateForModelMinBytes = 4 // TruncateForModel clamps 0 < maxBytes < 4 to 4
)

// Output-hint categories are negative so they cannot collide with concrete byte bounds.
const (
	// OutputHintCategoryLog marks tools capped by MaxLogBytes (log fetchers).
	OutputHintCategoryLog = -1
	// OutputHintCategoryTruncated marks tools that TruncateForModel at MaxToolBytes.
	OutputHintCategoryTruncated = -2
)

func effectiveMaxLogBytes(maxLogBytes int) int {
	if maxLogBytes <= 0 {
		return defaultMaxLogBytes
	}
	return maxLogBytes
}

// logOutputHintBytes returns the admission-control bound for log-fetching tools:
// the raw byte cap the tool itself enforces, plus envelope overhead.
//
// It deliberately does NOT compound the theoretical worst-case expansions of
// scrubbing (sanitize.MaxExpandedLen, ~2.29x when every 7 bytes is a redactable
// secret) and JSON string escaping (sanitize.MaxJSONStringMarshaledLen, 6x when
// every byte is a control character). Each is a valid bound in isolation, they
// cannot co-occur on the same byte, and their product is ~13.7x the raw cap.
// Because the default MaxLogBytes (256 KiB) is already half of the default
// MaxToolBytes (512 KiB), a worst-case-derived hint exceeds the entire budget,
// TryReserveToolBytes can never satisfy it, and the tool becomes permanently
// unreachable — see #461, where container logs were skipped on every call of a
// CrashLoopBackOff diagnosis while the actual logs were 73 bytes.
//
// An unsatisfiable hint buys no safety: this value gates admission only, and the
// real cap is enforced after execution by Budget.AddToolBytes, which forces a
// StatusBudgetExhausted report if the marshaled envelope overruns. Sizing the
// hint to what the tool actually caps keeps admission meaningful while leaving
// that backstop in charge of genuine overflow.
func logOutputHintBytes(maxLogBytes int) int {
	return safeAdd(effectiveMaxLogBytes(maxLogBytes), envelopeOverheadBytes)
}

func safeAdd(a, b int) int {
	if a > math.MaxInt-b {
		return math.MaxInt
	}
	return a + b
}

func effectiveTruncateBytes(maxToolBytes int) int {
	if maxToolBytes <= 0 {
		return 0
	}
	if maxToolBytes < truncateForModelMinBytes {
		return truncateForModelMinBytes
	}
	return maxToolBytes
}

func truncateOutputHintBytes(maxToolBytes int) int {
	b := effectiveTruncateBytes(maxToolBytes)
	if b == 0 {
		return 0
	}
	return safeAdd(b, envelopeOverheadBytes)
}

// MaxOutputHint returns the static declared upper bound for t, or 0 when unset.
func MaxOutputHint(t Tool) int {
	if h, ok := t.(MaxOutputHinter); ok {
		return h.MaxOutputHint()
	}
	return 0
}

// EffectiveMaxOutputHint returns the safe upper bound on marshaled Envelope size
// for t. Category markers resolve against runtime deps.Limits; fixed numeric hints
// are returned unchanged. Returns 0 when the tool does not declare a hint or no
// safe bound exists (e.g. truncated category with MaxToolBytes unset).
func EffectiveMaxOutputHint(t Tool, deps Deps) int {
	hint := MaxOutputHint(t)
	if hint == 0 {
		return 0
	}
	switch hint {
	case OutputHintCategoryLog:
		hint = logOutputHintBytes(deps.Limits.MaxLogBytes)
	case OutputHintCategoryTruncated:
		if hint = truncateOutputHintBytes(deps.Limits.MaxToolBytes); hint == 0 {
			return 0
		}
	default:
		if hint < 0 {
			return 0
		}
	}
	return hint
}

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

// MetricTurnCoalescer holds turn-scoped CloudWatch metric coalescing state.
// The concrete type lives in internal/tools/cloudwatch; the agent loop sets it
// on Deps.State at the start of each tool batch.
type MetricTurnCoalescer interface {
	IsMetricTurnCoalescer()
}

// ToolState holds mutable per-run cached state shared across tool calls in a
// run. Pass as a pointer so mutations are visible to all tools that share the
// same Deps. metricsAvailable is accessed only through its methods (mutex-
// protected). MetricTurn is written once by the agent loop before parallel tool
// execution and read-only during tool Execute.
type ToolState struct {
	mu               sync.Mutex
	metricsAvailable *bool

	// MetricTurn coalesces CloudWatch GetMetricData reads across tool calls in
	// one agent turn. Set before parallel execution; read-only during tool Execute.
	MetricTurn MetricTurnCoalescer
}

// CachedMetricsAvailable returns the cached metrics-server probe result and
// whether a value has been stored. ok is false when uncached.
func (s *ToolState) CachedMetricsAvailable() (available bool, ok bool) {
	if s == nil {
		return false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.metricsAvailable == nil {
		return false, false
	}
	return *s.metricsAvailable, true
}

// SetMetricsAvailable records the metrics-server probe result for this run.
func (s *ToolState) SetMetricsAvailable(v bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.metricsAvailable = &v
}

// Deps is the dependency bundle passed to every tool Execute call.
// Clients are read-only safe to share across goroutines; State methods are
// safe under parallel tool execution within a batch.
type Deps struct {
	Kube    kubernetes.Interface
	Metrics metricsv1beta1.Interface
	// Dynamic is used by CRD-based tools (gitops, etc.). May be nil in tests that don't need it.
	Dynamic dynamic.Interface

	// RESTConfig is a copy of the Kubernetes REST config used to build clients
	// (may include transport wrappers), used by tools that need direct REST
	// access (e.g. Helm action package). May be nil in tests.
	RESTConfig *rest.Config

	// AWS is non-nil when an EKS cluster or AWS provider tool flag is configured.
	AWS *clients.AWSClients

	// AllClusters holds KubeClients indexed by cluster name for multi-cluster runs.
	// Keys are EKS cluster names; for kubeconfig runs the single entry has key "".
	// Nil when not provided (unit tests that don't exercise multi-cluster routing).
	AllClusters map[string]*clients.KubeClients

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

	// Datadog URL and headers. Headers are nil when the tool is not configured/enabled.
	// DatadogURL may contain a default endpoint even when disabled.
	DatadogURL     string
	DatadogHeaders map[string]string

	// NewRelic URL and headers. Headers are nil when the tool is not configured/enabled.
	// NewRelicURL may contain a default endpoint even when disabled.
	NewRelicURL     string
	NewRelicHeaders map[string]string

	// Jobs is the optional async job store. Nil when async is disabled.
	// Tools that support async mode check for nil and fall back to sync behaviour.
	Jobs AsyncJobStore

	// Observability — all may be nil; tools must nil-check before using.
	Tracer trace.Tracer
	Meter  metric.Meter
	Logger *slog.Logger
}

// Target holds the resolved cluster/namespace scope for the run.
type Target struct {
	Cluster   string   // primary (or only) cluster name; "" for kubeconfig runs
	Clusters  []string // all registered cluster names in declaration order
	Region    string
	Profile   string
	Namespace string
	// WriteNamespaces is the resolved allow-list for gated write tools (union of
	// --namespace and --write-namespaces). Empty means writes are refused.
	WriteNamespaces []string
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

var _ Clocker = RealClocker{}

// Now returns the current system time.
func (RealClocker) Now() time.Time { return time.Now() }

// AsyncJobSnapshot is a point-in-time view of a running or completed async job.
type AsyncJobSnapshot struct {
	ID            string
	State         string // "running", "done", "failed"
	Result        *Envelope
	Error         string
	NextPollAfter time.Time
}

// AsyncJobStore manages async background jobs. Implemented by internal/jobs.
// Nil on Deps means async operations are not enabled.
type AsyncJobStore interface {
	// Submit starts fn in a background goroutine and returns immediately.
	// interval is the suggested polling interval; nextPollAfter is time.Now()+interval.
	Submit(ctx context.Context, fn func(context.Context) (Envelope, error), interval time.Duration) (id string, nextPollAfter time.Time, err error)
	// Poll returns the current snapshot for id. ok is false when id is unknown or expired.
	Poll(id string) (AsyncJobSnapshot, bool)
	// Close cancels all running jobs and waits for goroutines to exit.
	Close()
}

// ForCluster returns a shallow copy of deps with Kube/Metrics/Dynamic/RESTConfig swapped
// to the clients registered for the named cluster. It also resets State so each cluster-
// scoped copy has its own cache (prevents MetricsAvailable from being shared across clusters).
//
// Noop cases (returns d unchanged, nil envelope):
//   - name is "" (primary cluster / kubeconfig sentinel)
//   - AllClusters is nil (unit-test path that doesn't populate the map)
//   - name equals the current Target.Cluster (already on the right cluster)
//
// Returns an error envelope if name is non-empty but not present in AllClusters.
func (d Deps) ForCluster(name string) (Deps, *Envelope) {
	if name == "" || d.AllClusters == nil || name == d.Target.Cluster {
		return d, nil
	}
	kc, ok := d.AllClusters[name]
	if !ok {
		known := strings.Join(d.Target.Clusters, ", ")
		if known == "" {
			known = "(none)"
		}
		return d, &Envelope{
			Outcome: OutcomeInvalidArgs,
			Summary: fmt.Sprintf("unknown cluster %q; registered clusters: %s", name, known),
		}
	}
	next := d
	next.Kube = kc.Kube
	next.Metrics = kc.Metrics
	next.Dynamic = kc.Dynamic
	next.RESTConfig = kc.RESTConfig
	next.Target.Cluster = name
	next.State = &ToolState{}
	return next, nil
}

// ParseAuditParams extracts the scrubbed error string, short run hash, trace ID, and span ID.
func (d Deps) ParseAuditParams(ctx context.Context, err error) (errStr, runHash, traceID, spanID string) {
	if err != nil {
		errStr = ScrubRedact(err.Error())
	}
	if d.RunID != "" {
		sum := sha256.Sum256([]byte(d.RunID))
		runHash = hex.EncodeToString(sum[:8])
	}
	sc := trace.SpanFromContext(ctx).SpanContext()
	if sc.IsValid() {
		traceID = sc.TraceID().String()
		spanID = sc.SpanID().String()
	}
	return
}
