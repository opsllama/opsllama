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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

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
	assert.Equal(t, tools.OutcomeInvalidArgs, group.fetchEnv.Outcome)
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
	assert.Equal(t, tools.OutcomeInvalidArgs, group.fetchEnv.Outcome)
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
	assert.Nil(t, group.fetchEnv)
	assert.Len(t, group.allSpecs, 1)
}
