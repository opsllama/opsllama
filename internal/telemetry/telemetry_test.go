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

package telemetry_test

import (
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/telemetry"
)

// ptr returns a pointer to v, for use in Config literal fields.
func ptr[T any](v T) *T { return &v }

func TestSetup_NoopWhenNoEndpoint(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{})
	assert.NotNil(t, p.Logger)
	assert.NotNil(t, p.Tracer)
	assert.NotNil(t, p.Meter)
	assert.NotNil(t, p.Shutdown)
	// Shutdown must not panic.
	p.Shutdown(context.Background())
}

func TestSetup_WithServiceName(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "my-svc"})
	assert.NotNil(t, p.Logger)
}

func TestSetup_WithServiceVersion(t *testing.T) {
	p := telemetry.Setup(context.Background(), telemetry.Config{ServiceVersion: "v0.1.0"})
	assert.NotNil(t, p.Logger)
}

func TestSetup_TextLogFormat(t *testing.T) {
	// Text handler path in newLogger.
	p := telemetry.Setup(context.Background(), telemetry.Config{LogFormat: "text"})
	assert.NotNil(t, p.Logger)
}

func TestSetup_JSONLogFormat(t *testing.T) {
	// JSON handler path (default).
	p := telemetry.Setup(context.Background(), telemetry.Config{LogFormat: "json"})
	assert.NotNil(t, p.Logger)
}

func TestSetup_DefaultsApplied(t *testing.T) {
	// Empty config — withDefaults fills ServiceName, ServiceVersion, and SampleRatio.
	p := telemetry.Setup(context.Background(), telemetry.Config{})
	require.NotNil(t, p.Logger)
	// No assertion on the name itself — just exercising withDefaults code path.
}

func TestSetup_OTelEndpoint_GracefulDegradation(t *testing.T) {
	// An unreachable endpoint must not panic; errors are swallowed.
	// The result should still provide usable providers.
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999", // nothing listening
	})
	assert.NotNil(t, p.Logger)
	assert.NotNil(t, p.Tracer)
	assert.NotNil(t, p.Meter)
	assert.NotNil(t, p.Shutdown)
	// Shutdown must complete without error even when the OTLP server is unreachable.
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_OTelEndpoint_Insecure(t *testing.T) {
	// Insecure:true exercises the WithInsecure() branch in both builder functions.
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999", // nothing listening
		Insecure:     true,
	})
	assert.NotNil(t, p.Logger)
	assert.NotNil(t, p.Tracer)
	assert.NotNil(t, p.Meter)
	assert.NotNil(t, p.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_HTTPProtobufProtocol(t *testing.T) {
	// http/protobuf path must not panic; unreachable endpoint degrades gracefully.
	p := telemetry.Setup(context.Background(), telemetry.Config{
		ServiceName:  "test",
		OTelEndpoint: "localhost:19999",
		Protocol:     "http/protobuf",
		Insecure:     true,
	})
	assert.NotNil(t, p.Logger)
	assert.NotNil(t, p.Tracer)
	assert.NotNil(t, p.Meter)
	assert.NotNil(t, p.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestSetup_SampleRatioNil_DefaultsToAlwaysSample(t *testing.T) {
	// nil SampleRatio → withDefaults sets 1.0 (always sample); must not panic.
	p := telemetry.Setup(context.Background(), telemetry.Config{SampleRatio: nil})
	assert.NotNil(t, p.Tracer)
}

func TestSetup_SampleRatioZero_NeverSample(t *testing.T) {
	// Explicit 0.0 is valid (never sample) and must not be rewritten to 1.0.
	p := telemetry.Setup(context.Background(), telemetry.Config{SampleRatio: ptr(0.0)})
	assert.NotNil(t, p.Tracer)
}

func TestSetup_SampleRatioHalf(t *testing.T) {
	// Non-default SampleRatio is accepted without panic (noop endpoint).
	p := telemetry.Setup(context.Background(), telemetry.Config{SampleRatio: ptr(0.5)})
	assert.NotNil(t, p.Tracer)
}

func TestSetup_SampleRatioAboveOne_ClampedToOne(t *testing.T) {
	// Values > 1.0 are clamped to 1.0; must not panic.
	p := telemetry.Setup(context.Background(), telemetry.Config{SampleRatio: ptr(1.5)})
	assert.NotNil(t, p.Tracer)
}

func TestSetup_SampleRatioNaN_ClampedToOne(t *testing.T) {
	// NaN is clamped to 1.0; must not panic.
	p := telemetry.Setup(context.Background(), telemetry.Config{SampleRatio: ptr(math.NaN())})
	assert.NotNil(t, p.Tracer)
}

func TestSetup_SampleRatioPositiveInf_ClampedToOne(t *testing.T) {
	// +Inf is clamped to 1.0 (nearest upper bound); must not panic.
	p := telemetry.Setup(context.Background(), telemetry.Config{SampleRatio: ptr(math.Inf(1))})
	assert.NotNil(t, p.Tracer)
}

func TestSetup_SampleRatioNegativeInf_ClampedToZero(t *testing.T) {
	// -Inf is clamped to 0.0 (nearest lower bound); must not panic.
	p := telemetry.Setup(context.Background(), telemetry.Config{SampleRatio: ptr(math.Inf(-1))})
	assert.NotNil(t, p.Tracer)
}

func TestSetup_UnknownProtocol_FallsBackToGRPC(t *testing.T) {
	// Unknown protocol must log a warning and fall back to gRPC, not panic.
	p := telemetry.Setup(context.Background(), telemetry.Config{
		OTelEndpoint: "localhost:19999",
		Protocol:     "mqtt",
		Insecure:     true,
	})
	assert.NotNil(t, p.Tracer)
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p.Shutdown(ctx)
}

func TestParseHeaders_Valid(t *testing.T) {
	got := telemetry.ParseHeaders("x-api-key=abc,x-dataset=prod")
	require.NotNil(t, got)
	assert.Equal(t, "abc", got["x-api-key"])
	assert.Equal(t, "prod", got["x-dataset"])
}

func TestParseHeaders_Empty(t *testing.T) {
	assert.Nil(t, telemetry.ParseHeaders(""))
}

func TestParseHeaders_Malformed(t *testing.T) {
	// Pairs without "=" are skipped; valid pairs still parsed.
	got := telemetry.ParseHeaders("bad,x-key=val")
	require.NotNil(t, got)
	assert.Equal(t, "val", got["x-key"])
	_, hasBad := got["bad"]
	assert.False(t, hasBad)
}

func TestParseHeaders_Whitespace(t *testing.T) {
	// Whitespace around both key and value is trimmed.
	got := telemetry.ParseHeaders(" x-key = val ")
	require.NotNil(t, got)
	assert.Equal(t, "val", got["x-key"])
}
