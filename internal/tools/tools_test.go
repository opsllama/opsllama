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

package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/stretchr/testify/assert" //nolint:depguard
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestEquivalentCallKey_StableAndCanonical(t *testing.T) {
	scope := tools.Target{Cluster: "my-cluster", Namespace: "default"}
	raw1 := json.RawMessage(`{"namespace":"default","cluster":"my-cluster"}`)
	raw2 := json.RawMessage(`{"cluster":"my-cluster","namespace":"default"}`)

	k1 := tools.EquivalentCallKey("k8s_get_pod", raw1, scope, "blocked")
	k2 := tools.EquivalentCallKey("k8s_get_pod", raw2, scope, "blocked")
	require.Equal(t, k1, k2, "different key ordering should hash the same")

	kOther := tools.EquivalentCallKey("k8s_get_pod", raw1, scope, "ok")
	require.NotEqual(t, k1, kOther, "different errClass should produce different key")
}

func TestRealClocker_Now(t *testing.T) {
	var c tools.RealClocker
	before := time.Now()
	got := c.Now()
	after := time.Now()
	require.False(t, got.Before(before))
	require.False(t, got.After(after))
}

func TestEquivalentCallKey_InvalidJSONUsesRawBytes(t *testing.T) {
	scope := tools.Target{}
	raw := json.RawMessage(`not-json`)
	k1 := tools.EquivalentCallKey("tool", raw, scope, "")
	k2 := tools.EquivalentCallKey("tool", json.RawMessage(`other!!!`), scope, "")
	require.NotEqual(t, k1, k2, "distinct invalid payloads must not collapse")
}

func TestEquivalentCallKey_NestedMapsAndArrays(t *testing.T) {
	scope := tools.Target{}
	raw := json.RawMessage(`{"outer":{"inner":[1,2,3]},"list":[{"k":"v"}]}`)
	k1 := tools.EquivalentCallKey("t", raw, scope, "")
	k2 := tools.EquivalentCallKey("t", json.RawMessage(`{"list":[{"k":"v"}],"outer":{"inner":[1,2,3]}}`), scope, "")
	require.Equal(t, k1, k2, "nested structures should canonicalize to the same key")
}

func TestEquivalentCallKey_NormalizesScope(t *testing.T) {
	// Two calls with the same logical args but different concrete scope values
	// should produce the same key because cluster/namespace are replaced with sentinels.
	scope1 := tools.Target{Cluster: "prod", Namespace: "payments"}
	raw1 := json.RawMessage(`{"namespace":"payments","cluster":"prod"}`)
	k1 := tools.EquivalentCallKey("k8s_list_unhealthy_pods", raw1, scope1, "")

	scope2 := tools.Target{Cluster: "staging", Namespace: "default"}
	raw2 := json.RawMessage(`{"namespace":"default","cluster":"staging"}`)
	k2 := tools.EquivalentCallKey("k8s_list_unhealthy_pods", raw2, scope2, "")

	require.Equal(t, k1, k2, "scope-matched args should normalise to the same sentinel key regardless of concrete values")

	// A call whose args do NOT match the scope should hash differently.
	rawOther := json.RawMessage(`{"namespace":"other-ns","cluster":"prod"}`)
	kOther := tools.EquivalentCallKey("k8s_list_unhealthy_pods", rawOther, scope1, "")
	require.NotEqual(t, k1, kOther, "non-scope-matching namespace should produce a different key")
}

func TestScrubRedact_RemovesSecrets(t *testing.T) {
	cases := []struct {
		input   string
		missing string
	}{
		{"AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE", "AKIAIOSFODNN7EXAMPLE"},
		{"AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"},
		{"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyIn0.abc123", "eyJhbGciOiJIUzI1NiJ9"},
		{"password=s3cr3tP@ss", "s3cr3tP@ss"},
	}
	for _, c := range cases {
		scrubbed := tools.ScrubRedact(c.input)
		require.NotContains(t, scrubbed, c.missing, "scrubbed output should not contain %q", c.missing)
		require.Contains(t, scrubbed, "[REDACTED]")
	}
}

func TestTruncateForModel_Caps(t *testing.T) {
	data := []string{"a", "b", "c", "d", "e"}
	raw, truncated := tools.TruncateForModel(data, 5) // tiny cap
	require.True(t, truncated)
	require.LessOrEqual(t, len(raw), 5)
}

func TestTruncateForModel_NoCap(t *testing.T) {
	data := map[string]string{"key": "value"}
	_, truncated := tools.TruncateForModel(data, 0) // 0 = unlimited
	require.False(t, truncated)
}

func TestTruncateForModel_LongString(t *testing.T) {
	// A long plain string should be truncated at a UTF-8 boundary with an ellipsis.
	long := string(make([]byte, 500))
	raw, truncated := tools.TruncateForModel(long, 100)
	require.True(t, truncated)
	require.LessOrEqual(t, len(raw), 100)
	// Result must be valid JSON
	var decoded string
	require.NoError(t, json.Unmarshal(raw, &decoded))
}

func TestTruncateForModel_LongStringMultiByte(t *testing.T) {
	// Multi-byte UTF-8 characters: truncation must not split a rune.
	s := "prefix" + "日本語テスト" + "suffix_long_suffix_long_suffix_long_suffix_long_suffix"
	raw, truncated := tools.TruncateForModel(s, 30)
	require.True(t, truncated)
	require.LessOrEqual(t, len(raw), 30)
	var decoded string
	require.NoError(t, json.Unmarshal(raw, &decoded))
}

func TestTruncateForModel_ArrayTruncation(t *testing.T) {
	items := make([]string, 100)
	for i := range items {
		items[i] = "item"
	}
	raw, truncated := tools.TruncateForModel(items, 50)
	require.True(t, truncated)
	require.LessOrEqual(t, len(raw), 50)
	var decoded []json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &decoded))
}

func TestTruncateForModel_NonMarshalable_FallsBackToNote(t *testing.T) {
	// A struct/map that doesn't fit as string or array returns a truncation note.
	big := map[string]string{"key": "this value is long enough to exceed the tiny limit"}
	raw, truncated := tools.TruncateForModel(big, 40)
	require.True(t, truncated)
	require.LessOrEqual(t, len(raw), 40)
}

func TestTruncateForModel_NoteExceedsLimit_ReturnsNull(t *testing.T) {
	// When even the truncation note doesn't fit, we get JSON null.
	big := map[string]string{"key": "value"}
	raw, truncated := tools.TruncateForModel(big, 1)
	require.True(t, truncated)
	require.Equal(t, `null`, string(raw))
}

func TestTruncateForModel_MinClamp(t *testing.T) {
	// maxBytes < 4 should be clamped to 4 internally; the result must still be
	// valid JSON within the clamped budget.
	data := "hello world this is a longer string"
	raw, truncated := tools.TruncateForModel(data, 2)
	require.True(t, truncated)
	// Budget 2 can only fit "" (2 bytes); ellipsis won't fit.
	require.Equal(t, `""`, string(raw))
}

func TestTruncateForModel_FitsExactly(t *testing.T) {
	data := "ab"
	b, _ := json.Marshal(data)
	raw, truncated := tools.TruncateForModel(data, len(b))
	require.False(t, truncated)
	require.Equal(t, string(b), string(raw))
}

func TestTruncateForModel_Unrepresentable(t *testing.T) {
	raw, truncated := tools.TruncateForModel(make(chan int), 100)
	require.True(t, truncated)
	require.Equal(t, `null`, string(raw))
}

func TestTruncateMarshaled_MarshalErrorFallsBack(t *testing.T) {
	ch := make(chan int)
	data, truncated := tools.TruncateMarshaled(ch, nil, errors.New("marshal failed"), 100)
	require.True(t, truncated)
	require.Equal(t, `null`, string(data))
}

func TestTruncateMarshaled_UsesRawPath(t *testing.T) {
	v := []string{"a", "b", "c"}
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	fromMarshaled, truncM := tools.TruncateMarshaled(v, raw, err, 0)
	fromAny, truncA := tools.TruncateForModel(v, 0)
	require.Equal(t, truncA, truncM)
	require.Equal(t, string(fromAny), string(fromMarshaled))
}

func TestTruncateRawForModel_EmptyRaw(t *testing.T) {
	for _, raw := range [][]byte{nil, {}} {
		out, truncated := tools.TruncateRawForModel(raw, 0)
		require.False(t, truncated)
		require.Equal(t, `null`, string(out))
	}
}

func TestTruncateRawForModel_InvalidJSONArray(t *testing.T) {
	invalid := json.RawMessage(`[not-valid-json-with-enough-bytes-to-exceed-the-limit]`)
	raw, truncated := tools.TruncateRawForModel(invalid, 20)
	require.True(t, truncated)
	require.LessOrEqual(t, len(raw), 20)
}

func TestTruncateRawForModel_MatchesTruncateForModel(t *testing.T) {
	cases := []struct {
		name     string
		data     any
		maxBytes int
	}{
		{"array", []string{"a", "b", "c", "d", "e"}, 5},
		{"long string", string(make([]byte, 500)), 100},
		{"multi-byte string", "prefix" + "日本語テスト" + "suffix_long_suffix_long_suffix_long_suffix_long_suffix", 30},
		{"object", map[string]string{"key": "this value is long enough to exceed the tiny limit"}, 40},
		{"unlimited", map[string]string{"key": "value"}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := json.Marshal(tc.data)
			require.NoError(t, err)
			fromAny, truncAny := tools.TruncateForModel(tc.data, tc.maxBytes)
			fromRaw, truncRaw := tools.TruncateRawForModel(b, tc.maxBytes)
			require.Equal(t, truncAny, truncRaw)
			require.Equal(t, string(fromAny), string(fromRaw))
		})
	}
}

func TestRegistry_DuplicatePanics(t *testing.T) {
	reg := tools.NewRegistry()
	reg.Register(stubTool("mytool"))
	assert.Panics(t, func() { reg.Register(stubTool("mytool")) })
}

func TestRegistry_LookupMiss(t *testing.T) {
	reg := tools.NewRegistry()
	_, ok := reg.Lookup("nonexistent")
	require.False(t, ok)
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
	require.Equal(t, []string{"a", "b", "c"}, names)
}

// ── stub tool ──────────────────────────────────────────────────────────────

type stubtool struct{ name string }

func stubTool(name string) tools.Tool { return stubtool{name: name} }

func (s stubtool) Name() string            { return s.name }
func (s stubtool) Description() string     { return "stub" }
func (s stubtool) Schema() json.RawMessage { return json.RawMessage(`{}`) }
func (s stubtool) Validate(_ json.RawMessage) (any, *tools.Envelope) {
	return struct{}{}, nil
}

func (s stubtool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{Outcome: tools.OutcomeOK}, nil
}

// compile-time interface check.
var _ tools.Tool = stubtool{}

// ── ForCluster ────────────────────────────────────────────────────────────────

// makeAllClusters returns a two-entry AllClusters map backed by distinct fake
// k8s clients so tests can tell them apart.
func makeAllClusters() (map[string]*clients.KubeClients, *clients.KubeClients, *clients.KubeClients) {
	primary := &clients.KubeClients{Kube: k8sfake.NewSimpleClientset()}
	secondary := &clients.KubeClients{Kube: k8sfake.NewSimpleClientset()}
	all := map[string]*clients.KubeClients{
		"prod":    primary,
		"staging": secondary,
	}
	return all, primary, secondary
}

func TestForCluster_Noop_EmptyName(t *testing.T) {
	all, primary, _ := makeAllClusters()
	deps := tools.Deps{
		Kube:        primary.Kube,
		AllClusters: all,
		Target:      tools.Target{Cluster: "prod", Clusters: []string{"prod", "staging"}},
	}
	got, env := deps.ForCluster("")
	require.Nil(t, env)
	require.Equal(t, deps.Kube, got.Kube, "empty name should return original deps unchanged")
}

func TestForCluster_Noop_NilAllClusters(t *testing.T) {
	kube := k8sfake.NewSimpleClientset()
	deps := tools.Deps{
		Kube:        kube,
		AllClusters: nil,
		Target:      tools.Target{Cluster: "prod"},
	}
	got, env := deps.ForCluster("staging")
	require.Nil(t, env)
	require.Equal(t, kube, got.Kube, "nil AllClusters should be a no-op")
}

func TestForCluster_Noop_AlreadyPrimary(t *testing.T) {
	all, primary, _ := makeAllClusters()
	deps := tools.Deps{
		Kube:        primary.Kube,
		AllClusters: all,
		Target:      tools.Target{Cluster: "prod", Clusters: []string{"prod", "staging"}},
	}
	got, env := deps.ForCluster("prod")
	require.Nil(t, env)
	require.Equal(t, primary.Kube, got.Kube, "targeting current cluster should be a no-op")
}

func TestForCluster_Unknown(t *testing.T) {
	all, primary, _ := makeAllClusters()
	deps := tools.Deps{
		Kube:        primary.Kube,
		AllClusters: all,
		Target:      tools.Target{Cluster: "prod", Clusters: []string{"prod", "staging"}},
	}
	_, env := deps.ForCluster("nonexistent")
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "nonexistent")
}

func TestForCluster_Swaps(t *testing.T) {
	all, primary, secondary := makeAllClusters()
	deps := tools.Deps{
		Kube:        primary.Kube,
		AllClusters: all,
		Target:      tools.Target{Cluster: "prod", Clusters: []string{"prod", "staging"}},
	}
	got, env := deps.ForCluster("staging")
	require.Nil(t, env)
	require.Equal(t, secondary.Kube, got.Kube, "swapped Kube should match staging client")
	require.Equal(t, "staging", got.Target.Cluster, "Target.Cluster should be updated")
	// Original deps must be unmodified.
	require.Equal(t, primary.Kube, deps.Kube, "original Kube must not change")
	require.Equal(t, "prod", deps.Target.Cluster, "original Target.Cluster must not change")
}

func TestForCluster_Unknown_EmptyClusters(t *testing.T) {
	// AllClusters populated, cluster not found, Target.Clusters is nil →
	// known fallback should be "(none)" rather than a comma-joined list.
	kube := k8sfake.NewSimpleClientset()
	all := map[string]*clients.KubeClients{
		"prod": {Kube: kube},
	}
	deps := tools.Deps{
		Kube:        kube,
		AllClusters: all,
		Target:      tools.Target{Cluster: "prod", Clusters: nil},
	}
	_, env := deps.ForCluster("nonexistent")
	require.NotNil(t, env)
	require.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	require.Contains(t, env.Summary, "(none)")
}

func TestForCluster_SeparatesState(t *testing.T) {
	all, primary, _ := makeAllClusters()
	shared := &tools.ToolState{}
	deps := tools.Deps{
		Kube:        primary.Kube,
		AllClusters: all,
		Target:      tools.Target{Cluster: "prod", Clusters: []string{"prod", "staging"}},
		State:       shared,
	}
	got, env := deps.ForCluster("staging")
	require.Nil(t, env)
	require.NotNil(t, got.State, "ForCluster must allocate a fresh ToolState")
	require.NotSame(t, shared, got.State, "ForCluster must not share State with the original")
}

func TestToolState_NilReceiver(t *testing.T) {
	var s *tools.ToolState
	avail, ok := s.CachedMetricsAvailable()
	require.False(t, avail)
	require.False(t, ok)
	s.SetMetricsAvailable(true)
}

func TestToolState_CacheRoundTrip(t *testing.T) {
	s := &tools.ToolState{}
	_, ok := s.CachedMetricsAvailable()
	require.False(t, ok)

	s.SetMetricsAvailable(true)
	avail, ok := s.CachedMetricsAvailable()
	require.True(t, ok)
	require.True(t, avail)

	s.SetMetricsAvailable(false)
	avail, ok = s.CachedMetricsAvailable()
	require.True(t, ok)
	require.False(t, avail)
}

func TestToolState_ConcurrentAccess(t *testing.T) {
	s := &tools.ToolState{}
	done := make(chan struct{})
	go func() {
		for range 50 {
			s.SetMetricsAvailable(true)
		}
		close(done)
	}()
	for range 50 {
		_, _ = s.CachedMetricsAvailable()
	}
	<-done
}

func TestDeps_ParseAuditParams(t *testing.T) {
	ctx := context.Background()
	deps := tools.Deps{
		RunID: "test-run-id",
	}

	err := errors.New("some secret password=123")
	errStr, runHash, traceID, spanID := deps.ParseAuditParams(ctx, err)
	require.Contains(t, errStr, "password=[REDACTED]")
	require.NotEmpty(t, runHash)
	require.Empty(t, traceID)
	require.Empty(t, spanID)

	traceIDHex := "4bf92f3577b34da6a3ce929d0e0e4736"
	spanIDHex := "00f067aa0ba902b7"
	tID, _ := trace.TraceIDFromHex(traceIDHex)
	sID, _ := trace.SpanIDFromHex(spanIDHex)
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: tID,
		SpanID:  sID,
	})
	ctxWithSpan := trace.ContextWithSpanContext(ctx, sc)
	_, _, gotTraceID, gotSpanID := deps.ParseAuditParams(ctxWithSpan, nil)
	require.Equal(t, traceIDHex, gotTraceID)
	require.Equal(t, spanIDHex, gotSpanID)
}
