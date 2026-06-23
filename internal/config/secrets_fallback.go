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

//go:build !unix

package config

import (
	"fmt"
	"os"
)

func loadSecretsFile(path string) (map[string]string, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("secrets file path is a symlink; use a regular file path")
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("secrets file path is not a regular file")
	}
	if fi.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("secrets file must have 0600 permissions (got %04o)", fi.Mode().Perm())
	}

	f, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	// Safe to discard Close error on read-only file handle.
	defer func() { _ = f.Close() }()

	return parseSecrets(f)
}
