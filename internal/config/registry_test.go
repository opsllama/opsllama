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

package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/devops-thiago/opsllama/internal/config"
)

func TestFields_NoDuplicatesAndPopulated(t *testing.T) {
	seen := make(map[string]bool)
	for _, f := range config.Fields() {
		assert.NotEmpty(t, f.Key, "field key must not be empty")
		assert.NotEmpty(t, f.Group, "field %q must have a group", f.Key)
		assert.NotEmpty(t, f.Desc, "field %q must have a description", f.Key)
		assert.False(t, seen[f.Key], "duplicate field key %q", f.Key)
		seen[f.Key] = true
	}
}

func TestFields_DefaultsMatchSetDefaults(t *testing.T) {
	v := newViper()
	for _, f := range config.Fields() {
		switch f.Kind {
		case config.KindString:
			assert.Equal(t, f.Default, v.GetString(f.Key), "string default mismatch for %q", f.Key)
		case config.KindBool:
			assert.Equal(t, f.Default, v.GetBool(f.Key), "bool default mismatch for %q", f.Key)
		case config.KindInt:
			assert.Equal(t, f.Default, v.GetInt(f.Key), "int default mismatch for %q", f.Key)
		case config.KindFloat:
			assert.InDelta(t, f.Default, v.GetFloat64(f.Key), 0.0001, "float default mismatch for %q", f.Key)
		case config.KindDuration:
			assert.Equal(t, f.Default, v.GetDuration(f.Key), "duration default mismatch for %q", f.Key)
		}
	}
}

func TestFields_IncludesOTelKeys(t *testing.T) {
	byKey := make(map[string]config.Field)
	for _, f := range config.Fields() {
		byKey[f.Key] = f
	}
	assert.Equal(t, "grpc", byKey["otel-protocol"].Default)
	assert.InDelta(t, 1.0, byKey["otel-sample-ratio"].Default, 0.0001)
	assert.Contains(t, byKey, "otel-endpoint")
	assert.Contains(t, byKey, "otel-insecure")
	assert.Contains(t, byKey, "otel-headers")
	assert.Contains(t, byKey, "proxy")
}
