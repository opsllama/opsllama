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
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/config"
)

// newAWSClients is the constructor used to build AWS clients for the EKS path.
// It is a package variable so tests can inject a stub that returns a controlled
// EKS client without reaching the AWS SDK or the network.
var newAWSClients = clients.NewAWSClients

// connectKubernetes resolves Kubernetes API clients according to the flags:
// --cluster (comma-separated) picks the EKS path; --kubeconfig/--context picks
// the local path. Specifying both is rejected as ambiguous.
//
// Returns a map of cluster name → KubeClients. For EKS runs the key is the
// cluster name; for kubeconfig runs the single entry uses key "" (empty string).
func connectKubernetes(ctx context.Context, cfg *config.Config, logger *slog.Logger) (map[string]*clients.KubeClients, *clients.AWSClients, error) {
	hasEKS := cfg.Cluster != ""
	hasKubeconfig := cfg.Kubeconfig != "" || cfg.KubeContext != ""

	if hasEKS && hasKubeconfig {
		return nil, nil, errors.New("ambiguous target: --cluster and --kubeconfig/--context are mutually exclusive; use one or the other")
	}
	if hasEKS {
		return connectViaEKS(ctx, cfg, logger)
	}
	kc, err := connectViaKubeconfig(cfg, logger)
	if err != nil {
		return nil, nil, err
	}
	return map[string]*clients.KubeClients{"": kc}, nil, nil
}

func connectViaEKS(ctx context.Context, cfg *config.Config, logger *slog.Logger) (map[string]*clients.KubeClients, *clients.AWSClients, error) {
	// cfg.Clusters is populated by config.Load via parseClusters. Guard against
	// callers that construct config.Config directly (e.g. tests) without going
	// through Load, so the loop always has at least one entry.
	clusters := cfg.Clusters
	if len(clusters) == 0 && cfg.Cluster != "" {
		clusters = []string{cfg.Cluster}
	}
	logger.Info("connecting via EKS", "clusters", clusters, "region", cfg.Region)
	awsClients, err := newAWSClients(ctx, cfg.Profile, cfg.Region, cfg.ProxyURL)
	if err != nil {
		return nil, nil, err
	}
	all := make(map[string]*clients.KubeClients, len(clusters))
	for _, name := range clusters {
		eksCluster, err := awsClients.DescribeCluster(ctx, name)
		if err != nil {
			return nil, nil, fmt.Errorf("connect cluster %q: %w", name, err)
		}
		kubeClients, err := clients.NewKubeClientsFromEKS(ctx, eksCluster, awsClients)
		if err != nil {
			return nil, nil, fmt.Errorf("kubernetes via eks (cluster %q): %w", name, err)
		}
		logger.Info("Kubernetes connected via EKS", "cluster", name)
		all[name] = kubeClients
	}
	return all, awsClients, nil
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
