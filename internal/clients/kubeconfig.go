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

package clients

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const (
	eksClusterIDHeader = "x-k8s-aws-id"
	eksPresignScheme   = "k8s-aws-v1." // bearer scheme prefix for EKS presigned STS tokens
)

// KubeClients bundles the Kubernetes clientsets for a single cluster.
type KubeClients struct {
	Kube    kubernetes.Interface
	Metrics metricsclient.Interface
	Dynamic dynamic.Interface
}

// NewKubeClientsFromEKS builds Kubernetes clients from an EKS DescribeCluster
// result using an in-process STS presign token generated with the same AWS
// SDK v2 config that was used for DescribeCluster. This ensures --profile and
// --region are honoured consistently for both discovery and authentication.
// No kubeconfig exec plugins are invoked.
func NewKubeClientsFromEKS(ctx context.Context, cluster *eksTypes.Cluster, awsClients *AWSClients) (*KubeClients, error) {
	if awsClients == nil {
		return nil, fmt.Errorf("kube: AWS clients required for EKS authentication")
	}
	if cluster.Endpoint == nil || cluster.CertificateAuthority == nil {
		return nil, fmt.Errorf("kube: cluster %q missing endpoint or certificate authority", safeStr(cluster.Name))
	}

	caData, err := base64.StdEncoding.DecodeString(safeStr(cluster.CertificateAuthority.Data))
	if err != nil {
		return nil, fmt.Errorf("kube: decode CA for cluster %q: %w", safeStr(cluster.Name), err)
	}

	tok, err := getEKSToken(ctx, awsClients.Config, safeStr(cluster.Name))
	if err != nil {
		return nil, err
	}

	restCfg := &rest.Config{
		Host:        safeStr(cluster.Endpoint),
		BearerToken: tok,
		TLSClientConfig: rest.TLSClientConfig{
			CAData: caData,
		},
	}

	return buildClients(restCfg)
}

// getEKSToken generates a short-lived EKS bearer token by presigning an STS
// GetCallerIdentity request with the x-k8s-aws-id cluster header, using the
// provided aws.Config so the caller's profile and region are honoured.
func getEKSToken(ctx context.Context, cfg aws.Config, clusterName string) (string, error) {
	presigner := sts.NewPresignClient(sts.NewFromConfig(cfg))
	req, err := presigner.PresignGetCallerIdentity(ctx, &sts.GetCallerIdentityInput{},
		func(opts *sts.PresignOptions) {
			opts.ClientOptions = append(opts.ClientOptions, func(o *sts.Options) {
				o.APIOptions = append(o.APIOptions,
					smithyhttp.SetHeaderValue(eksClusterIDHeader, clusterName),
				)
			})
		},
	)
	if err != nil {
		return "", fmt.Errorf("kube: presign EKS token for cluster %q: %w", clusterName, err)
	}
	return eksPresignScheme + base64.RawURLEncoding.EncodeToString([]byte(req.URL)), nil
}

// NewKubeClientsFromKubeconfig builds Kubernetes clients from an existing
// kubeconfig, enforcing safety rules: no exec plugins, no auth-provider,
// no proxy-url.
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
			return fmt.Errorf("kube: user %q uses exec plugin which is not allowed; use --cluster/--region instead", name)
		}
		if authInfo.AuthProvider != nil {
			return fmt.Errorf("kube: user %q uses deprecated auth-provider which is not allowed; use --cluster/--region instead", name)
		}
	}
	for name, cluster := range cfg.Clusters {
		if cluster.ProxyURL != "" {
			return fmt.Errorf("kube: cluster %q specifies proxy-url which is not supported; remove it or use direct access", name)
		}
	}
	return nil
}

// kubeTracingTransport is an http.RoundTripper that emits OTel child spans for
// each Kubernetes API call. Query parameters are omitted from the recorded URL;
// note that the path itself may contain resource names.
type kubeTracingTransport struct {
	inner http.RoundTripper
}

func (t *kubeTracingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	route := normalizeKubePath(req.URL.Path)
	host := req.URL.Hostname()
	if p := req.URL.Port(); p != "" {
		host = net.JoinHostPort(host, p)
	}
	ctx, span := otel.Tracer("opsllama/clients").Start(req.Context(), req.Method+" "+route,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("http.request.method", req.Method),
			attribute.String("url.full", req.URL.Scheme+"://"+host+route),
		),
	)
	defer span.End()

	req = req.Clone(ctx)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := t.inner.RoundTrip(req)
	if err != nil {
		span.RecordError(err)
		return nil, err
	}
	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	return resp, nil
}

// normalizeKubePath replaces variable path segments (namespace values and resource
// names) with low-cardinality placeholders so OTel span names stay aggregatable.
// /api/v1/namespaces/default/pods/my-pod-123 → /api/v1/namespaces/{namespace}/pods/{name}
func normalizeKubePath(path string) string {
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	var prefix int
	switch {
	case len(segs) > 0 && segs[0] == "api":
		prefix = 2
	case len(segs) > 0 && segs[0] == "apis":
		prefix = 3
	default:
		return path
	}
	if len(segs) <= prefix {
		return path
	}
	rest := segs[prefix:]
	if rest[0] == "namespaces" && len(rest) > 1 {
		rest[1] = "{namespace}"
		if len(rest) > 3 {
			rest[3] = "{name}"
		}
	} else if len(rest) > 1 {
		rest[1] = "{name}"
	}
	return "/" + strings.Join(segs, "/")
}

func buildClients(restCfg *rest.Config) (*KubeClients, error) {
	cfg := *restCfg
	prev := cfg.WrapTransport
	cfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		if prev != nil {
			rt = prev(rt)
		}
		return &kubeTracingTransport{inner: rt}
	}

	kube, err := kubernetes.NewForConfig(&cfg)
	if err != nil {
		return nil, fmt.Errorf("kube: create clientset: %w", err)
	}
	metrics, err := metricsclient.NewForConfig(&cfg)
	if err != nil {
		return nil, fmt.Errorf("kube: create metrics clientset: %w", err)
	}
	dyn, err := dynamic.NewForConfig(&cfg)
	if err != nil {
		return nil, fmt.Errorf("kube: create dynamic client: %w", err)
	}
	return &KubeClients{Kube: kube, Metrics: metrics, Dynamic: dyn}, nil
}

func safeStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
