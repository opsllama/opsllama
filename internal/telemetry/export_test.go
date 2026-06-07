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
	"context"
	"crypto/tls"
	"net"
	"os"

	"google.golang.org/grpc"
)

// SetChmodFileForTest overrides the log-file chmod implementation so tests can
// exercise the chmod-failure fallback path. It returns a function that restores
// the previous implementation.
func SetChmodFileForTest(fn func(*os.File, os.FileMode) error) func() {
	prev := chmodFile
	chmodFile = fn
	return func() { chmodFile = prev }
}

// SetScrubFnForTest overrides the secret-scrubbing function so tests can
// substitute a counting/marker scrubber and assert how many times each record
// is scrubbed. It returns a function that restores the previous implementation.
func SetScrubFnForTest(fn func(string) string) func() {
	prev := scrubFn
	scrubFn = fn
	return func() { scrubFn = prev }
}

// SetProxyTLSConfigForTest overrides proxyTLSConfig for HTTPS proxy tests.
func SetProxyTLSConfigForTest(fn func(hostname string) *tls.Config) func() {
	prev := proxyTLSConfig
	proxyTLSConfig = fn
	return func() { proxyTLSConfig = prev }
}

// GRPCDialOptionsForTest exposes grpcDialOptions for unit tests.
func GRPCDialOptionsForTest(proxyURL string) ([]grpc.DialOption, error) {
	return grpcDialOptions(proxyURL)
}

// GRPCContextDialerForTest exposes grpcContextDialer for unit tests.
func GRPCContextDialerForTest(proxyURL string) (func(context.Context, string) (net.Conn, error), error) {
	return grpcContextDialer(proxyURL)
}
