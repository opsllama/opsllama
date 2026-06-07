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
	"container/list"
	"encoding/json"
	"sync"

	"github.com/devops-thiago/opsllama/internal/tools"
)

const defaultToolCacheSize = 32

// toolResultCache is a bounded LRU cache of terminal tool envelopes keyed by
// EquivalentCallKey for a single agent run.
type toolResultCache struct {
	mu    sync.Mutex
	max   int
	order *list.List
	items map[string]*list.Element
}

type toolCacheEntry struct {
	key string
	env tools.Envelope
}

func newToolResultCache(max int) *toolResultCache {
	if max <= 0 {
		max = defaultToolCacheSize
	}
	return &toolResultCache{
		max:   max,
		order: list.New(),
		items: make(map[string]*list.Element, max),
	}
}

func toolCacheKey(toolName string, rawArgs json.RawMessage, target tools.Target) string {
	return tools.EquivalentCallKey(toolName, rawArgs, target, "")
}

func cacheableEnvelope(env tools.Envelope) bool {
	switch {
	case env.Outcome == tools.OutcomePending,
		env.Outcome == tools.OutcomeBreakerOpen,
		env.Retryable:
		return false
	default:
		return true
	}
}

func cloneEnvelope(env tools.Envelope) tools.Envelope {
	out := env
	if env.Data != nil {
		out.Data = append(json.RawMessage(nil), env.Data...)
	}
	if env.OperationID != nil {
		id := *env.OperationID
		out.OperationID = &id
	}
	if env.NextPollAfter != nil {
		ts := *env.NextPollAfter
		out.NextPollAfter = &ts
	}
	if len(env.NextTools) > 0 {
		out.NextTools = append([]string(nil), env.NextTools...)
	}
	return out
}

func (c *toolResultCache) get(key string) (tools.Envelope, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		return tools.Envelope{}, false
	}
	c.order.MoveToFront(elem)
	return cloneEnvelope(elem.Value.(toolCacheEntry).env), true
}

func (c *toolResultCache) put(key string, env tools.Envelope) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.items[key]; ok {
		elem.Value = toolCacheEntry{key: key, env: cloneEnvelope(env)}
		c.order.MoveToFront(elem)
		return
	}

	if c.order.Len() >= c.max {
		back := c.order.Back()
		if back != nil {
			evicted := back.Value.(toolCacheEntry)
			delete(c.items, evicted.key)
			c.order.Remove(back)
		}
	}

	elem := c.order.PushFront(toolCacheEntry{key: key, env: cloneEnvelope(env)})
	c.items[key] = elem
}

func (c *toolResultCache) invalidateAll() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.order.Init()
	clear(c.items)
}
