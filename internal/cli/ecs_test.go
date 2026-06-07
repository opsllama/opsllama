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
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/config"
	"github.com/devops-thiago/opsllama/internal/telemetry"
	"github.com/devops-thiago/opsllama/internal/testfakes"
)

// TestInitRunContext_ECSStandalone_BuildsClient covers the kubeconfig
// path where --enable-ecs forces a standalone AWS client to be built
// (connectKubernetes returns no AWS client on the kubeconfig path).
func TestInitRunContext_ECSStandalone_BuildsClient(t *testing.T) {
	fakeSrv := testfakes.NewFakeOllamaServer(t, nil)
	t.Setenv("OLLAMA_HOST", fakeSrv.URL)

	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))
	t.Setenv("HOME", dir)

	orig := newAWSClients
	t.Cleanup(func() { newAWSClients = orig })
	var called bool
	newAWSClients = func(_ context.Context, _, _, _ string) (*clients.AWSClients, error) {
		called = true
		return &clients.AWSClients{}, nil
	}

	cfg := &config.Config{
		Model:      "test-model",
		OllamaHost: fakeSrv.URL,
		Kubeconfig: kf,
		Region:     "us-east-1",
		EnableECS:  true,
	}
	cfg.ApplyBudgetDefaults()

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	rc, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.NoError(t, err)
	require.NotNil(t, rc)
	assert.True(t, called, "newAWSClients must be called to build the standalone ECS client")
}

// TestInitRunContext_ECSStandalone_Error covers the error branch when
// building the standalone AWS client fails.
func TestInitRunContext_ECSStandalone_Error(t *testing.T) {
	fakeSrv := testfakes.NewFakeOllamaServer(t, nil)
	t.Setenv("OLLAMA_HOST", fakeSrv.URL)

	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))
	t.Setenv("HOME", dir)

	orig := newAWSClients
	t.Cleanup(func() { newAWSClients = orig })
	newAWSClients = func(_ context.Context, _, _, _ string) (*clients.AWSClients, error) {
		return nil, errors.New("no credentials")
	}

	cfg := &config.Config{
		Model:      "test-model",
		OllamaHost: fakeSrv.URL,
		Kubeconfig: kf,
		Region:     "us-east-1",
		EnableECS:  true,
	}
	cfg.ApplyBudgetDefaults()

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	_, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "aws:")
}

// TestInitRunContext_AWSStandalone_BothEnabledError covers the error branch when
// both CloudWatch and ECS are enabled, and building the client fails.
func TestInitRunContext_AWSStandalone_BothEnabledError(t *testing.T) {
	fakeSrv := testfakes.NewFakeOllamaServer(t, nil)
	t.Setenv("OLLAMA_HOST", fakeSrv.URL)

	dir := t.TempDir()
	kf := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kf, []byte(validKubeconfigYAML), 0o600))
	t.Setenv("HOME", dir)

	orig := newAWSClients
	t.Cleanup(func() { newAWSClients = orig })
	newAWSClients = func(_ context.Context, _, _, _ string) (*clients.AWSClients, error) {
		return nil, errors.New("no credentials")
	}

	cfg := &config.Config{
		Model:            "test-model",
		OllamaHost:       fakeSrv.URL,
		Kubeconfig:       kf,
		Region:           "us-east-1",
		EnableCloudWatch: true,
		EnableECS:        true,
	}
	cfg.ApplyBudgetDefaults()

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	_, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "aws:")
}
