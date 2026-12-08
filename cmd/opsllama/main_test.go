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

package main

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestUseUTC_KubernetesTimesRenderWithZ checks that a Kubernetes timestamp
// decoded after useUTC is re-encoded in UTC with a Z suffix, whatever the
// machine's time zone.
func TestUseUTC_KubernetesTimesRenderWithZ(t *testing.T) {
	prev := time.Local
	t.Cleanup(func() { time.Local = prev })
	time.Local = time.FixedZone("UTC-3", -3*60*60)

	useUTC()

	var ts metav1.Time
	if err := json.Unmarshal([]byte(`"2026-12-07T16:57:30Z"`), &ts); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(ts.Time)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(out), `"2026-12-07T16:57:30Z"`; got != want {
		t.Fatalf("encoded time = %s, want %s", got, want)
	}
}

// TestRun_HelpSucceeds runs the root command with --help, which Cobra handles
// by printing usage and returning nil, so run() reports a zero exit code.
func TestRun_HelpSucceeds(t *testing.T) {
	withArgs(t, []string{"opsllama", "--help"})
	if code := run(); code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
}

// TestRun_TooManyArgs trips the root command's Args validator, so run()
// surfaces the error and returns a non-zero exit code.
func TestRun_TooManyArgs(t *testing.T) {
	withArgs(t, []string{"opsllama", "task one", "task two"})
	if run() == 0 {
		t.Fatal("run() = 0, want non-zero for too many arguments")
	}
}

// TestMain_ForwardsRunCode verifies main() forwards run()'s exit code through
// the osExit seam without terminating the test process.
func TestMain_ForwardsRunCode(t *testing.T) {
	withArgs(t, []string{"opsllama", "--help"})

	var got int
	prev := osExit
	osExit = func(code int) { got = code }
	t.Cleanup(func() { osExit = prev })

	main()

	if got != 0 {
		t.Fatalf("main() exit code = %d, want 0", got)
	}
}

// withArgs swaps os.Args for the duration of a test and restores it afterward.
func withArgs(t *testing.T, args []string) {
	t.Helper()
	prev := os.Args
	os.Args = args
	t.Cleanup(func() { os.Args = prev })
}
