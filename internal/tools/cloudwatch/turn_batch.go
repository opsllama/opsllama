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

package cloudwatch

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// NamespacedMetricSpec identifies one metric series with its CloudWatch namespace.
// Used by FetchMetricsBulk to batch queries across namespaces in one GetMetricData call.
type NamespacedMetricSpec struct {
	Namespace string
	MetricSpec
}

// TurnMetricRequest describes one tool's metric read against a turn-coalesced batch.
type TurnMetricRequest struct {
	GroupKey  string
	Namespace string
	Specs     []MetricSpec
	Start     time.Time
	End       time.Time
}

// BatchContribution is one tool's share of a coalesced turn batch.
type BatchContribution struct {
	GroupKey  string
	Namespace string
	Specs     []MetricSpec
	Start     time.Time
	End       time.Time
}

// BatchPlanner extracts coalescing metadata from validated tool arguments.
// It returns ok=false when the args cannot contribute to a batch (e.g. invalid window).
type BatchPlanner func(ctx context.Context, deps tools.Deps, args any) (BatchContribution, bool)

// ToolCallInput is a single tool invocation the agent plans to run in one turn.
type ToolCallInput struct {
	Name    string
	RawArgs json.RawMessage
}

// turnBatchGroup holds merged specs and fetch results for one coalesce key.
type turnBatchGroup struct {
	start    time.Time
	end      time.Time
	allSpecs []NamespacedMetricSpec
	flat     []MetricSpec
	specByID map[string]NamespacedMetricSpec
	series   []MetricSeries
	total    int
	fetchEnv *tools.Envelope
	fetchErr error
}

// MetricTurnBatch coalesces CloudWatch metric reads across tool calls in one agent turn.
type MetricTurnBatch struct {
	groups map[string]*turnBatchGroup
	active bool
	anchor time.Time
}

// IsMetricTurnCoalescer marks MetricTurnBatch as a tools.MetricTurnCoalescer.
func (*MetricTurnBatch) IsMetricTurnCoalescer() {}

var batchPlanners = map[string]BatchPlanner{}

// RegisterBatchPlanner registers a planner for toolName. Panics on duplicate registration.
func RegisterBatchPlanner(toolName string, planner BatchPlanner) {
	if _, exists := batchPlanners[toolName]; exists {
		panic("cloudwatch: duplicate batch planner for " + toolName)
	}
	batchPlanners[toolName] = planner
}

// BeginTurnBatch initializes turn-scoped metric coalescing on deps.State.
func BeginTurnBatch(deps tools.Deps) {
	if deps.State == nil {
		return
	}
	anchor := time.Now().UTC()
	if deps.Clock != nil {
		anchor = deps.Clock.Now().UTC()
	}
	deps.State.MetricTurn = &MetricTurnBatch{
		groups: make(map[string]*turnBatchGroup),
		active: true,
		anchor: anchor,
	}
}

// PrefetchTurnMetrics plans and fetches all coalescable metric reads for calls.
// Non-metric tools and tools whose planner returns ok=false are skipped.
func PrefetchTurnMetrics(ctx context.Context, deps tools.Deps, reg *tools.Registry, calls []ToolCallInput) {
	batch := turnBatch(deps)
	if batch == nil || !batch.active || reg == nil {
		return
	}

	for _, call := range calls {
		planner, ok := batchPlanners[call.Name]
		if !ok {
			continue
		}
		tool, ok := reg.Lookup(call.Name)
		if !ok {
			continue
		}
		parsed, failEnv := tool.Validate(call.RawArgs)
		if failEnv != nil || parsed == nil {
			continue
		}
		contrib, ok := planner(ctx, deps, parsed)
		if !ok {
			continue
		}
		mergeContribution(batch, contrib)
	}

	for _, group := range batch.groups {
		fetchTurnGroup(ctx, deps, group)
	}
}

// FetchForTurn returns metrics for req, using a prefetched turn batch when available.
// When no turn batch is active it falls back to FetchMetrics for this tool alone.
func FetchForTurn(ctx context.Context, deps tools.Deps, req TurnMetricRequest) (series []MetricSeries, total int, env *tools.Envelope, err error) {
	batch := turnBatch(deps)
	if batch == nil || !batch.active {
		return FetchMetrics(ctx, deps, req.Namespace, req.Specs, req.Start, req.End)
	}

	group, ok := batch.groups[req.GroupKey]
	if !ok {
		return FetchMetrics(ctx, deps, req.Namespace, req.Specs, req.Start, req.End)
	}
	if group.fetchEnv != nil {
		return nil, 0, group.fetchEnv, nil
	}
	if group.fetchErr != nil {
		return nil, 0, nil, group.fetchErr
	}

	byID := make(map[string]MetricSeries, len(group.series))
	for _, s := range group.series {
		byID[s.ID] = s
	}
	series = make([]MetricSeries, 0, len(req.Specs))
	for _, spec := range req.Specs {
		if s, ok := byID[spec.ID]; ok {
			series = append(series, s)
			total += len(s.Points)
			continue
		}
		// Match mapSeries: always emit one series per spec even when CloudWatch
		// omits a result entry for that query id.
		series = append(series, MetricSeries{
			ID:         spec.ID,
			MetricName: spec.MetricName,
		})
	}
	return series, total, nil, nil
}

// TurnBatchActive reports whether turn-scoped metric coalescing is active on deps.
func TurnBatchActive(deps tools.Deps) bool {
	b := turnBatch(deps)
	return b != nil && b.active
}

func turnBatch(deps tools.Deps) *MetricTurnBatch {
	if deps.State == nil || deps.State.MetricTurn == nil {
		return nil
	}
	b, ok := deps.State.MetricTurn.(*MetricTurnBatch)
	if !ok {
		return nil
	}
	return b
}

func mergeContribution(batch *MetricTurnBatch, c BatchContribution) {
	if c.GroupKey == "" || len(c.Specs) == 0 {
		return
	}
	group, ok := batch.groups[c.GroupKey]
	if !ok {
		group = &turnBatchGroup{start: c.Start, end: c.End}
		batch.groups[c.GroupKey] = group
	} else if !group.start.Equal(c.Start) || !group.end.Equal(c.End) {
		group.fetchEnv = &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "conflicting time windows for batched metric request with the same group key",
		}
		return
	}
	if group.fetchEnv != nil {
		return
	}
	for _, s := range c.Specs {
		nsSpec := NamespacedMetricSpec{Namespace: c.Namespace, MetricSpec: s}
		if group.specByID == nil {
			group.specByID = make(map[string]NamespacedMetricSpec)
		}
		if existing, dup := group.specByID[s.ID]; dup {
			if !namespacedSpecEqual(existing, nsSpec) {
				group.fetchEnv = &tools.Envelope{
					Outcome: tools.OutcomeInvalidArgs,
					Summary: fmt.Sprintf("duplicate CloudWatch query id %q with conflicting metric definitions in batched turn request", s.ID),
				}
				return
			}
			continue
		}
		group.specByID[s.ID] = nsSpec
		group.allSpecs = append(group.allSpecs, nsSpec)
		group.flat = append(group.flat, s)
	}
}

func namespacedSpecEqual(a, b NamespacedMetricSpec) bool {
	if a.Namespace != b.Namespace || a.ID != b.ID || a.MetricName != b.MetricName ||
		a.Stat != b.Stat || a.Period != b.Period || len(a.Dimensions) != len(b.Dimensions) {
		return false
	}
	for i := range a.Dimensions {
		if a.Dimensions[i].Name != b.Dimensions[i].Name || a.Dimensions[i].Value != b.Dimensions[i].Value {
			return false
		}
	}
	return true
}

func fetchTurnGroup(ctx context.Context, deps tools.Deps, group *turnBatchGroup) {
	if len(group.allSpecs) == 0 || group.fetchEnv != nil {
		return
	}
	series, total, env, err := FetchMetricsBulk(ctx, deps, group.allSpecs, group.start, group.end)
	group.series = series
	group.total = total
	group.fetchEnv = env
	group.fetchErr = err
}
