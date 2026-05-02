package clients

import (
	"context"
	"encoding/base64"
	"fmt"

	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	ekstoken "sigs.k8s.io/aws-iam-authenticator/pkg/token"

	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// KubeClients bundles the Kubernetes clientsets for a single cluster.
type KubeClients struct {
	Kube    kubernetes.Interface
	Metrics metricsclient.Interface
}

// NewKubeClientsFromEKS builds Kubernetes clients from an EKS DescribeCluster
// result using in-process token generation via aws-iam-authenticator.
// No kubeconfig exec plugins are invoked.
func NewKubeClientsFromEKS(ctx context.Context, cluster *eksTypes.Cluster, awsClients *AWSClients) (*KubeClients, error) {
	if cluster.Endpoint == nil || cluster.CertificateAuthority == nil {
		return nil, fmt.Errorf("kube: cluster %q missing endpoint or certificate authority", safeStr(cluster.Name))
	}

	caData, err := base64.StdEncoding.DecodeString(safeStr(cluster.CertificateAuthority.Data))
	if err != nil {
		return nil, fmt.Errorf("kube: decode CA for cluster %q: %w", safeStr(cluster.Name), err)
	}

	// Generate a short-lived EKS bearer token in-process.
	gen, err := ekstoken.NewGenerator(false, false)
	if err != nil {
		return nil, fmt.Errorf("kube: create token generator: %w", err)
	}
	tok, err := gen.GetWithOptions(ctx, &ekstoken.GetTokenOptions{
		ClusterID:     safeStr(cluster.Name),
		AssumeRoleARN: "",
	})
	if err != nil {
		return nil, fmt.Errorf("kube: get EKS token for cluster %q: %w", safeStr(cluster.Name), err)
	}

	restCfg := &rest.Config{
		Host:        safeStr(cluster.Endpoint),
		BearerToken: tok.Token,
		TLSClientConfig: rest.TLSClientConfig{
			CAData: caData,
		},
	}

	return buildClients(restCfg)
}

// NewKubeClientsFromKubeconfig builds Kubernetes clients from an existing
// kubeconfig, enforcing MVP safety rules: no exec plugins, no auth-provider,
// no unknown proxy-url.
func NewKubeClientsFromKubeconfig(kubeconfigPath, contextName string) (*KubeClients, error) {
	loader := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: kubeconfigPath},
		&clientcmd.ConfigOverrides{CurrentContext: contextName},
	)

	rawCfg, err := loader.RawConfig()
	if err != nil {
		return nil, fmt.Errorf("kube: load kubeconfig: %w", err)
	}
	if err := validateKubeconfig(&rawCfg); err != nil {
		return nil, err
	}

	restCfg, err := loader.ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kube: build rest config: %w", err)
	}

	return buildClients(restCfg)
}

// validateKubeconfig rejects unsafe authentication modes.
func validateKubeconfig(cfg *clientcmdapi.Config) error {
	for name, authInfo := range cfg.AuthInfos {
		if authInfo.Exec != nil {
			return fmt.Errorf("kube: context %q uses exec plugin which is not allowed; use --cluster/--region instead", name)
		}
		if authInfo.AuthProvider != nil {
			return fmt.Errorf("kube: context %q uses deprecated auth-provider which is not allowed; use --cluster/--region instead", name)
		}
	}
	for name, cluster := range cfg.Clusters {
		if cluster.ProxyURL != "" {
			return fmt.Errorf("kube: cluster %q specifies proxy-url which is not allowed in MVP; remove it or use direct access", name)
		}
	}
	return nil
}

func buildClients(restCfg *rest.Config) (*KubeClients, error) {
	kube, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("kube: create clientset: %w", err)
	}
	metrics, err := metricsclient.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("kube: create metrics clientset: %w", err)
	}
	return &KubeClients{Kube: kube, Metrics: metrics}, nil
}

func safeStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
