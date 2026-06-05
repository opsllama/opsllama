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

import "io"

// ExportParseSecrets exports parseSecrets for testing.
func ExportParseSecrets(r io.Reader) (map[string]string, error) {
	return parseSecrets(r)
}

// ExportLoadSecretsFile exports loadSecretsFile for testing.
func ExportLoadSecretsFile(path string) (map[string]string, error) {
	return loadSecretsFile(path)
}

// ExportResetOverriddenSecrets resets the overridden secrets tracking for tests.
func ExportResetOverriddenSecrets() {
	resetOverriddenSecrets()
}
