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
	"testing"
	"time"

	"github.com/stretchr/testify/assert" //nolint:depguard
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestMetricTurnBatch_IsMetricTurnCoalescer(t *testing.T) {
	var _ tools.MetricTurnCoalescer = &MetricTurnBatch{}
	(&MetricTurnBatch{}).IsMetricTurnCoalescer()
}

func TestRegisterBatchPlanner_DuplicatePanics(t *testing.T) {
	const name = "test_dup_batch_planner"
	prev, had := batchPlanners[name]
	delete(batchPlanners, name)
	t.Cleanup(func() {
		if had {
			batchPlanners[name] = prev
		} else {
			delete(batchPlanners, name)
		}
	})

	RegisterBatchPlanner(name, func(context.Context, tools.Deps, any) (BatchContribution, bool) {
		return BatchContribution{}, false
	})
	assert.Panics(t, func() {
		RegisterBatchPlanner(name, func(context.Context, tools.Deps, any) (BatchContribution, bool) {
			return BatchContribution{}, false
		})
	})
}

func TestMergeContribution_SkipsEmptyKeyOrSpecs(t *testing.T) {
	batch := &MetricTurnBatch{groups: make(map[string]*turnBatchGroup)}
	start := time.Now().Add(-time.Hour)
	end := time.Now()
	spec := MetricSpec{ID: "m0", MetricName: "CPUUtilization", Stat: "Average", Period: 300}

	mergeContribution(batch, BatchContribution{GroupKey: "", Specs: []MetricSpec{spec}, Start: start, End: end})
	mergeContribution(batch, BatchContribution{GroupKey: "g1", Specs: nil, Start: start, End: end})
	require.Empty(t, batch.groups)
}

func TestMergeContribution_SkipsAfterFetchEnvSet(t *testing.T) {
	start := time.Now().Add(-time.Hour)
	end := time.Now()
	batch := &MetricTurnBatch{groups: make(map[string]*turnBatchGroup)}
	spec := MetricSpec{ID: "m0", MetricName: "CPUUtilization", Stat: "Average", Period: 300}

	mergeContribution(batch, BatchContribution{
		GroupKey: "g1", Namespace: "AWS/RDS", Specs: []MetricSpec{spec}, Start: start, End: end,
	})
	mergeContribution(batch, BatchContribution{
		GroupKey: "g1", Namespace: "AWS/RDS",
		Specs: []MetricSpec{{ID: "m0", MetricName: "ReadIOPS", Stat: "Average", Period: 300}},
		Start: start, End: end,
	})
	require.NotNil(t, batch.groups["g1"].fetchEnv)

	mergeContribution(batch, BatchContribution{
		GroupKey: "g1", Namespace: "AWS/RDS",
		Specs: []MetricSpec{{ID: "other", MetricName: "FreeableMemory", Stat: "Average", Period: 300}},
		Start: start, End: end,
	})
	require.Len(t, batch.groups["g1"].allSpecs, 1)
}

func TestMergeContribution_ConflictingDimensionValues(t *testing.T) {
	start := time.Now().Add(-time.Hour)
	end := time.Now()
	batch := &MetricTurnBatch{groups: make(map[string]*turnBatchGroup)}

	mergeContribution(batch, BatchContribution{
		GroupKey: "g1", Namespace: "AWS/RDS",
		Specs: []MetricSpec{{
			ID: "dup", MetricName: "CPUUtilization", Stat: "Average", Period: 300,
			Dimensions: []Dimension{{Name: "DBInstanceIdentifier", Value: "db1"}},
		}},
		Start: start, End: end,
	})
	mergeContribution(batch, BatchContribution{
		GroupKey: "g1", Namespace: "AWS/RDS",
		Specs: []MetricSpec{{
			ID: "dup", MetricName: "CPUUtilization", Stat: "Average", Period: 300,
			Dimensions: []Dimension{{Name: "DBInstanceIdentifier", Value: "db2"}},
		}},
		Start: start, End: end,
	})

	group := batch.groups["g1"]
	require.NotNil(t, group.fetchEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, group.fetchEnv.Outcome)
}

func TestFetchTurnGroup_SkipsEmptySpecs(t *testing.T) {
	group := &turnBatchGroup{start: time.Now().Add(-time.Hour), end: time.Now()}
	fetchTurnGroup(context.Background(), tools.Deps{}, group)
	require.Nil(t, group.series)
}

func TestPrefetchTurnMetrics_PlannerWithoutRegistryTool(t *testing.T) {
	const name = "orphan_metric_planner_tool"
	prev, had := batchPlanners[name]
	RegisterBatchPlanner(name, func(context.Context, tools.Deps, any) (BatchContribution, bool) {
		return BatchContribution{GroupKey: "g", Specs: []MetricSpec{{ID: "m0", MetricName: "CPUUtilization", Stat: "Average", Period: 300}}}, true
	})
	t.Cleanup(func() {
		if had {
			batchPlanners[name] = prev
		} else {
			delete(batchPlanners, name)
		}
	})

	deps := tools.Deps{State: &tools.ToolState{}}
	BeginTurnBatch(deps)
	PrefetchTurnMetrics(context.Background(), deps, tools.NewRegistry(), []ToolCallInput{{
		Name: name, RawArgs: []byte(`{}`),
	}})
	batch := turnBatch(deps)
	require.Empty(t, batch.groups)
}

func TestMergeContribution_ConflictingWindow(t *testing.T) {
	start := time.Now().Add(-time.Hour)
	end := time.Now()
	batch := &MetricTurnBatch{groups: make(map[string]*turnBatchGroup)}
	spec := MetricSpec{ID: "m0", MetricName: "CPUUtilization", Stat: "Average", Period: 300}

	mergeContribution(batch, BatchContribution{
		GroupKey: "g1", Namespace: "AWS/RDS", Specs: []MetricSpec{spec}, Start: start, End: end,
	})
	mergeContribution(batch, BatchContribution{
		GroupKey: "g1", Namespace: "AWS/RDS", Specs: []MetricSpec{spec},
		Start: start.Add(-time.Minute), End: end.Add(-time.Minute),
	})

	group := batch.groups["g1"]
	require.NotNil(t, group)
	require.NotNil(t, group.fetchEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, group.fetchEnv.Outcome)
}

func TestMergeContribution_ConflictingDuplicateID(t *testing.T) {
	start := time.Now().Add(-time.Hour)
	end := time.Now()
	batch := &MetricTurnBatch{groups: make(map[string]*turnBatchGroup)}
	spec := MetricSpec{ID: "dup", MetricName: "CPUUtilization", Stat: "Average", Period: 300}

	mergeContribution(batch, BatchContribution{
		GroupKey: "g1", Namespace: "AWS/RDS", Specs: []MetricSpec{spec}, Start: start, End: end,
	})
	mergeContribution(batch, BatchContribution{
		GroupKey: "g1", Namespace: "AWS/RDS",
		Specs: []MetricSpec{{ID: "dup", MetricName: "ReadIOPS", Stat: "Average", Period: 300}},
		Start: start, End: end,
	})

	group := batch.groups["g1"]
	require.NotNil(t, group)
	require.NotNil(t, group.fetchEnv)
	require.Equal(t, tools.OutcomeInvalidArgs, group.fetchEnv.Outcome)
}

func TestMergeContribution_AllowsExactDuplicate(t *testing.T) {
	start := time.Now().Add(-time.Hour)
	end := time.Now()
	batch := &MetricTurnBatch{groups: make(map[string]*turnBatchGroup)}
	spec := MetricSpec{
		ID: "connections", MetricName: "DatabaseConnections", Stat: "Average", Period: 300,
		Dimensions: []Dimension{{Name: "DBInstanceIdentifier", Value: "db1"}},
	}

	mergeContribution(batch, BatchContribution{
		GroupKey: "g1", Namespace: "AWS/RDS", Specs: []MetricSpec{spec}, Start: start, End: end,
	})
	mergeContribution(batch, BatchContribution{
		GroupKey: "g1", Namespace: "AWS/RDS", Specs: []MetricSpec{spec}, Start: start, End: end,
	})

	group := batch.groups["g1"]
	require.NotNil(t, group)
	require.Nil(t, group.fetchEnv)
	require.Len(t, group.allSpecs, 1)
}
