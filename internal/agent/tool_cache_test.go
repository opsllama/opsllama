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

package agent

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestToolResultCache_GetPut(t *testing.T) {
	c := newToolResultCache(2)
	target := tools.Target{Cluster: "c1", Namespace: "ns1"}
	key := toolCacheKey("echo", json.RawMessage(`{"msg":"hi"}`), target)
	env := tools.Envelope{Outcome: tools.OutcomeOK, Summary: "hello", Data: json.RawMessage(`{"v":1}`)}

	c.put(key, env)
	got, ok := c.get(key)
	require.True(t, ok)
	assert.Equal(t, tools.OutcomeOK, got.Outcome)
	assert.Equal(t, "hello", got.Summary)
	assert.JSONEq(t, `{"v":1}`, string(got.Data))

	got.Summary = "mutated"
	_, ok = c.get(key)
	require.True(t, ok)
	got2, _ := c.get(key)
	assert.Equal(t, "hello", got2.Summary, "stored envelope must not alias returned copy")
}

func TestToolResultCache_LRUEviction(t *testing.T) {
	c := newToolResultCache(2)
	target := tools.Target{}

	k1 := toolCacheKey("t1", json.RawMessage(`{}`), target)
	k2 := toolCacheKey("t2", json.RawMessage(`{}`), target)
	k3 := toolCacheKey("t3", json.RawMessage(`{}`), target)

	c.put(k1, tools.Envelope{Outcome: tools.OutcomeOK, Summary: "one"})
	c.put(k2, tools.Envelope{Outcome: tools.OutcomeOK, Summary: "two"})
	c.put(k3, tools.Envelope{Outcome: tools.OutcomeOK, Summary: "three"})

	_, ok := c.get(k1)
	assert.False(t, ok, "oldest entry should be evicted")
	_, ok = c.get(k2)
	assert.True(t, ok)
	_, ok = c.get(k3)
	assert.True(t, ok)
}

func TestToolResultCache_InvalidateAll(t *testing.T) {
	c := newToolResultCache(4)
	target := tools.Target{}
	key := toolCacheKey("echo", json.RawMessage(`{}`), target)
	c.put(key, tools.Envelope{Outcome: tools.OutcomeOK, Summary: "cached"})
	c.invalidateAll()
	_, ok := c.get(key)
	assert.False(t, ok)
}

func TestToolResultCache_ConcurrentAccess(t *testing.T) {
	c := newToolResultCache(defaultToolCacheSize)
	target := tools.Target{}
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			raw, err := json.Marshal(map[string]int{"n": n % 8})
			if err != nil {
				t.Errorf("marshal: %v", err)
				return
			}
			key := toolCacheKey("echo", raw, target)
			c.put(key, tools.Envelope{Outcome: tools.OutcomeOK, Summary: "ok"})
			_, _ = c.get(key)
		}(i)
	}
	wg.Wait()
}

func TestCacheableEnvelope(t *testing.T) {
	assert.False(t, cacheableEnvelope(tools.Envelope{Outcome: tools.OutcomePending}))
	assert.False(t, cacheableEnvelope(tools.Envelope{Outcome: tools.OutcomeOK, Retryable: true}))
	assert.False(t, cacheableEnvelope(tools.Envelope{Outcome: tools.OutcomeBreakerOpen}))
	assert.True(t, cacheableEnvelope(tools.Envelope{Outcome: tools.OutcomeOK}))
	assert.True(t, cacheableEnvelope(tools.Envelope{Outcome: tools.OutcomeNotFound}))
}

func TestNewToolResultCache_DefaultSize(t *testing.T) {
	c := newToolResultCache(0)
	assert.Equal(t, defaultToolCacheSize, c.max)
}

func TestToolResultCache_UpdateExistingKey(t *testing.T) {
	c := newToolResultCache(2)
	target := tools.Target{}
	key := toolCacheKey("echo", json.RawMessage(`{}`), target)
	c.put(key, tools.Envelope{Outcome: tools.OutcomeOK, Summary: "v1"})
	c.put(key, tools.Envelope{Outcome: tools.OutcomeOK, Summary: "v2"})
	got, ok := c.get(key)
	require.True(t, ok)
	assert.Equal(t, "v2", got.Summary)
}

func TestCloneEnvelope_CopiesOptionalFields(t *testing.T) {
	opID := "op-1"
	nextPoll := "2026-01-01T00:00:00Z"
	src := tools.Envelope{
		Outcome:       tools.OutcomeOK,
		Summary:       "done",
		Data:          json.RawMessage(`{"x":1}`),
		OperationID:   &opID,
		NextPollAfter: &nextPoll,
		NextTools:     []string{"k8s_get_pod"},
	}
	cloned := cloneEnvelope(src)
	if len(src.Data) > 0 {
		src.Data[0] ^= 0xff
		assert.NotEqual(t, string(src.Data), string(cloned.Data))
	}
	if src.OperationID != nil && cloned.OperationID != nil {
		*src.OperationID = "mutated"
		assert.Equal(t, "op-1", *cloned.OperationID)
	}
	if src.NextPollAfter != nil && cloned.NextPollAfter != nil {
		*src.NextPollAfter = "mutated"
		assert.Equal(t, "2026-01-01T00:00:00Z", *cloned.NextPollAfter)
	}
	assert.Equal(t, src.NextTools, cloned.NextTools)
	cloned.NextTools[0] = "mutated"
	assert.Equal(t, []string{"k8s_get_pod"}, src.NextTools)
}
