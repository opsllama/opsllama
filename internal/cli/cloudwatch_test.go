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

// TestInitRunContext_CloudWatchStandalone_BuildsClient covers the kubeconfig
// path where --enable-cloudwatch forces a standalone AWS client to be built
// (connectKubernetes returns no AWS client on the kubeconfig path).
func TestInitRunContext_CloudWatchStandalone_BuildsClient(t *testing.T) {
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
		Model:            "test-model",
		OllamaHost:       fakeSrv.URL,
		Kubeconfig:       kf,
		Region:           "us-east-1",
		EnableCloudWatch: true,
	}
	cfg.ApplyBudgetDefaults()

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	rc, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.NoError(t, err)
	require.NotNil(t, rc)
	assert.True(t, called, "newAWSClients must be called to build the standalone CloudWatch client")
}

// TestInitRunContext_RDSStandalone_BuildsClient covers the kubeconfig path where
// --enable-rds (without --enable-cloudwatch) forces a standalone AWS client to be
// built, since RDS metric tools read through CloudWatch.
func TestInitRunContext_RDSStandalone_BuildsClient(t *testing.T) {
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
		EnableRDS:  true,
	}
	cfg.ApplyBudgetDefaults()

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	rc, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.NoError(t, err)
	require.NotNil(t, rc)
	assert.True(t, called, "newAWSClients must be called to build the standalone AWS client for RDS")
}

// TestInitRunContext_CloudWatchStandalone_Error covers the error branch when
// building the standalone AWS client fails.
func TestInitRunContext_CloudWatchStandalone_Error(t *testing.T) {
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
	}
	cfg.ApplyBudgetDefaults()

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	_, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "aws:")
}

// TestInitRunContext_SQSStandalone_BuildsClient covers the kubeconfig path where
// --enable-sqs forces a standalone AWS client to be built (which also provides
// the CloudWatch client the SQS metric tools share).
func TestInitRunContext_SQSStandalone_BuildsClient(t *testing.T) {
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
		EnableSQS:  true,
	}
	cfg.ApplyBudgetDefaults()

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	rc, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.NoError(t, err)
	require.NotNil(t, rc)
	assert.True(t, called, "newAWSClients must be called to build the standalone SQS client")
}

// TestInitRunContext_ElastiCacheStandalone_BuildsClient covers the kubeconfig
// path where --enable-elasticache forces a standalone AWS client to be built
// (which also provides the CloudWatch client the ElastiCache metric tools share).
func TestInitRunContext_ElastiCacheStandalone_BuildsClient(t *testing.T) {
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
		Model:             "test-model",
		OllamaHost:        fakeSrv.URL,
		Kubeconfig:        kf,
		Region:            "us-east-1",
		EnableElastiCache: true,
	}
	cfg.ApplyBudgetDefaults()

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	rc, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.NoError(t, err)
	require.NotNil(t, rc)
	assert.True(t, called, "newAWSClients must be called to build the standalone ElastiCache client")
}

// TestInitRunContext_EC2Standalone_BuildsClient covers the kubeconfig path where
// --enable-ec2 forces a standalone AWS client to be built (which also provides
// the CloudWatch client the EC2 metric tool shares).
func TestInitRunContext_EC2Standalone_BuildsClient(t *testing.T) {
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
		EnableEC2:  true,
	}
	cfg.ApplyBudgetDefaults()

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	rc, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.NoError(t, err)
	require.NotNil(t, rc)
	assert.True(t, called, "newAWSClients must be called to build the standalone EC2 client")
}

// TestInitRunContext_OpenSearchStandalone_BuildsClient covers the kubeconfig path
// where --enable-opensearch forces a standalone AWS client to be built (which also
// provides the CloudWatch client the capacity metric tool shares).
func TestInitRunContext_OpenSearchStandalone_BuildsClient(t *testing.T) {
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
		Model:            "test-model",
		OllamaHost:       fakeSrv.URL,
		Kubeconfig:       kf,
		Region:           "us-east-1",
		EnableOpenSearch: true,
	}
	cfg.ApplyBudgetDefaults()

	tel := telemetry.Setup(context.Background(), telemetry.Config{ServiceName: "test"})
	defer tel.Shutdown(context.Background())

	rc, err := initRunContext(context.Background(), cfg, "test-run", nil, tel, slog.Default())
	require.NoError(t, err)
	require.NotNil(t, rc)
	assert.True(t, called, "newAWSClients must be called to build the standalone OpenSearch client")
}
