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
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/config"
)

// connectKubernetes resolves the target Kubernetes API client according to the
// flags: --cluster picks the EKS path; --kubeconfig/--context picks the local
// path. Specifying both is rejected as ambiguous.
func connectKubernetes(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*clients.KubeClients, *clients.AWSClients, error) {
	hasEKS := cfg.Cluster != ""
	hasKubeconfig := cfg.Kubeconfig != "" || cfg.KubeContext != ""

	if hasEKS && hasKubeconfig {
		return nil, nil, fmt.Errorf("ambiguous target: --cluster and --kubeconfig/--context are mutually exclusive; use one or the other")
	}
	if hasEKS {
		return connectViaEKS(ctx, cfg, logger)
	}
	kc, err := connectViaKubeconfig(cfg, logger)
	return kc, nil, err
}

func connectViaEKS(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*clients.KubeClients, *clients.AWSClients, error) {
	logger.Info("connecting via EKS", "cluster", cfg.Cluster, "region", cfg.Region)
	awsClients, err := clients.NewAWSClients(ctx, cfg.Profile, cfg.Region)
	if err != nil {
		return nil, nil, err
	}
	eksCluster, err := awsClients.DescribeCluster(ctx, cfg.Cluster)
	if err != nil {
		return nil, nil, err
	}
	kubeClients, err := clients.NewKubeClientsFromEKS(ctx, eksCluster, awsClients)
	if err != nil {
		return nil, nil, fmt.Errorf("kubernetes via eks: %w", err)
	}
	logger.Info("Kubernetes connected via EKS", "cluster", cfg.Cluster)
	return kubeClients, awsClients, nil
}

func connectViaKubeconfig(cfg *config.Config, logger *slog.Logger) (*clients.KubeClients, error) {
	kubeconfigPath := cfg.Kubeconfig
	if kubeconfigPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("kubernetes: cannot determine home directory for default kubeconfig: %w", err)
		}
		kubeconfigPath = filepath.Join(home, ".kube", "config")
	}
	kubeCtx := cfg.KubeContext
	logger.Info("connecting via kubeconfig", "path", kubeconfigPath)
	kubeClients, err := clients.NewKubeClientsFromKubeconfig(kubeconfigPath, kubeCtx)
	if err != nil {
		return nil, fmt.Errorf("kubernetes: %w", err)
	}
	logger.Info("Kubernetes connected via kubeconfig")
	return kubeClients, nil
}
