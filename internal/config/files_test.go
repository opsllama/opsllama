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
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/config"
)

func TestCandidateFiles_OrderAndAttributes(t *testing.T) {
	c := config.CandidateFiles("/home/u", "/proj")
	require.Len(t, c, 4)

	assert.Equal(t, filepath.Join("/home/u", "opsllama.yaml"), c[0].Path)
	assert.True(t, c[0].Legacy)
	assert.Equal(t, config.ScopeUser, c[0].Scope)
	assert.Equal(t, config.FormatYAML, c[0].Format)

	assert.Equal(t, filepath.Join("/home/u", ".opsllama", "config.json"), c[1].Path)
	assert.False(t, c[1].Legacy)
	assert.Equal(t, config.ScopeUser, c[1].Scope)
	assert.Equal(t, config.FormatJSON, c[1].Format)

	assert.Equal(t, filepath.Join("/proj", "opsllama.yaml"), c[2].Path)
	assert.True(t, c[2].Legacy)
	assert.Equal(t, config.ScopeProject, c[2].Scope)

	assert.Equal(t, filepath.Join("/proj", ".opsllama", "config.json"), c[3].Path)
	assert.Equal(t, config.ScopeProject, c[3].Scope)
	assert.Equal(t, config.FormatJSON, c[3].Format)
}

func TestCandidateFiles_SkipsScopeWithEmptyBaseDir(t *testing.T) {
	// No home: only project-scope candidates are returned.
	noHome := config.CandidateFiles("", "/proj")
	require.Len(t, noHome, 2)
	for _, c := range noHome {
		assert.Equal(t, config.ScopeProject, c.Scope)
	}

	// No working dir: only user-scope candidates.
	noWd := config.CandidateFiles("/home/u", "")
	require.Len(t, noWd, 2)
	for _, c := range noWd {
		assert.Equal(t, config.ScopeUser, c.Scope)
	}

	assert.Empty(t, config.CandidateFiles("", ""))
}

func TestDiscoverFiles_FiltersToExisting(t *testing.T) {
	home := t.TempDir()
	wd := t.TempDir()

	// Create only the user JSON file.
	userDir := filepath.Join(home, ".opsllama")
	require.NoError(t, os.MkdirAll(userDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(userDir, "config.json"), []byte(`{"model":"x"}`), 0o600))

	found := config.DiscoverFiles(home, wd)
	require.Len(t, found, 1)
	assert.Equal(t, config.UserConfigPath(home), found[0].Path)
}

func TestMergeFiles_ProjectJSONOverridesUserYAML(t *testing.T) {
	home := t.TempDir()
	wd := t.TempDir()

	require.NoError(t, os.WriteFile(filepath.Join(home, "opsllama.yaml"), []byte("model: from-user-yaml\n"), 0o600))
	projDir := filepath.Join(wd, ".opsllama")
	require.NoError(t, os.MkdirAll(projDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(projDir, "config.json"), []byte(`{"model":"from-project-json"}`), 0o600))

	v := viper.New()
	require.NoError(t, config.MergeFiles(v, config.DiscoverFiles(home, wd)))
	assert.Equal(t, "from-project-json", v.GetString("model"))
}

func TestMergeFiles_FullPrecedenceChain(t *testing.T) {
	home := t.TempDir()
	wd := t.TempDir()

	// Each file overrides "model" but sets a unique key too, so we can verify
	// all four merged while the highest-precedence "model" wins.
	require.NoError(t, os.WriteFile(filepath.Join(home, "opsllama.yaml"),
		[]byte("model: a\nregion: r1\n"), 0o600))
	userDir := filepath.Join(home, ".opsllama")
	require.NoError(t, os.MkdirAll(userDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(userDir, "config.json"),
		[]byte(`{"model":"b","profile":"p1"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(wd, "opsllama.yaml"),
		[]byte("model: c\nnamespace: n1\n"), 0o600))
	projDir := filepath.Join(wd, ".opsllama")
	require.NoError(t, os.MkdirAll(projDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(projDir, "config.json"),
		[]byte(`{"model":"d","cluster":"c1"}`), 0o600))

	v := viper.New()
	require.NoError(t, config.MergeFiles(v, config.DiscoverFiles(home, wd)))

	assert.Equal(t, "d", v.GetString("model"), "highest-precedence file wins")
	assert.Equal(t, "r1", v.GetString("region"))
	assert.Equal(t, "p1", v.GetString("profile"))
	assert.Equal(t, "n1", v.GetString("namespace"))
	assert.Equal(t, "c1", v.GetString("cluster"))
}

func TestMergeFiles_MalformedReturnsError(t *testing.T) {
	home := t.TempDir()
	wd := t.TempDir()
	userDir := filepath.Join(home, ".opsllama")
	require.NoError(t, os.MkdirAll(userDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(userDir, "config.json"), []byte(`{not valid json`), 0o600))

	v := viper.New()
	err := config.MergeFiles(v, config.DiscoverFiles(home, wd))
	require.Error(t, err)
}
