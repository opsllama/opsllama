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

package instructions_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devops-thiago/opsllama/internal/instructions"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad_NoFileFound(t *testing.T) {
	tmp := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })

	f, err := instructions.Load("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f != nil {
		t.Fatalf("expected nil, got %+v", f)
	}
}

func TestLoad_ExplicitPathNotFound(t *testing.T) {
	_, err := instructions.Load("/nonexistent/path/OLLAMA.md")
	if err == nil {
		t.Fatal("expected error for missing explicit file")
	}
}

func TestLoad_ExplicitPathFound(t *testing.T) {
	tmp := t.TempDir()
	path := writeFile(t, tmp, "myinst.md", "## Hello\n\nBody text.")

	f, err := instructions.Load(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f == nil {
		t.Fatal("expected non-nil file")
	}
	if f.Path != path {
		t.Errorf("path: got %q, want %q", f.Path, path)
	}
	if f.Body != "## Hello\n\nBody text." {
		t.Errorf("body: got %q", f.Body)
	}
}

func TestLoad_DiscoveryOrder(t *testing.T) {
	tmp := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })

	// Create both CLAUDE.md and OLLAMA.md; OLLAMA.md should win.
	writeFile(t, tmp, "CLAUDE.md", "Claude body")
	writeFile(t, tmp, "OLLAMA.md", "Ollama body")

	f, err := instructions.Load("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f == nil {
		t.Fatal("expected non-nil file")
	}
	if filepath.Base(f.Path) != "OLLAMA.md" {
		t.Errorf("expected OLLAMA.md to win discovery, got %s", f.Path)
	}
}

func TestLoad_FallsBackToNextCandidate(t *testing.T) {
	tmp := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })

	// Only AGENTS.md present.
	writeFile(t, tmp, "AGENTS.md", "Agents body")

	f, err := instructions.Load("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f == nil {
		t.Fatal("expected non-nil file")
	}
	if filepath.Base(f.Path) != "AGENTS.md" {
		t.Errorf("unexpected path %s", f.Path)
	}
}

func TestParse_NoFrontMatter(t *testing.T) {
	tmp := t.TempDir()
	path := writeFile(t, tmp, "OLLAMA.md", "## Context\n\nCheck payments namespace.")

	f, err := instructions.Load(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.FrontMatter != (instructions.FrontMatter{}) {
		t.Errorf("expected empty FrontMatter, got %+v", f.FrontMatter)
	}
	if f.Body != "## Context\n\nCheck payments namespace." {
		t.Errorf("unexpected body: %q", f.Body)
	}
}

func TestParse_FrontMatterAllFields(t *testing.T) {
	content := `---
model: qwen3:4b
ollama-host: http://gpu-box.local:11434
max-iterations: 30
max-tool-calls: 50
max-repeated-calls: 5
max-duration: 20m
max-tool-bytes: 2097152
max-context-tokens: 65536
num-ctx: 16384
temperature: 0.2
top-k: 20
top-p: 0.8
repeat-penalty: 1.2
---

## Context
Prefer the payments namespace.
`
	tmp := t.TempDir()
	path := writeFile(t, tmp, "OLLAMA.md", content)

	f, err := instructions.Load(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	fm := f.FrontMatter
	checks := []struct {
		name string
		got  any
		want any
	}{
		{"model", fm.Model, "qwen3:4b"},
		{"ollama-host", fm.OllamaHost, "http://gpu-box.local:11434"},
		{"max-duration", fm.MaxDuration, "20m"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, c.got, c.want)
		}
	}

	intChecks := []struct {
		name string
		got  *int
		want int
	}{
		{"max-iterations", fm.MaxIterations, 30},
		{"max-tool-calls", fm.MaxToolCalls, 50},
		{"max-repeated-calls", fm.MaxRepeated, 5},
		{"max-tool-bytes", fm.MaxToolBytes, 2097152},
		{"max-context-tokens", fm.MaxCtxTokens, 65536},
		{"num-ctx", fm.NumCtx, 16384},
	}
	for _, c := range intChecks {
		if c.got == nil || *c.got != c.want {
			t.Errorf("%s: got %v, want %d", c.name, c.got, c.want)
		}
	}

	if fm.Temperature == nil || *fm.Temperature != 0.2 {
		t.Errorf("temperature: got %v, want 0.2", fm.Temperature)
	}
	if fm.TopK == nil || *fm.TopK != 20 {
		t.Errorf("top-k: got %v, want 20", fm.TopK)
	}
	if fm.TopP == nil || *fm.TopP != 0.8 {
		t.Errorf("top-p: got %v, want 0.8", fm.TopP)
	}
	if fm.RepeatPenalty == nil || *fm.RepeatPenalty != 1.2 {
		t.Errorf("repeat-penalty: got %v, want 1.2", fm.RepeatPenalty)
	}

	if f.Body != "## Context\nPrefer the payments namespace." {
		t.Errorf("unexpected body: %q", f.Body)
	}
}

func TestParse_NumCtxExplicitZero(t *testing.T) {
	// num-ctx: 0 ("server default") must decode to a non-nil pointer so it is
	// distinguishable from an absent key.
	content := "---\nnum-ctx: 0\n---\n\nBody."
	tmp := t.TempDir()
	path := writeFile(t, tmp, "OLLAMA.md", content)

	f, err := instructions.Load(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.FrontMatter.NumCtx == nil {
		t.Fatal("num-ctx: expected non-nil pointer for explicit 0")
	}
	if *f.FrontMatter.NumCtx != 0 {
		t.Errorf("num-ctx: got %d, want 0", *f.FrontMatter.NumCtx)
	}
}

func TestParse_UnknownFrontMatterKeysIgnored(t *testing.T) {
	content := "---\nmodel: mymodel\nunknown-key: ignored\n---\n\nBody."
	tmp := t.TempDir()
	path := writeFile(t, tmp, "OLLAMA.md", content)

	f, err := instructions.Load(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.FrontMatter.Model != "mymodel" {
		t.Errorf("model: got %q", f.FrontMatter.Model)
	}
}

func TestParse_MissingClosingDelimiter(t *testing.T) {
	// No closing "---": treat entire content as body.
	content := "---\nmodel: qwen3:4b\n\nSome body."
	tmp := t.TempDir()
	path := writeFile(t, tmp, "OLLAMA.md", content)

	f, err := instructions.Load(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.FrontMatter.Model != "" {
		t.Errorf("expected no front-matter parsed, got model=%q", f.FrontMatter.Model)
	}
	// Body should be the full trimmed content.
	if f.Body == "" {
		t.Error("expected non-empty body")
	}
}

func TestLoad_CandidateUnreadable(t *testing.T) {
	tmp := t.TempDir()
	orig, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })

	// A directory named OLLAMA.md exists as a candidate but cannot be read as a
	// file — os.ReadFile returns a non-ErrNotExist error.
	if err := os.Mkdir("OLLAMA.md", 0o750); err != nil {
		t.Fatal(err)
	}

	_, err := instructions.Load("")
	if err == nil {
		t.Fatal("expected error reading directory as candidate file")
	}
}

func TestParse_MalformedFrontMatter(t *testing.T) {
	// Valid delimiters but invalid YAML inside the front-matter block.
	content := "---\nmodel: [unclosed\n---\n\nBody."
	tmp := t.TempDir()
	path := writeFile(t, tmp, "OLLAMA.md", content)

	_, err := instructions.Load(path)
	if err == nil {
		t.Fatal("expected error for malformed front-matter")
	}
}

func TestParse_EmptyBody(t *testing.T) {
	content := "---\nmodel: qwen3:4b\n---\n"
	tmp := t.TempDir()
	path := writeFile(t, tmp, "OLLAMA.md", content)

	f, err := instructions.Load(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f.FrontMatter.Model != "qwen3:4b" {
		t.Errorf("model: got %q", f.FrontMatter.Model)
	}
	if f.Body != "" {
		t.Errorf("expected empty body, got %q", f.Body)
	}
}
