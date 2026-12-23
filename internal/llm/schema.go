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

package llm

import (
	"encoding/json"
	"sync"

	"github.com/opsllama/opsllama/internal/tools"
)

// ToolSchema is the runtime-neutral schema representation of a registered tool.
type ToolSchema struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// BuildToolSchemas converts all tools in reg to runtime-neutral ToolSchema
// values. Returns nil when reg is nil.
func BuildToolSchemas(reg *tools.Registry) []ToolSchema {
	if reg == nil {
		return nil
	}
	all := reg.All()
	out := make([]ToolSchema, 0, len(all))
	for _, t := range all {
		out = append(out, ToolSchema{
			Name:        t.Name(),
			Description: t.Description(),
			Parameters:  t.Schema(),
		})
	}
	return out
}

type cachedSchema[T any] struct {
	count int
	value T
}

// SchemaCache memoizes backend-specific tool schema slices per *tools.Registry,
// invalidating automatically when reg.Len() changes.
//
// Because tools.Registry is append-only (no unregister or replace), comparing
// reg.Len() detects every new registration in O(1) with zero allocations on a
// cache hit. Mutating an already-registered tool in place is unsupported.
// Safe for concurrent use.
type SchemaCache[T any] struct {
	mu    sync.Mutex
	build func([]ToolSchema) T
	cache map[*tools.Registry]cachedSchema[T]
}

// NewSchemaCache creates a SchemaCache that invokes build on cache misses.
func NewSchemaCache[T any](build func([]ToolSchema) T) *SchemaCache[T] {
	return &SchemaCache[T]{
		build: build,
		cache: make(map[*tools.Registry]cachedSchema[T]),
	}
}

// Get returns the memoized backend schema for reg, building it if absent or if
// reg.Len() has changed. Returns the zero value of T when reg is nil.
func (c *SchemaCache[T]) Get(reg *tools.Registry) T {
	var zero T
	if reg == nil {
		return zero
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	count := reg.Len()
	if cached, ok := c.cache[reg]; ok && cached.count == count {
		return cached.value
	}

	schemas := BuildToolSchemas(reg)
	built := c.build(schemas)
	c.cache[reg] = cachedSchema[T]{count: len(schemas), value: built}
	return built
}
