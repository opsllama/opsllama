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
	"sort"
	"time"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	"github.com/opsllama/opsllama/internal/clients"
	"github.com/opsllama/opsllama/internal/config"
)

// newAWSClients is the constructor used to build AWS clients for the EKS path.
// It is a package variable so tests can inject a stub that returns a controlled
// EKS client without reaching the AWS SDK or the network.
var newAWSClients = clients.NewAWSClients

// newInClusterKubeClients builds Kubernetes clients from the in-cluster
// ServiceAccount environment. Overridden in unit tests.
var newInClusterKubeClients = clients.NewKubeClientsInCluster

// connectKubernetes resolves Kubernetes API clients according to the flags:
// --cluster (comma-separated) picks the EKS path; --kubeconfig/--context picks
// the local path; when neither is set it tries the in-cluster ServiceAccount
// first and falls back to the default kubeconfig outside a cluster.
//
// Returns a map of cluster name → KubeClients. For EKS runs the key is the
// cluster name; for kubeconfig/in-cluster runs the single entry uses key "".
func connectKubernetes(ctx context.Context, cfg *config.Config, logger *slog.Logger) (map[string]*clients.KubeClients, *clients.AWSClients, error) {
	all, awsClients, err := resolveKubernetes(ctx, cfg, logger)
	if err != nil {
		return nil, nil, err
	}
	if err := verifyKubeAuth(ctx, all, logger); err != nil {
		return nil, nil, err
	}
	return all, awsClients, nil
}

// kubeAuthCheckTimeout bounds the authentication check made right after
// connecting, so an unreachable API server does not stall startup.
const kubeAuthCheckTimeout = 15 * time.Second

// verifyKubeAuth makes one cheap authenticated request per cluster (list one
// namespace) so a rejected identity stops the run before any model turn is
// spent. /version alone is not enough: most clusters serve it to anonymous
// users. A 403 still proves the identity was authenticated, so only a 401
// fails; other errors are logged and left for the tools to report.
func verifyKubeAuth(ctx context.Context, all map[string]*clients.KubeClients, logger *slog.Logger) error {
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		kc := all[name]
		if kc == nil || kc.Kube == nil {
			continue
		}
		checkCtx, cancel := context.WithTimeout(ctx, kubeAuthCheckTimeout)
		_, err := kc.Kube.CoreV1().Namespaces().List(checkCtx, metav1.ListOptions{Limit: 1})
		cancel()
		label := name
		if label == "" {
			label = "current context"
		}
		switch {
		case err == nil, k8serrors.IsForbidden(err):
			logger.Debug("Kubernetes authentication verified", "cluster", label)
		case k8serrors.IsUnauthorized(err):
			return fmt.Errorf("kubernetes authentication failed for %s (HTTP 401 Unauthorized): the API server did not accept the credentials. "+
				"For --cluster, check that the AWS identity has an EKS access entry or aws-auth mapping for this cluster; "+
				"for a kubeconfig, check its user credentials. RBAC changes do not fix a 401", label)
		default:
			logger.Warn("could not verify Kubernetes authentication", "cluster", label, "error", err)
		}
	}
	return nil
}

func resolveKubernetes(ctx context.Context, cfg *config.Config, logger *slog.Logger) (map[string]*clients.KubeClients, *clients.AWSClients, error) {
	hasEKS := cfg.Cluster != ""
	hasKubeconfig := cfg.Kubeconfig != "" || cfg.KubeContext != ""

	if hasEKS && hasKubeconfig {
		return nil, nil, errors.New("ambiguous target: --cluster and --kubeconfig/--context are mutually exclusive; use one or the other")
	}
	if hasEKS {
		return connectViaEKS(ctx, cfg, logger)
	}
	if !hasKubeconfig {
		kc, err := newInClusterKubeClients()
		if err == nil {
			logger.Info("Kubernetes connected via in-cluster service account")
			return map[string]*clients.KubeClients{"": kc}, nil, nil
		}
		if !errors.Is(err, rest.ErrNotInCluster) {
			return nil, nil, fmt.Errorf("kubernetes (in-cluster): %w", err)
		}
	}
	kc, err := connectViaKubeconfig(ctx, cfg, logger)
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

func connectViaKubeconfig(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*clients.KubeClients, error) {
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
	kubeClients, err := clients.NewKubeClientsFromKubeconfig(ctx, kubeconfigPath, kubeCtx, cfg.ProxyURL)
	if err != nil {
		return nil, fmt.Errorf("kubernetes: %w", err)
	}
	logger.Info("Kubernetes connected via kubeconfig")
	return kubeClients, nil
}
