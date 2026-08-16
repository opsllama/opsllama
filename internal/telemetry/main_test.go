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

package telemetry

import (
	"testing"

	"go.uber.org/goleak"
)

// TestMain fails the package if a test leaves a goroutine running.
//
// This package spawns goroutines in tests and nothing verified they exited: a
// test server goroutine here slept 30s past the end of its test, overlapping
// every test that ran after it, and no check caught it.
//
// The ignored entries are background workers owned by the OTel SDK and gRPC,
// started by provider/connection construction and only stopped by a full
// Shutdown that these Setup tests do not perform. Each names a specific
// library-owned function.
//
// Deliberately NOT ignored: internal/poll.runtime_pollWait. Every goroutine
// blocked on a socket read, dial or accept has that same top function, so
// ignoring it would exempt any network-blocked test-owned leak — the most
// likely kind in a package full of test servers, and the same class as the 30s
// sleeper above. The package's own listener helpers used to leak that way; they
// now close their connections at cleanup (see connTracker in grpc_proxy_test.go)
// so this guard can stay strict rather than being widened to accommodate them.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m,
		goleak.IgnoreTopFunction("go.opentelemetry.io/otel/sdk/log.(*BatchProcessor).poll.func1"),
		goleak.IgnoreTopFunction("go.opentelemetry.io/otel/sdk/log.exportSync.func1"),
		goleak.IgnoreTopFunction("go.opentelemetry.io/otel/sdk/metric.(*PeriodicReader).run"),
		goleak.IgnoreTopFunction("go.opentelemetry.io/otel/sdk/trace.(*batchSpanProcessor).processQueue"),
		goleak.IgnoreTopFunction("google.golang.org/grpc/internal/grpcsync.(*CallbackSerializer).run"),
	)
}
