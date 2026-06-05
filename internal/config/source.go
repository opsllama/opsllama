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
	"os"
	"strings"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

// EnvPrefix is the prefix for opsllama environment variables.
const EnvPrefix = "OPSLLAMA"

// Source values for a resolved config key.
const (
	SourceFlag        = "flag"
	SourceEnv         = "env"
	SourceFile        = "file"
	SourceDefault     = "default"
	SourceSecretsFile = "secrets-file"
)

// Resolved is one config key with its effective value and the source that
// determined it, following the precedence flag > env > file > default.
type Resolved struct {
	Key    string `json:"key"`
	Group  string `json:"group"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

// EnvVar returns the environment variable name for a kebab-case config key,
// e.g. "ollama-host" -> "OPSLLAMA_OLLAMA_HOST".
func EnvVar(key string) string {
	return EnvPrefix + "_" + strings.ToUpper(strings.ReplaceAll(key, "-", "_"))
}

// ResolveAll returns every field's effective value and source.
//
//   - v is the fully merged viper (defaults + files + env + flags) used to read
//     the effective value.
//   - flags is the bound flag set, used to detect flag overrides via Changed.
//   - fileViper is a viper with only config files merged (no defaults, no env,
//     no flags), used to detect keys that came from a file.
//
// Any of flags or fileViper may be nil.
func ResolveAll(v *viper.Viper, flags *pflag.FlagSet, fileViper *viper.Viper) []Resolved {
	_ = ApplySecrets(v)
	out := make([]Resolved, 0, len(Fields()))
	for _, f := range Fields() {
		value := fmt.Sprintf("%v", v.Get(f.Key))
		if IsSecret(f.Key) && value != "" {
			value = "[REDACTED]"
		}
		out = append(out, Resolved{
			Key:    f.Key,
			Group:  f.Group,
			Value:  value,
			Source: source(f.Key, flags, fileViper),
		})
	}
	return out
}

func source(key string, flags *pflag.FlagSet, fileViper *viper.Viper) string {
	secretsMu.Lock()
	overridden := OverriddenSecrets[key]
	secretsMu.Unlock()
	if overridden {
		return SourceSecretsFile
	}

	if flags != nil {
		if fl := flags.Lookup(key); fl != nil && fl.Changed {
			return SourceFlag
		}
	}
	// Match Viper's default precedence: an empty env var is treated as unset
	// (AllowEmptyEnv is off), so it does not override a file or default value.
	if val, ok := os.LookupEnv(EnvVar(key)); ok && val != "" {
		return SourceEnv
	}
	if fileViper != nil && fileViper.IsSet(key) {
		return SourceFile
	}
	return SourceDefault
}
