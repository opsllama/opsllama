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

package llm_test

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/tools"
)

type schemaTestTool struct {
	name   string
	desc   string
	schema json.RawMessage
}

func (s schemaTestTool) Name() string                                      { return s.name }
func (s schemaTestTool) Description() string                               { return s.desc }
func (s schemaTestTool) Schema() json.RawMessage                           { return s.schema }
func (s schemaTestTool) Validate(_ json.RawMessage) (any, *tools.Envelope) { return struct{}{}, nil }
func (s schemaTestTool) Execute(_ context.Context, _ any, _ tools.Deps) (tools.Envelope, error) {
	return tools.Envelope{Outcome: tools.OutcomeOK}, nil
}

func TestBuildToolSchemas_NilAndPopulated(t *testing.T) {
	require.Nil(t, llm.BuildToolSchemas(nil))

	reg := tools.NewRegistry()
	reg.Register(schemaTestTool{
		name:   "tool_with_schema",
		desc:   "first tool",
		schema: json.RawMessage(`{"type":"object","properties":{"ns":{"type":"string"}}}`),
	})
	reg.Register(schemaTestTool{
		name:   "tool_empty_schema",
		desc:   "second tool",
		schema: nil,
	})

	schemas := llm.BuildToolSchemas(reg)
	require.Len(t, schemas, 2)
	require.Equal(t, "tool_with_schema", schemas[0].Name)
	require.Equal(t, "first tool", schemas[0].Description)
	require.JSONEq(t, `{"type":"object","properties":{"ns":{"type":"string"}}}`, string(schemas[0].Parameters))

	require.Equal(t, "tool_empty_schema", schemas[1].Name)
	require.Equal(t, "second tool", schemas[1].Description)
	require.Empty(t, schemas[1].Parameters)
}

func TestSchemaCache_HitsAndInvalidatesOnRegister(t *testing.T) {
	var builds atomic.Int32
	cache := llm.NewSchemaCache(func(schemas []llm.ToolSchema) []string {
		builds.Add(1)
		names := make([]string, len(schemas))
		for i, s := range schemas {
			names[i] = s.Name
		}
		return names
	})

	require.Nil(t, cache.Get(nil))
	require.Equal(t, int32(0), builds.Load())

	reg := tools.NewRegistry()
	reg.Register(schemaTestTool{name: "alpha", desc: "a"})

	first := cache.Get(reg)
	require.Equal(t, []string{"alpha"}, first)
	require.Equal(t, int32(1), builds.Load())

	second := cache.Get(reg)
	require.Equal(t, []string{"alpha"}, second)
	require.Equal(t, int32(1), builds.Load())

	reg.Register(schemaTestTool{name: "beta", desc: "b"})
	third := cache.Get(reg)
	require.Equal(t, []string{"alpha", "beta"}, third)
	require.Equal(t, int32(2), builds.Load())
}

func TestSchemaCache_ConcurrentAccess(t *testing.T) {
	var builds atomic.Int32
	cache := llm.NewSchemaCache(func(schemas []llm.ToolSchema) []string {
		builds.Add(1)
		names := make([]string, len(schemas))
		for i, s := range schemas {
			names[i] = s.Name
		}
		return names
	})

	reg := tools.NewRegistry()
	reg.Register(schemaTestTool{name: "alpha", desc: "a"})

	const workers = 16
	results := make([][]string, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx] = cache.Get(reg)
		}(i)
	}
	close(start)
	wg.Wait()

	require.Equal(t, int32(1), builds.Load())
	for _, r := range results {
		require.Equal(t, []string{"alpha"}, r)
	}
}
