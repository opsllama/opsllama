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
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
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

var (
	// kubeNsRe replaces the namespace value in namespaced API paths.
	kubeNsRe = regexp.MustCompile(`(/namespaces/)[^/]+`)
	// kubeNameRe replaces the object name after a namespaced resource type.
	kubeNameRe = regexp.MustCompile(`(/namespaces/[^/]+/[^/]+/)[^/]+`)
	// kubeAPINameRe replaces object names in cluster-scoped /api paths.
	kubeAPINameRe = regexp.MustCompile(`(/api/[^/]+/[^/]+/)[^/]+`)
	// kubeAPIsNameRe replaces object names in cluster-scoped /apis paths.
	kubeAPIsNameRe = regexp.MustCompile(`(/apis/[^/]+/[^/]+/[^/]+/)[^/]+`)
)

// templateKubePath replaces namespace values and object names in Kubernetes API
// URL paths with placeholders to prevent workload identifiers from appearing in
// span attributes. Query parameters are never included.
func templateKubePath(path string) string {
	if strings.Contains(path, "/namespaces/") {
		path = kubeNsRe.ReplaceAllString(path, "${1}{namespace}")
		path = kubeNameRe.ReplaceAllString(path, "${1}{name}")
	} else {
		path = kubeAPINameRe.ReplaceAllString(path, "${1}{name}")
		path = kubeAPIsNameRe.ReplaceAllString(path, "${1}{name}")
	}
	return path
}

// kubeTracingTransport is an http.RoundTripper that emits OTel child spans for
// each Kubernetes API call. Namespace values and object names are replaced with
// placeholders before being recorded as span attributes, and W3C trace context
// is propagated via request headers.
type kubeTracingTransport struct {
	inner http.RoundTripper
}

func (t *kubeTracingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	safePath := templateKubePath(req.URL.Path)
	hostname := req.URL.Hostname()
	host := hostname
	if p := req.URL.Port(); p != "" {
		host = net.JoinHostPort(hostname, p)
	}
	safeURL := req.URL.Scheme + "://" + host + safePath
	ctx, span := otel.Tracer("opsllama/clients").Start(req.Context(), req.Method+" "+safePath,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("http.method", req.Method),
			attribute.String("http.url", safeURL),
		),
	)

	req = req.Clone(ctx)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := t.inner.RoundTrip(req)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		span.End()
		return nil, err
	}
	span.SetAttributes(attribute.Int("http.status_code", resp.StatusCode))
	if resp.StatusCode >= http.StatusInternalServerError {
		span.SetStatus(codes.Error, http.StatusText(resp.StatusCode))
	}
	resp.Body = &spanBody{ReadCloser: resp.Body, span: span}
	return resp, nil
}

// spanBody wraps the response body and ends the tracing span on Close so that
// span duration covers the full body read, and body-read errors are recorded.
type spanBody struct {
	io.ReadCloser
	span trace.Span
}

func (b *spanBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		b.span.RecordError(err)
		b.span.SetStatus(codes.Error, err.Error())
	}
	return n, err
}

func (b *spanBody) Close() error {
	err := b.ReadCloser.Close()
	if err != nil {
		b.span.RecordError(err)
		b.span.SetStatus(codes.Error, err.Error())
	}
	b.span.End()
	return err
}

func buildClients(restCfg *rest.Config) (*KubeClients, error) {
	restCfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		return &kubeTracingTransport{inner: rt}
	}

	kube, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("kube: create clientset: %w", err)
	}
	metrics, err := metricsclient.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("kube: create metrics clientset: %w", err)
	}
	dyn, err := dynamic.NewForConfig(restCfg)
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
