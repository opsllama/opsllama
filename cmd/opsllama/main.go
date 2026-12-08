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

// Package main is the entry point for the opsllama CLI.
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/opsllama/opsllama/internal/cli"
)

// osExit is a seam so tests can invoke main() without terminating the test
// process. It is wired to os.Exit in production.
var osExit = os.Exit

func main() {
	osExit(run())
}

// useUTC makes UTC the process's local time zone. Kubernetes client types
// (metav1.Time) convert API timestamps to local time when decoding, so on a
// machine at UTC-3 a container that finished at 16:57:30Z was shown to the
// model as 13:57:30-03:00, which it then reported as 13:57 UTC. Using UTC
// everywhere keeps every timestamp in tool output, logs and audit events
// unambiguous and ending in Z, matching what the API and the cloud consoles
// show.
func useUTC() { time.Local = time.UTC }

// run executes the root command and returns the process exit code, keeping
// main() a thin shim that stays testable through the osExit seam.
func run() int {
	useUTC()
	if err := cli.NewRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
