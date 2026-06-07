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
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/config"
)

func TestResolveWriteScope(t *testing.T) {
	tests := []struct {
		name, namespace, writeNamespaces string
		want                             []string
	}{
		{"empty", "", "", nil},
		{"namespace only", "payments", "", []string{"payments"}},
		{"write namespaces only", "", "a,b", []string{"a", "b"}},
		{"union deduped", "payments", "payments,billing", []string{"payments", "billing"}},
		{"trimmed", " payments ", " billing , staging ", []string{"payments", "billing", "staging"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := config.ResolveWriteScope(tc.namespace, tc.writeNamespaces)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestValidateWriteScope_InvalidLabel(t *testing.T) {
	cfg := &config.Config{WriteScope: []string{"INVALID"}}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write scope namespace")
}
