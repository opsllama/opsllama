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

package config

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// ResolveWriteScope returns the deduplicated union of --namespace and the
// comma-separated --write-namespaces values. An empty result means no write
// scope is configured (gated write tools fail closed).
func ResolveWriteScope(namespace, writeNamespacesRaw string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(ns string) {
		ns = strings.TrimSpace(ns)
		if ns == "" || seen[ns] {
			return
		}
		seen[ns] = true
		out = append(out, ns)
	}
	add(namespace)
	for _, part := range strings.Split(writeNamespacesRaw, ",") {
		add(part)
	}
	return out
}

func (c *Config) validateWriteScope(errs *[]string) {
	for _, ns := range c.WriteScope {
		if labelErrs := validation.IsDNS1123Label(ns); len(labelErrs) > 0 {
			*errs = append(*errs, fmt.Sprintf("write scope namespace %q is not a valid DNS label: %s", ns, strings.Join(labelErrs, "; ")))
		}
	}
}
