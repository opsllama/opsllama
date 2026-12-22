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

// Package build holds build-time metadata injected via -ldflags.
package build

// Version is set at build time via -ldflags "-X github.com/.../build.Version=v1.2.3".
// When built without ldflags (e.g. `go install ...@latest`), it falls back to the
// constant below, which release-please keeps in sync with the latest release.
//
// Deliberately declared on its own, not folded into the var block below: both
// release-please's generic updater and release-override.yaml rewrite this line,
// and the workflow's sed matches the literal `var Version = "`. Inside a var
// block that pattern no longer matches and a manual release would silently stop
// bumping the version.
var Version = "1.1.0" // x-release-please-version

var (
	// Commit is the git commit the binary was built from, set at build time via
	// -ldflags "-X github.com/.../build.Commit=abcdef0".
	Commit = "none"

	// Date is the build timestamp, set at build time via
	// -ldflags "-X github.com/.../build.Date=2026-01-02T15:04:05Z".
	Date = "unknown"
)
