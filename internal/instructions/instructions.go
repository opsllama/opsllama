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

// Package instructions loads per-project agent instruction files (e.g. OLLAMA.md,
// CLAUDE.md) and extracts an optional YAML front-matter block plus a Markdown body.
package instructions

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// CandidateFiles is the ordered list of instruction file names that are
// auto-discovered from the working directory. The first file found wins.
var CandidateFiles = []string{
	"OLLAMA.md",
	"CLAUDE.md",
	"GEMINI.md",
	"AGENTS.md",
	"AGENT.md",
}

// FrontMatter holds structured config overrides parsed from the YAML block at
// the top of an instruction file. Pointer types for numerics let callers
// distinguish "not set" from an explicit zero value.
type FrontMatter struct {
	Backend       string   `yaml:"backend"`
	LLMHost       string   `yaml:"llm-host"`
	Model         string   `yaml:"model"`
	OllamaHost    string   `yaml:"ollama-host"`
	MaxIterations *int     `yaml:"max-iterations"`
	MaxToolCalls  *int     `yaml:"max-tool-calls"`
	MaxRepeated   *int     `yaml:"max-repeated-calls"`
	MaxDuration   string   `yaml:"max-duration"`
	MaxToolBytes  *int     `yaml:"max-tool-bytes"`
	MaxCtxTokens  *int     `yaml:"max-context-tokens"`
	NumCtx        *int     `yaml:"num-ctx"`
	Temperature   *float64 `yaml:"temperature"`
	TopK          *int     `yaml:"top-k"`
	TopP          *float64 `yaml:"top-p"`
	RepeatPenalty *float64 `yaml:"repeat-penalty"`
}

// File represents a successfully loaded instruction file.
type File struct {
	// Path is the file that was read.
	Path string
	// FrontMatter holds the decoded YAML block, or zero value if absent.
	FrontMatter FrontMatter
	// Body is the Markdown content after the front-matter delimiter (trimmed).
	Body string
}

// Load finds and loads an instruction file.
//
// If explicitPath is non-empty, only that file is attempted and an error is
// returned if it cannot be read. Otherwise, CandidateFiles is searched in the
// current working directory and the first match is used. Returns nil, nil when
// no file is found (absence is not an error).
func Load(explicitPath string) (*File, error) {
	if explicitPath != "" {
		data, err := os.ReadFile(explicitPath) //nolint:gosec // G304: instruction file path is supplied by the operator via --instructions
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", explicitPath, err)
		}
		return parse(explicitPath, data)
	}

	for _, name := range CandidateFiles {
		data, err := os.ReadFile(name) //nolint:gosec // G304: name is a hardcoded candidate filename from CandidateFiles
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		return parse(name, data)
	}
	return nil, nil
}

// parse splits the optional YAML front-matter from the Markdown body and
// decodes the front-matter. A front-matter block is delimited by a leading
// "---" line and a closing "---" line. Files without this structure are
// treated as body-only.
func parse(path string, data []byte) (*File, error) {
	f := &File{Path: path}
	text := string(data)

	firstNL := strings.Index(text, "\n")
	if firstNL < 0 {
		f.Body = strings.TrimSpace(text)
		return f, nil
	}

	if strings.TrimRight(text[:firstNL], " \t\r") != "---" {
		f.Body = strings.TrimSpace(text)
		return f, nil
	}

	// File starts with "---"; find the closing delimiter.
	rest := text[firstNL+1:]
	closeIdx := findClosingDelimiter(rest)
	if closeIdx < 0 {
		// No closing delimiter — treat entire content as body.
		f.Body = strings.TrimSpace(text)
		return f, nil
	}

	fmBlock := rest[:closeIdx]
	afterClose := rest[closeIdx:]
	if nl := strings.Index(afterClose, "\n"); nl >= 0 {
		f.Body = strings.TrimSpace(afterClose[nl+1:])
	}

	if err := yaml.Unmarshal([]byte(fmBlock), &f.FrontMatter); err != nil {
		return nil, fmt.Errorf("parse front-matter in %s: %w", path, err)
	}
	return f, nil
}

// findClosingDelimiter returns the byte offset of the start of the closing
// "---" line within s, or -1 if not found.
func findClosingDelimiter(s string) int {
	offset := 0
	for offset <= len(s) {
		nl := strings.Index(s[offset:], "\n")
		var line string
		if nl < 0 {
			line = s[offset:]
		} else {
			line = s[offset : offset+nl]
		}
		if strings.TrimRight(line, " \t\r") == "---" {
			return offset
		}
		if nl < 0 {
			break
		}
		offset += nl + 1
	}
	return -1
}
