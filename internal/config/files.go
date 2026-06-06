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
	"path/filepath"

	"github.com/spf13/viper"
)

// Config file scopes and formats.
const (
	ScopeUser    = "user"
	ScopeProject = "project"

	FormatJSON = "json"
	FormatYAML = "yaml"

	// UserConfigDir is the Claude-Code-style directory under the user's home
	// that holds the JSON config file.
	UserConfigDir = ".opsllama"
	// FileName is the JSON config file name within UserConfigDir / the
	// project's .opsllama directory.
	FileName = "config.json"
)

// File describes a candidate configuration file location.
type File struct {
	Path   string // absolute path
	Format string // FormatJSON | FormatYAML
	Scope  string // ScopeUser | ScopeProject
	Legacy bool   // true for the pre-existing flat YAML dotfiles
}

// Exists reports whether the file is present and is a regular file.
func (c File) Exists() bool {
	info, err := os.Stat(c.Path)
	return err == nil && info.Mode().IsRegular()
}

// UserConfigPath returns the absolute path of the user-scope JSON config file
// (~/.opsllama/config.json) given a home directory.
func UserConfigPath(home string) string {
	return filepath.Join(home, UserConfigDir, FileName)
}

// CandidateFiles returns all candidate config files in increasing precedence
// order (later entries override earlier ones on key conflicts). It does not
// check existence; use DiscoverFiles for that.
//
// Order: legacy user YAML < user JSON < legacy project YAML < project JSON.
//
// User-scope candidates are only included when home is non-empty, and
// project-scope candidates only when wd is non-empty, so config loading still
// works (for project files) even if the home directory cannot be resolved.
//
// The legacy user YAML is $HOME/opsllama.yaml — the path the previous
// viper.SetConfigName("opsllama") loader actually read — so existing user
// configs keep working.
func CandidateFiles(home, wd string) []File {
	var out []File
	if home != "" {
		out = append(
			out,
			File{Path: filepath.Join(home, "opsllama.yaml"), Format: FormatYAML, Scope: ScopeUser, Legacy: true},
			File{Path: UserConfigPath(home), Format: FormatJSON, Scope: ScopeUser},
		)
	}
	if wd != "" {
		out = append(
			out,
			File{Path: filepath.Join(wd, "opsllama.yaml"), Format: FormatYAML, Scope: ScopeProject, Legacy: true},
			File{Path: filepath.Join(wd, UserConfigDir, FileName), Format: FormatJSON, Scope: ScopeProject},
		)
	}
	return out
}

// DiscoverFiles returns the candidate files that exist, in increasing
// precedence order.
func DiscoverFiles(home, wd string) []File {
	var out []File
	for _, c := range CandidateFiles(home, wd) {
		if c.Exists() {
			out = append(out, c)
		}
	}
	return out
}

// MergeFiles merges each file into v in the given order using viper's
// MergeInConfig, so later files override earlier ones. A parse error on any
// file is returned (callers should fail loud on malformed config). Files are
// expected to exist already (use DiscoverFiles).
func MergeFiles(v *viper.Viper, files []File) error {
	for _, f := range files {
		v.SetConfigFile(f.Path)
		v.SetConfigType(f.Format)
		if err := v.MergeInConfig(); err != nil {
			return fmt.Errorf("config: failed to read %s: %w", f.Path, err)
		}
	}
	return nil
}
