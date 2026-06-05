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

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/devops-thiago/opsllama/internal/config"
)

// newConfigCmd builds the `config` parent command and its subcommands. v is the
// shared viper holding the fully merged configuration.
func newConfigCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect and scaffold opsllama configuration",
		Long: `Manage the opsllama configuration file.

opsllama reads configuration from (lowest to highest precedence):
  ~/opsllama.yaml, ~/.opsllama/config.json, ./opsllama.yaml, ./.opsllama/config.json
then environment variables (OPSLLAMA_*), then CLI flags.`,
		// NoArgs so a mistyped subcommand (e.g. "config shwo") errors instead of
		// silently falling through to the parent help.
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return c.Help()
		},
	}
	cmd.AddCommand(newConfigInitCmd(), newConfigShowCmd(v), newConfigPathCmd())
	return cmd
}

func newConfigInitCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write a default JSON config file to ~/.opsllama/config.json",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			home, err := userHome()
			if err != nil {
				return err
			}
			path := config.UserConfigPath(home)
			if _, err := os.Stat(path); err == nil && !force {
				return fmt.Errorf("config already exists at %s; pass --force to overwrite", path)
			}
			// 0o700/0o600: the config may hold secret auth headers
			// (datadog-headers, newrelic-headers), so keep it user-only.
			dir := filepath.Dir(path)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return fmt.Errorf("cannot create config directory: %w", err)
			}
			// MkdirAll only applies the mode when it creates the directory. If
			// ~/.opsllama already existed with group/other access, strip those
			// bits so the directory stays user-only.
			if err := stripNonOwnerPerms(dir); err != nil {
				return err
			}
			if err := os.WriteFile(path, scaffoldJSON(), 0o600); err != nil {
				return fmt.Errorf("cannot write config: %w", err)
			}
			// WriteFile keeps the existing mode when overwriting (--force), so an
			// already world-readable file would stay readable. Enforce 0600
			// explicitly since the config may hold secret auth headers.
			if err := os.Chmod(path, 0o600); err != nil {
				return fmt.Errorf("cannot set config permissions: %w", err)
			}
			_, err = fmt.Fprintf(c.OutOrStdout(),
				"Wrote default config to %s\nEnvironment variables (OPSLLAMA_*) and CLI flags still override file values.\n",
				path)
			return err
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite an existing config file")
	return cmd
}

// scaffoldJSON renders all config fields as a flat, ordered JSON object at their
// default values. The object is flat (not nested by group) so viper reads the
// kebab-case keys directly; fields are emitted in registry order to keep related
// keys together. Durations are written as their string form (e.g. "15m0s") so
// they round-trip through viper's duration decoding.
func scaffoldJSON() []byte {
	var b []byte
	b = append(b, "{\n"...)
	fields := config.Fields()
	for i, f := range fields {
		val := f.Default
		if f.Kind == config.KindDuration {
			if d, ok := f.Default.(time.Duration); ok {
				val = d.String()
			}
		}
		enc, _ := json.Marshal(val)
		b = append(b, fmt.Sprintf("  %q: %s", f.Key, enc)...)
		if i < len(fields)-1 {
			b = append(b, ',')
		}
		b = append(b, '\n')
	}
	b = append(b, "}\n"...)
	return b
}

func newConfigShowCmd(v *viper.Viper) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Print the resolved configuration with the source of each value",
		Long: `Print the resolved configuration with the source of each value
(env / file / default).

Note: the per-run agent flags are not available to this subcommand, so values
are never reported as coming from a flag here. During an actual run a flag still
takes highest precedence over env, file, and default.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			fileViper, err := fileOnlyViper()
			if err != nil {
				return err
			}
			if err := config.ApplySecrets(v); err != nil {
				return err
			}
			// Pass nil for flags: agent flags are local to the root command and
			// are not parsed for this subcommand, so flag-source detection would
			// always be false here. Sources reported: env / file / default.
			resolved := config.ResolveAll(v, nil, fileViper)
			if asJSON {
				enc := json.NewEncoder(c.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(resolved)
			}
			return writeResolvedTable(c.OutOrStdout(), resolved)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output as JSON")
	return cmd
}

// stripNonOwnerPerms removes group and other permission bits from path,
// keeping the owner bits intact. Used to tighten an already-existing config
// directory so secret-bearing config stays user-only.
func stripNonOwnerPerms(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("cannot stat config directory: %w", err)
	}
	perm := info.Mode().Perm()
	if perm&0o077 == 0 {
		return nil // already owner-only
	}
	if err := os.Chmod(path, perm&0o700); err != nil {
		return fmt.Errorf("cannot set config directory permissions: %w", err)
	}
	return nil
}

// userHome returns the user's home directory, wrapping the error with context.
func userHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return home, nil
}

// configLocations returns the home and working directories used for config
// file discovery.
func configLocations() (home, wd string, err error) {
	home, err = userHome()
	if err != nil {
		return "", "", err
	}
	wd, err = os.Getwd()
	if err != nil {
		return "", "", fmt.Errorf("cannot determine working directory: %w", err)
	}
	return home, wd, nil
}

// fileOnlyViper builds a viper with only the config files merged (no defaults,
// env, or flags) so callers can detect which keys originate from a file.
func fileOnlyViper() (*viper.Viper, error) {
	home, wd, err := configLocations()
	if err != nil {
		return nil, err
	}
	fv := viper.New()
	if err := config.MergeFiles(fv, config.DiscoverFiles(home, wd)); err != nil {
		return nil, err
	}
	return fv, nil
}

// errWriter wraps an io.Writer and accumulates the first write error, so a
// sequence of formatted writes can defer error handling to the end.
type errWriter struct {
	w   io.Writer
	err error
}

func (ew *errWriter) printf(format string, args ...any) {
	if ew.err == nil {
		_, ew.err = fmt.Fprintf(ew.w, format, args...)
	}
}

func writeResolvedTable(out io.Writer, resolved []config.Resolved) error {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	ew := &errWriter{w: tw}
	var group string
	for _, r := range resolved {
		if r.Group != group {
			group = r.Group
			ew.printf("\n# %s\n", group)
		}
		val := r.Value
		if val == "" {
			val = "(empty)"
		}
		ew.printf("%s\t%s\t[%s]\n", r.Key, val, r.Source)
	}
	if ew.err != nil {
		return ew.err
	}
	return tw.Flush()
}

func newConfigPathCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "path",
		Short: "List candidate config files in precedence order and which exist",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			home, wd, err := configLocations()
			if err != nil {
				return err
			}
			candidates := config.CandidateFiles(home, wd)
			if asJSON {
				return writeCandidatesJSON(c.OutOrStdout(), candidates)
			}
			return writeCandidatesTable(c.OutOrStdout(), candidates)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output as JSON")
	return cmd
}

func writeCandidatesJSON(out io.Writer, candidates []config.File) error {
	type entry struct {
		Path   string `json:"path"`
		Format string `json:"format"`
		Scope  string `json:"scope"`
		Legacy bool   `json:"legacy"`
		Exists bool   `json:"exists"`
	}
	entries := make([]entry, 0, len(candidates))
	for _, c := range candidates {
		entries = append(entries, entry{c.Path, c.Format, c.Scope, c.Legacy, c.Exists()})
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(entries)
}

func writeCandidatesTable(out io.Writer, candidates []config.File) error {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	ew := &errWriter{w: tw}
	ew.printf("Candidate config files (lowest to highest precedence; later overrides earlier):\n")
	for _, c := range candidates {
		marker := "not found"
		if c.Exists() {
			marker = "found"
		}
		legacy := ""
		if c.Legacy {
			legacy = " (legacy)"
		}
		ew.printf("[%s]\t%s/%s%s\t%s\n", marker, c.Scope, c.Format, legacy, c.Path)
	}
	if ew.err != nil {
		return ew.err
	}
	return tw.Flush()
}
