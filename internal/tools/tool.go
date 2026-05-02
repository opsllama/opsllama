package tools

import (
	"context"
	"encoding/json"
	"time"

	metricsv1beta1 "k8s.io/metrics/pkg/client/clientset/versioned"

	"k8s.io/client-go/kubernetes"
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

// Deps is the dependency bundle passed to every tool Execute call.
// Clients are read-only safe to share across goroutines.
type Deps struct {
	Kube    kubernetes.Interface
	Metrics metricsv1beta1.Interface
	Target  Target
	Limits  Limits
	Clock   Clock

	// MetricsAvailable is cached after the first discovery probe.
	// Nil means uncached; false means unavailable for this run.
	MetricsAvailable *bool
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

// Clock is an interface for time operations, injected for deterministic tests.
type Clock interface {
	Now() time.Time
}

// RealClock implements Clock using the system clock.
type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now() }
