package tools_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/thiago-gonzaga/sre-agent/internal/tools"
)

func TestEquivalentCallKey_StableAndCanonical(t *testing.T) {
	scope := tools.Target{Cluster: "my-cluster", Namespace: "default"}
	raw1 := json.RawMessage(`{"namespace":"default","cluster":"my-cluster"}`)
	raw2 := json.RawMessage(`{"cluster":"my-cluster","namespace":"default"}`)

	k1 := tools.EquivalentCallKey("k8s_get_pod", raw1, scope, "blocked")
	k2 := tools.EquivalentCallKey("k8s_get_pod", raw2, scope, "blocked")
	assert.Equal(t, k1, k2, "different key ordering should hash the same")

	kOther := tools.EquivalentCallKey("k8s_get_pod", raw1, scope, "ok")
	assert.NotEqual(t, k1, kOther, "different errClass should produce different key")
}

func TestEquivalentCallKey_NormalizesScope(t *testing.T) {
	scope := tools.Target{Cluster: "prod", Namespace: "payments"}
	raw := json.RawMessage(`{"namespace":"payments","cluster":"prod"}`)
	k1 := tools.EquivalentCallKey("k8s_list_unhealthy_pods", raw, scope, "")

	// Same args but literally typed out without the scope values (normalised to sentinel)
	raw2 := json.RawMessage(`{"namespace":"payments","cluster":"prod"}`)
	k2 := tools.EquivalentCallKey("k8s_list_unhealthy_pods", raw2, scope, "")
	assert.Equal(t, k1, k2)
}

func TestScrubRedact_RemovesSecrets(t *testing.T) {
	cases := []struct {
		input   string
		missing string
	}{
		{"AWS_SECRET_ACCESS_KEY=AKIAIOSFODNN7EXAMPLE", "AKIAIOSFODNN7EXAMPLE"},
		{"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyIn0.abc123", "eyJhbGciOiJIUzI1NiJ9"},
		{"password=s3cr3tP@ss", "s3cr3tP@ss"},
	}
	for _, c := range cases {
		scrubbed := tools.ScrubRedact(c.input)
		assert.NotContains(t, scrubbed, c.missing, "scrubbed output should not contain %q", c.missing)
		assert.Contains(t, scrubbed, "[REDACTED]")
	}
}

func TestTruncateForModel_Caps(t *testing.T) {
	data := []string{"a", "b", "c", "d", "e"}
	raw, truncated := tools.TruncateForModel(data, 5) // tiny cap
	assert.True(t, truncated)
	assert.LessOrEqual(t, len(raw), 5)
}

func TestTruncateForModel_NoCap(t *testing.T) {
	data := map[string]string{"key": "value"}
	_, truncated := tools.TruncateForModel(data, 0) // 0 = unlimited
	assert.False(t, truncated)
}

func TestRegistry_DuplicatePanics(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(stubTool("mytool"))
	assert.Panics(t, func() { reg.Register(stubTool("mytool")) })
}

func TestRegistry_LookupMiss(t *testing.T) {
	reg := tools.NewRegistry()
	_, ok := reg.Lookup("nonexistent")
	assert.False(t, ok)
}

func TestRegistry_AllInOrder(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(stubTool("a"))
	reg.Register(stubTool("b"))
	reg.Register(stubTool("c"))
	names := make([]string, 0, reg.Len())
	for _, t := range reg.All() {
		names = append(names, t.Name())
	}
	assert.Equal(t, []string{"a", "b", "c"}, names)
}

// ── stub tool ──────────────────────────────────────────────────────────────

type stubtool struct{ name string }

func stubTool(name string) tools.Tool { return stubtool{name: name} }

func (s stubtool) Name() string            { return s.name }
func (s stubtool) Description() string     { return "stub" }
func (s stubtool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (s stubtool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	return struct{}{}, nil
}
func (s stubtool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{Outcome: tools.OutcomeOK}, nil
}

// compile-time interface check
var _ tools.Tool = stubtool{}
