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
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	eksTypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"go.opentelemetry.io/otel"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/opsllama/opsllama/internal/sanitize"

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

	// eksPresignExpiresSeconds is sent as X-Amz-Expires. The EKS token
	// verifier rejects a presigned URL without it (it must be 0-900). Neither
	// STS nor the verifier use its value: a presigned GetCallerIdentity URL is
	// accepted until 15 minutes after X-Amz-Date. aws-iam-authenticator, which
	// EKS runs to verify tokens, sends the same 60 and caches each token for
	// 14 minutes (pkg/token/token.go, presignedURLExpiration). If a cached
	// token is ever rejected early, eksBearerTransport regenerates it and
	// retries once, so correctness does not depend on this behavior.
	eksPresignExpiresSeconds = 60
	// eksTokenLifetime is how long a presigned token is accepted.
	eksTokenLifetime = 15 * time.Minute
	// eksTokenRefreshBefore renews the token this long before it expires,
	// leaving margin for clock skew and in-flight requests.
	eksTokenRefreshBefore = 2 * time.Minute
)

// KubeClients bundles the Kubernetes clientsets for a single cluster.
type KubeClients struct {
	ClusterName string
	Kube        kubernetes.Interface
	Metrics     metricsclient.Interface
	Dynamic     dynamic.Interface
	RESTConfig  *rest.Config // a copy of the config used to build clients (may include transport wrappers), retained for tools that need direct REST access (e.g. Helm)
}

// NewKubeClientsFromEKS builds Kubernetes clients from an EKS DescribeCluster
// result using an in-process STS presign token generated with the same AWS
// SDK v2 config that was used for DescribeCluster. This ensures --profile and
// --region are honoured consistently for both discovery and authentication.
// No kubeconfig exec plugins are invoked.
func NewKubeClientsFromEKS(ctx context.Context, cluster *eksTypes.Cluster, awsClients *AWSClients) (*KubeClients, error) {
	if awsClients == nil {
		return nil, errors.New("kube: AWS clients required for EKS authentication")
	}
	if cluster.Endpoint == nil || cluster.CertificateAuthority == nil {
		return nil, fmt.Errorf("kube: cluster %q missing endpoint or certificate authority", safeStr(cluster.Name))
	}

	caData, err := base64.StdEncoding.DecodeString(safeStr(cluster.CertificateAuthority.Data))
	if err != nil {
		return nil, fmt.Errorf("kube: decode CA for cluster %q: %w", safeStr(cluster.Name), err)
	}

	// Generate the first token now so presign failures surface at connect
	// time; later requests renew it before the 15-minute lifetime ends.
	src := newEKSTokenSource(awsClients.Config, safeStr(cluster.Name))
	if _, err := src.token(ctx); err != nil {
		return nil, err
	}

	restCfg := &rest.Config{
		Host: safeStr(cluster.Endpoint),
		TLSClientConfig: rest.TLSClientConfig{
			CAData: caData,
		},
		WrapTransport: func(rt http.RoundTripper) http.RoundTripper {
			return &bearerTransport{src: src, inner: rt}
		},
	}

	kc, err := buildClients(restCfg)
	if err != nil {
		return nil, err
	}
	kc.ClusterName = safeStr(cluster.Name)
	return kc, nil
}

// getEKSToken generates a short-lived EKS bearer token by presigning an STS
// GetCallerIdentity request with the x-k8s-aws-id cluster header, using the
// provided aws.Config so the caller's profile and region are honoured.
func getEKSToken(ctx context.Context, cfg aws.Config, clusterName string) (string, error) {
	presigner := sts.NewPresignClient(sts.NewFromConfig(cfg))
	req, err := presigner.PresignGetCallerIdentity(
		ctx, &sts.GetCallerIdentityInput{},
		func(opts *sts.PresignOptions) {
			opts.ClientOptions = append(opts.ClientOptions, func(o *sts.Options) {
				o.APIOptions = append(
					o.APIOptions,
					smithyhttp.SetHeaderValue(eksClusterIDHeader, clusterName),
					// Hoisted into the query string by the presigner.
					smithyhttp.SetHeaderValue("X-Amz-Expires", strconv.Itoa(eksPresignExpiresSeconds)),
				)
			})
		},
	)
	if err != nil {
		return "", fmt.Errorf("kube: presign EKS token for cluster %q: %w", clusterName, err)
	}
	return eksPresignScheme + base64.RawURLEncoding.EncodeToString([]byte(req.URL)), nil
}

// eksTokenSource caches an EKS bearer token and generates a new one shortly
// before the current one expires, so runs longer than 15 minutes keep
// authenticating.
type eksTokenSource struct {
	cfg         aws.Config
	clusterName string
	now         func() time.Time
	generate    func(ctx context.Context, cfg aws.Config, clusterName string) (string, error)

	mu        sync.Mutex
	cached    string
	refreshAt time.Time
}

func newEKSTokenSource(cfg aws.Config, clusterName string) *eksTokenSource {
	return &eksTokenSource{cfg: cfg, clusterName: clusterName, now: time.Now, generate: getEKSToken}
}

func (s *eksTokenSource) token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.cached != "" && now.Before(s.refreshAt) {
		return s.cached, nil
	}
	tok, err := s.generate(ctx, s.cfg, s.clusterName)
	if err != nil {
		return "", err
	}
	s.cached = tok
	s.refreshAt = now.Add(eksTokenLifetime - eksTokenRefreshBefore)
	return tok, nil
}

// invalidate drops the cached token if it is still tok, so the next call
// generates a new one. Comparing first avoids discarding a token another
// request has already renewed.
func (s *eksTokenSource) invalidate(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached == tok {
		s.cached = ""
	}
}

// bearerTokenSource supplies short-lived bearer tokens for Kubernetes API
// calls and supports invalidating a rejected token so requests retry once.
type bearerTokenSource interface {
	token(ctx context.Context) (string, error)
	invalidate(tok string)
}

// bearerTransport sets the current bearer token on each request that does not
// already carry an Authorization header.
type bearerTransport struct {
	src   bearerTokenSource
	inner http.RoundTripper
}

func (t *bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") != "" {
		return t.inner.RoundTrip(req)
	}
	tok, err := t.src.token(req.Context())
	if err != nil {
		return nil, err
	}
	resp, err := t.send(req, tok)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || !canReplay(req) {
		return resp, err
	}

	// The token was rejected. Regenerate it and retry once; if the new token
	// is rejected too, the 401 is returned and reported as an authentication
	// failure.
	t.src.invalidate(tok)
	fresh, err := t.src.token(req.Context())
	if err != nil || fresh == tok {
		return resp, nil //nolint:nilerr // keep the original 401 when no new token is available
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return t.send(req, fresh)
}

func (t *bearerTransport) send(req *http.Request, tok string) (*http.Response, error) {
	r := req.Clone(req.Context())
	if req.Body != nil && req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		r.Body = body
	}
	r.Header.Set("Authorization", "Bearer "+tok)
	return t.inner.RoundTrip(r)
}

// canReplay reports whether req can be sent a second time: it has no body,
// or its body can be recreated.
func canReplay(req *http.Request) bool {
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}

// WrappedRoundTripper lets client-go reach the inner transport.
func (t *bearerTransport) WrappedRoundTripper() http.RoundTripper { return t.inner }

// NewKubeClientsInCluster builds Kubernetes clients from the pod's mounted
// ServiceAccount token and cluster CA (in-cluster config). Returns
// rest.ErrNotInCluster (wrapped or direct) when not running inside a pod.
func NewKubeClientsInCluster() (*KubeClients, error) {
	restCfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("in-cluster config: %w", err)
	}
	return buildClients(restCfg)
}

// NewKubeClientsFromKubeconfig builds Kubernetes clients from an existing
// kubeconfig, enforcing safety rules on the selected context: unrecognised
// exec plugins, auth-provider blocks, and proxy-url entries are rejected.
// Recognised credential plugins are handled in-process without executing any
// external binary: the exact gke-gcloud-auth-plugin entry (no extra args or
// env) via Google Application Default Credentials, and exact forms of
// "aws eks get-token" and "aws-iam-authenticator token" via presigned AWS STS
// tokens. proxyURL applies only to the token/AWS SDK HTTP clients, not
// Kubernetes API traffic. Entries for other contexts are ignored.
func NewKubeClientsFromKubeconfig(ctx context.Context, kubeconfigPath, contextName, proxyURL string) (*KubeClients, error) {
	loader := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: kubeconfigPath},
		&clientcmd.ConfigOverrides{CurrentContext: contextName},
	)

	rawCfg, err := loader.RawConfig()
	if err != nil {
		return nil, fmt.Errorf("kube: load kubeconfig: %w", err)
	}
	resolved, err := validateKubeconfig(&rawCfg, contextName)
	if err != nil {
		return nil, err
	}

	var restCfg *rest.Config
	switch {
	case resolved.useGKEAuth:
		restCfg, err = buildGKERestConfig(ctx, &rawCfg, resolved, contextName, proxyURL)
	case resolved.eksExec != nil:
		restCfg, err = buildEKSRestConfig(ctx, &rawCfg, resolved, contextName, proxyURL)
	default:
		restCfg, err = loader.ClientConfig()
		if err != nil {
			err = fmt.Errorf("kube: build rest config: %w", err)
		}
	}
	if err != nil {
		return nil, err
	}

	kc, err := buildClients(restCfg)
	if err != nil {
		return nil, err
	}
	kc.ClusterName = resolved.clusterName
	return kc, nil
}

func stripExecAndBuildRestConfig(rawCfg *clientcmdapi.Config, userName, contextName string) (*rest.Config, error) {
	// Strip the exec block before passing the config to client-go so it can
	// never spawn an external credential plugin.
	cfgCopy := rawCfg.DeepCopy()
	cfgCopy.AuthInfos[userName].Exec = nil
	restCfg, err := clientcmd.NewDefaultClientConfig(
		*cfgCopy,
		&clientcmd.ConfigOverrides{CurrentContext: contextName},
	).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kube: build rest config: %w", err)
	}
	return restCfg, nil
}

func buildGKERestConfig(ctx context.Context, rawCfg *clientcmdapi.Config, resolved resolvedKubeContext, contextName, proxyURL string) (*rest.Config, error) {
	restCfg, err := stripExecAndBuildRestConfig(rawCfg, resolved.userName, contextName)
	if err != nil {
		return nil, err
	}

	src, err := newGKETokenSource(ctx, proxyURL)
	if err != nil {
		return nil, err
	}
	// Fetch the first token now so missing or expired ADC fails at connect
	// time instead of after model turns.
	if _, err := src.token(ctx); err != nil {
		return nil, err
	}

	restCfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		return &bearerTransport{src: src, inner: rt}
	}
	return restCfg, nil
}

func buildEKSRestConfig(ctx context.Context, rawCfg *clientcmdapi.Config, resolved resolvedKubeContext, contextName, proxyURL string) (*rest.Config, error) {
	restCfg, err := stripExecAndBuildRestConfig(rawCfg, resolved.userName, contextName)
	if err != nil {
		return nil, err
	}

	awsCfg, err := awsConfigLoader(ctx, resolved.eksExec.profile, resolved.eksExec.effectiveRegion(os.Getenv), proxyURL)
	if err != nil {
		return nil, fmt.Errorf("kube: load AWS config for EKS cluster %q: %w", resolved.eksExec.clusterName, err)
	}

	// Generate the first token now so presign/credential failures surface at
	// connect time; later requests renew it before the 15-minute lifetime ends.
	src := newEKSTokenSource(awsCfg, resolved.eksExec.clusterName)
	if _, err := src.token(ctx); err != nil {
		return nil, err
	}

	restCfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		return &bearerTransport{src: src, inner: rt}
	}
	return restCfg, nil
}

type resolvedKubeContext struct {
	name        string
	clusterName string
	userName    string
	cluster     *clientcmdapi.Cluster
	authInfo    *clientcmdapi.AuthInfo
	useGKEAuth  bool
	eksExec     *eksExecConfig
}

func resolveKubeContext(cfg *clientcmdapi.Config, contextName string) (resolvedKubeContext, error) {
	effectiveCtx := contextName
	if effectiveCtx == "" {
		effectiveCtx = cfg.CurrentContext
	}
	if effectiveCtx == "" {
		return resolvedKubeContext{}, errors.New("kube: no context selected (set --context or current-context in kubeconfig)")
	}
	ctxObj, ok := cfg.Contexts[effectiveCtx]
	if !ok || ctxObj == nil {
		return resolvedKubeContext{}, fmt.Errorf("kube: context %q not found in kubeconfig", effectiveCtx)
	}
	if ctxObj.Cluster == "" {
		return resolvedKubeContext{}, fmt.Errorf("kube: context %q has no cluster entry", effectiveCtx)
	}
	cluster, ok := cfg.Clusters[ctxObj.Cluster]
	if !ok || cluster == nil {
		return resolvedKubeContext{}, fmt.Errorf("kube: cluster %q referenced by context %q not found in kubeconfig", ctxObj.Cluster, effectiveCtx)
	}
	var authInfo *clientcmdapi.AuthInfo
	if ctxObj.AuthInfo != "" {
		var found bool
		authInfo, found = cfg.AuthInfos[ctxObj.AuthInfo]
		if !found || authInfo == nil {
			return resolvedKubeContext{}, fmt.Errorf("kube: user %q referenced by context %q not found in kubeconfig", ctxObj.AuthInfo, effectiveCtx)
		}
	}
	return resolvedKubeContext{
		name:        effectiveCtx,
		clusterName: ctxObj.Cluster,
		userName:    ctxObj.AuthInfo,
		cluster:     cluster,
		authInfo:    authInfo,
	}, nil
}

// validateKubeconfig resolves the selected context and rejects unsafe
// authentication or proxy modes on its user and cluster entries.
func validateKubeconfig(cfg *clientcmdapi.Config, contextName string) (resolvedKubeContext, error) {
	resolved, err := resolveKubeContext(cfg, contextName)
	if err != nil {
		return resolvedKubeContext{}, err
	}
	if resolved.authInfo != nil {
		if resolved.authInfo.Exec != nil {
			if isGKEExecPlugin(resolved.authInfo.Exec) {
				if hasOtherAuthCredentials(resolved.authInfo) {
					return resolvedKubeContext{}, fmt.Errorf("kube: user %q combines gke-gcloud-auth-plugin with other credentials, which is ambiguous; remove the extra credential fields", resolved.userName)
				}
				resolved.useGKEAuth = true
			} else {
				eksCfg, ok, err := parseEKSExecPlugin(resolved.authInfo.Exec)
				if err != nil {
					return resolvedKubeContext{}, fmt.Errorf("kube: user %q %w", resolved.userName, err)
				}
				if !ok {
					return resolvedKubeContext{}, fmt.Errorf("kube: user %q uses exec plugin which is not allowed; use --cluster/--region instead", resolved.userName)
				}
				if hasOtherAuthCredentials(resolved.authInfo) {
					return resolvedKubeContext{}, fmt.Errorf("kube: user %q combines %s with other credentials, which is ambiguous; remove the extra credential fields", resolved.userName, execCommandBase(resolved.authInfo.Exec.Command))
				}
				resolved.eksExec = &eksCfg
			}
		}
		if resolved.authInfo.AuthProvider != nil {
			return resolvedKubeContext{}, fmt.Errorf("kube: user %q uses deprecated auth-provider which is not allowed; use --cluster/--region instead", resolved.userName)
		}
	}
	if resolved.cluster.ProxyURL != "" {
		return resolvedKubeContext{}, fmt.Errorf("kube: cluster %q specifies proxy-url which is not supported; remove it or use direct access", resolved.clusterName)
	}
	return resolved, nil
}

// normalizeKubePath replaces variable path segments (namespace values and
// resource names) with low-cardinality placeholders so OTel span names and
// url.full attributes stay aggregatable across workloads.
// Examples:
//
//	/api/v1/namespaces/default/pods/my-pod-abc123  →  /api/v1/namespaces/{namespace}/pods/{name}
//	/api/v1/nodes/ip-10-0-1-1/status              →  /api/v1/nodes/{name}/status
//	/apis/apps/v1/deployments/my-deploy            →  /apis/apps/v1/deployments/{name}

const (
	placeholderNamespace = "{namespace}"
	placeholderName      = "{name}"
)

func normalizeKubePath(path string) string {
	// Trim a trailing slash before splitting; otherwise Split produces a trailing
	// empty segment that would incorrectly be replaced with "{name}".
	segs := strings.Split(strings.TrimPrefix(strings.TrimSuffix(path, "/"), "/"), "/")
	var prefix int
	switch {
	case len(segs) > 0 && segs[0] == "api":
		prefix = 2 // /api/<version>/
	case len(segs) > 0 && segs[0] == "apis":
		prefix = 3 // /apis/<group>/<version>/
	default:
		return path
	}
	if len(segs) <= prefix {
		return "/" + strings.Join(segs, "/")
	}
	rest := segs[prefix:]
	// Skip known non-resource verb prefixes (e.g. "watch" in /api/v1/watch/...).
	if len(rest) > 0 && rest[0] == "watch" {
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return "/" + strings.Join(segs, "/")
	}
	if rest[0] == "namespaces" && len(rest) > 1 {
		rest[1] = placeholderNamespace
		if len(rest) > 3 {
			rest[3] = placeholderName
		}
	} else if len(rest) > 1 {
		rest[1] = placeholderName
	}
	return "/" + strings.Join(segs, "/")
}

func scrubErr(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(sanitize.ScrubRedact(err.Error()))
}

// kubeTracingTransport is an http.RoundTripper that emits OTel client spans for
// each Kubernetes API call. Namespace values and resource names are replaced
// with low-cardinality placeholders before being recorded as span attributes so
// workload identifiers do not appear in telemetry. W3C trace context is
// propagated via request headers.
type kubeTracingTransport struct {
	inner http.RoundTripper
}

func (t *kubeTracingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	safePath := normalizeKubePath(req.URL.Path)
	safeURL := req.URL.Scheme + "://" + req.URL.Host + safePath
	ctx, span := otel.Tracer("opsllama/clients").Start(
		req.Context(), req.Method+" "+safePath,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("http.request.method", req.Method),
			// url.full intentionally uses the normalized (sanitized) path rather than
			// the raw request URL to prevent workload identifiers (namespace, pod/secret
			// names) from appearing in telemetry backends. This is a deliberate
			// deviation from the strict OTel semconv definition of url.full.
			attribute.String("url.full", safeURL),
		),
	)

	req = req.Clone(ctx)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := t.inner.RoundTrip(req)
	if err != nil {
		// Record a sanitized error: *url.Error embeds the raw request URL in
		// err.Error(), which would leak namespace/resource names into the span
		// exception event. We record only the error type; the original error is
		// returned to the caller unchanged. We still pass this through scrubErr
		// and sanitize.ScrubRedact as a defense-in-depth measure to prevent leaking
		// credentials if a future modification changes the %T formatting to %v/%s.
		sanitizedErr := fmt.Errorf("transport error (%T)", err)
		span.RecordError(scrubErr(sanitizedErr))
		span.SetStatus(codes.Error, "transport error")
		span.End()
		return nil, err
	}
	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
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
		b.span.RecordError(scrubErr(err))
		b.span.SetStatus(codes.Error, sanitize.ScrubRedact(err.Error()))
	}
	return n, err
}

func (b *spanBody) Close() error {
	err := b.ReadCloser.Close()
	if err != nil {
		b.span.RecordError(scrubErr(err))
		b.span.SetStatus(codes.Error, sanitize.ScrubRedact(err.Error()))
	}
	b.span.End()
	return err
}

func buildClients(restCfg *rest.Config) (*KubeClients, error) {
	// Copy the config so we never mutate the caller's struct.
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
	return &KubeClients{Kube: kube, Metrics: metrics, Dynamic: dyn, RESTConfig: rest.CopyConfig(&cfg)}, nil
}

func safeStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
