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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/telemetry"
)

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
	// Empty config — withDefaults fills ServiceName and ServiceVersion.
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
