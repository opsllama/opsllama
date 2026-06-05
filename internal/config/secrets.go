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
	"bufio"
	"io"
	"strings"
	"sync"

	"github.com/spf13/viper"
)

var (
	secretsMu sync.Mutex
	// OverriddenSecrets tracks configuration keys that were overridden by values from the secrets file.
	OverriddenSecrets = make(map[string]bool)
)

var secretsMapping = map[string]string{
	"DATADOG_HEADERS":  "datadog-headers",
	"datadog-headers":  "datadog-headers",
	"NEWRELIC_HEADERS": "newrelic-headers",
	"newrelic-headers": "newrelic-headers",
	"OTEL_HEADERS":     "otel-headers",
	"otel-headers":     "otel-headers",
}

// ApplySecrets loads the secrets from the configured secrets-file (if set) and applies
// them as overrides to the Viper instance.
func ApplySecrets(v *viper.Viper) error {
	secretsFile := v.GetString("secrets-file")
	if secretsFile == "" {
		return nil
	}

	secrets, err := loadSecretsFile(secretsFile)
	if err != nil {
		return err
	}

	secretsMu.Lock()
	defer secretsMu.Unlock()

	for k, vKey := range secretsMapping {
		if val, ok := secrets[k]; ok {
			v.Set(vKey, val)
			OverriddenSecrets[vKey] = true
		}
	}
	return nil
}

func resetOverriddenSecrets() {
	secretsMu.Lock()
	defer secretsMu.Unlock()
	OverriddenSecrets = make(map[string]bool)
}

func parseSecrets(r io.Reader) (map[string]string, error) {
	secrets := make(map[string]string)
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if len(val) >= 2 {
			if (strings.HasPrefix(val, "\"") && strings.HasSuffix(val, "\"")) ||
				(strings.HasPrefix(val, "'") && strings.HasSuffix(val, "'")) {
				val = val[1 : len(val)-1]
			}
		}
		secrets[key] = val
	}
	return secrets, scanner.Err()
}
