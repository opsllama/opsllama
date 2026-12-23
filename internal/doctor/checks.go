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

package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/kubernetes"

	"github.com/opsllama/opsllama/internal/config"
	"github.com/opsllama/opsllama/internal/llm"
	"github.com/opsllama/opsllama/internal/tools"
)

const defaultCheckTimeout = 15 * time.Second

// OllamaInfo holds metadata returned by the LLM runtime model inspection endpoint.
type OllamaInfo = llm.ModelInfo

// OllamaProbe performs non-generative Ollama health and metadata checks.
type OllamaProbe interface {
	Version(ctx context.Context) (string, error)
	InspectModel(ctx context.Context) (OllamaInfo, error)
}

// STSIdentity holds the AWS caller identity returned by sts:GetCallerIdentity.
type STSIdentity struct {
	Account string
	Arn     string
}

// STSProbe verifies AWS credentials via sts:GetCallerIdentity.
type STSProbe interface {
	GetCallerIdentity(ctx context.Context) (STSIdentity, error)
}

// EKSProbe verifies EKS cluster visibility via eks:DescribeCluster.
type EKSProbe interface {
	DescribeCluster(ctx context.Context, name string) error
}

// AWSProbe bundles AWS probes and resolved region information.
type AWSProbe struct {
	Region  string
	STS     STSProbe
	EKS     EKSProbe
	InitErr error
}

// KubeCluster pairs a cluster label with its Kubernetes client interface.
type KubeCluster struct {
	Name string
	Kube kubernetes.Interface
}

// PrometheusProbe verifies reachability and authentication for Prometheus.
type PrometheusProbe interface {
	Check(ctx context.Context) error
}

// MCPProbe resolves the MCP config file, loads configured server names, and
// checks each server individually under a caller-supplied context deadline.
type MCPProbe interface {
	ConfigPath() (string, error)
	LoadServers(path string) ([]string, error)
	CheckServer(ctx context.Context, name string) (toolCount int, err error)
}

// Options supplies the resolved configuration and injectable probes for Run.
type Options struct {
	Cfg             *config.Config
	Ollama          OllamaProbe
	OllamaErr       error
	KubeClusters    []KubeCluster
	KubeConnectErr  error
	AWS             *AWSProbe
	Prometheus      PrometheusProbe
	PrometheusErr   error
	MCP             MCPProbe
	MCPErr          error
	PerCheckTimeout time.Duration
}

type rbacRequirement struct {
	name        string
	group       string
	resource    string
	subresource string
	verbs       []string
	namespaced  bool
	required    bool
	hint        string
}

const readonlyRBACHint = "Grant read-only access (see docs/permissions.md for the opsllama-readonly ClusterRole)."

var alwaysOnRBAC = []rbacRequirement{
	{name: "pods", group: "", resource: "pods", verbs: []string{"get", "list"}, namespaced: true, required: true, hint: readonlyRBACHint},
	{name: "pods/log", group: "", resource: "pods", subresource: "log", verbs: []string{"get"}, namespaced: true, required: true, hint: readonlyRBACHint},
	{name: "events", group: "", resource: "events", verbs: []string{"list"}, namespaced: true, required: true, hint: readonlyRBACHint},
	{name: "nodes", group: "", resource: "nodes", verbs: []string{"get", "list"}, namespaced: false, required: true, hint: readonlyRBACHint},
	{name: "services", group: "", resource: "services", verbs: []string{"get", "list"}, namespaced: true, required: true, hint: readonlyRBACHint},
	{name: "resourcequotas", group: "", resource: "resourcequotas", verbs: []string{"list"}, namespaced: true, required: true, hint: readonlyRBACHint},
	{name: "persistentvolumeclaims", group: "", resource: "persistentvolumeclaims", verbs: []string{"list"}, namespaced: true, required: true, hint: readonlyRBACHint},
	{name: "namespaces", group: "", resource: "namespaces", verbs: []string{"list"}, namespaced: false, required: true, hint: readonlyRBACHint},
	{name: "deployments", group: "apps", resource: "deployments", verbs: []string{"get", "list"}, namespaced: true, required: true, hint: readonlyRBACHint},
	{name: "daemonsets", group: "apps", resource: "daemonsets", verbs: []string{"get", "list"}, namespaced: true, required: true, hint: readonlyRBACHint},
	{name: "statefulsets", group: "apps", resource: "statefulsets", verbs: []string{"get", "list"}, namespaced: true, required: true, hint: readonlyRBACHint},
	{name: "endpointslices", group: "discovery.k8s.io", resource: "endpointslices", verbs: []string{"list"}, namespaced: true, required: true, hint: readonlyRBACHint},
	{name: "events.k8s.io", group: "events.k8s.io", resource: "events", verbs: []string{"list"}, namespaced: true, required: false, hint: "Tools fall back to core/v1 events; grant list on events.k8s.io/events for full event fidelity."},
	{name: "metrics/pods", group: "metrics.k8s.io", resource: "pods", verbs: []string{"list"}, namespaced: true, required: false, hint: "Optional: top_pods requires metrics-server and list on metrics.k8s.io/pods."},
	{name: "metrics/nodes", group: "metrics.k8s.io", resource: "nodes", verbs: []string{"list"}, namespaced: false, required: false, hint: "Optional: top_nodes requires metrics-server and list on metrics.k8s.io/nodes."},
}

// Run executes all environment checks without calling the model chat endpoint.
func Run(ctx context.Context, opts Options) Report {
	timeout := opts.PerCheckTimeout
	if timeout <= 0 {
		timeout = defaultCheckTimeout
	}
	if opts.Cfg == nil {
		opts.Cfg = &config.Config{}
	}

	var r Report
	checkOllama(ctx, &r, opts, timeout)
	checkAWS(ctx, &r, opts, timeout)
	checkKubernetes(ctx, &r, opts, timeout)
	checkPrometheus(ctx, &r, opts, timeout)
	checkMCP(ctx, &r, opts, timeout)
	r.finalize()
	return r
}

func withTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, timeout)
}

func llmGroup(cfg *config.Config) string {
	if cfg != nil && cfg.Backend != "" && cfg.Backend != config.BackendOllama {
		return cfg.Backend
	}
	return config.BackendOllama
}

func llmServerUnreachableHint(group string) string {
	switch group {
	case config.BackendVLLM:
		return "Start vLLM (`vllm serve <model>`) or verify --llm-host and network connectivity."
	case config.BackendLlamaCpp:
		return "Start llama-server (`llama-server -m <model> --jinja`) or verify --llm-host and network connectivity."
	default:
		return "Start Ollama (`ollama serve`) or verify --ollama-host and network connectivity."
	}
}

func llmToolSupportUnknownHint(group string) string {
	switch group {
	case config.BackendVLLM:
		return "Ensure vLLM was started with --enable-auto-tool-choice and --tool-call-parser <parser> for your model."
	case config.BackendLlamaCpp:
		return "Ensure llama-server was started with --jinja for native tool calling."
	default:
		return "Verify your model and runtime support tool calling."
	}
}

func llmContextSourceHint(group string) string {
	switch group {
	case config.BackendVLLM:
		return "/v1/models"
	case config.BackendLlamaCpp:
		return "/props"
	default:
		return "/api/show"
	}
}

func checkOllama(ctx context.Context, r *Report, opts Options, timeout time.Duration) {
	cfg := opts.Cfg
	group := llmGroup(cfg)
	if opts.OllamaErr != nil || opts.Ollama == nil {
		detail := "Ollama client could not be initialized"
		initHint := "Check --ollama-host and ensure the URL is valid."
		if group != config.BackendOllama {
			detail = group + " client could not be initialized"
			initHint = "Check --llm-host and ensure the URL is valid."
		}
		if opts.OllamaErr != nil {
			detail = tools.ScrubRedact(opts.OllamaErr.Error())
		}
		r.add(Check{
			Group: group, Name: "server", Status: StatusFail, Required: true,
			Detail: detail,
			Hint:   initHint,
		})
		r.add(Check{Group: group, Name: "model", Status: StatusSkip, Required: true, Detail: fmt.Sprintf("skipped: %s server unavailable", group)})
		r.add(Check{Group: group, Name: "num-ctx", Status: StatusSkip, Required: true, Detail: fmt.Sprintf("skipped: %s server unavailable", group)})
		return
	}

	cctx, cancel := withTimeout(ctx, timeout)
	ver, err := opts.Ollama.Version(cctx)
	cancel()
	if err != nil {
		r.add(Check{
			Group: group, Name: "server", Status: StatusFail, Required: true,
			Detail: tools.ScrubRedact(err.Error()),
			Hint:   llmServerUnreachableHint(group),
		})
		r.add(Check{Group: group, Name: "model", Status: StatusSkip, Required: true, Detail: fmt.Sprintf("skipped: %s server unreachable", group)})
		r.add(Check{Group: group, Name: "num-ctx", Status: StatusSkip, Required: true, Detail: fmt.Sprintf("skipped: %s server unreachable", group)})
		return
	}

	rawHost := cfg.OllamaHost
	if group != config.BackendOllama || strings.TrimSpace(cfg.LLMHost) != "" {
		rawHost = cfg.EffectiveLLMHost()
	}
	host := scrubURL(rawHost)
	detail := host
	if ver != "" {
		if detail != "" {
			detail = fmt.Sprintf("%s (version %s)", detail, ver)
		} else {
			detail = "version " + ver
		}
	}
	r.add(Check{Group: group, Name: "server", Status: StatusPass, Required: true, Detail: detail})

	checkOllamaModel(ctx, r, opts, group, timeout)
}

func checkOllamaModel(ctx context.Context, r *Report, opts Options, group string, timeout time.Duration) {
	cfg := opts.Cfg
	cctx, cancel := withTimeout(ctx, timeout)
	info, err := opts.Ollama.InspectModel(cctx)
	cancel()
	if err != nil {
		hint := fmt.Sprintf("Verify --model and check %s server logs.", group)
		detail := tools.ScrubRedact(err.Error())
		if errors.Is(err, llm.ErrModelNotFound) {
			if group == config.BackendOllama {
				detail = fmt.Sprintf("model %q is not pulled", cfg.Model)
				hint = fmt.Sprintf("Pull it with `ollama pull %s`.", cfg.Model)
			} else {
				detail = fmt.Sprintf("model %q is not served by %s", cfg.Model, group)
				hint = fmt.Sprintf("Verify --model matches an ID returned by %s/v1/models.", scrubURL(cfg.EffectiveLLMHost()))
			}
		}
		r.add(Check{Group: group, Name: "model", Status: StatusFail, Required: true, Detail: detail, Hint: hint})
		r.add(Check{Group: group, Name: "num-ctx", Status: StatusSkip, Required: true, Detail: "skipped: model unavailable"})
		return
	}

	switch {
	case info.ToolSupport == llm.ToolSupportYes || (info.ToolSupport == llm.ToolSupportUnknown && slices.Contains(info.Capabilities, "tools")):
		r.add(Check{
			Group: group, Name: "model", Status: StatusPass, Required: true,
			Detail: cfg.Model + " (tools supported)",
		})
	case info.ToolSupport == llm.ToolSupportNo || (info.ToolSupport == llm.ToolSupportUnknown && len(info.Capabilities) > 0):
		r.add(Check{
			Group: group, Name: "model", Status: StatusFail, Required: true,
			Detail: fmt.Sprintf("%s does not support tool calling (capabilities: %v)", cfg.Model, info.Capabilities),
			Hint:   "Select a model with tool-calling support (for example qwen3.8:27b or qwen3.5:4b-q4_K_M).",
		})
	default:
		r.add(Check{
			Group: group, Name: "model", Status: StatusWarn, Required: false,
			Detail: cfg.Model + " (tool calling support unverified by runtime)",
			Hint:   llmToolSupportUnknownHint(group),
		})
	}

	checkNumCtx(r, group, cfg.NumCtx, info)
}

func checkNumCtx(r *Report, group string, requested int, info OllamaInfo) {
	if requested == 0 {
		r.add(Check{
			Group: group, Name: "num-ctx", Status: StatusSkip, Required: false,
			Detail: fmt.Sprintf("using %s server default (--num-ctx 0)", group),
		})
		return
	}

	limit, source := resolveContextLimit(info)
	if limit == 0 {
		r.add(Check{
			Group: group, Name: "num-ctx", Status: StatusWarn, Required: false,
			Detail: fmt.Sprintf("requested %d tokens; model context length unavailable from %s", requested, llmContextSourceHint(group)),
			Hint:   fmt.Sprintf("Confirm your model supports at least this context length in %s.", group),
		})
		return
	}
	if requested > limit {
		r.add(Check{
			Group: group, Name: "num-ctx", Status: StatusFail, Required: true,
			Detail: fmt.Sprintf("requested %d exceeds %s (%d)", requested, source, limit),
			Hint:   fmt.Sprintf("Set --num-ctx %d or lower, or choose a model with a larger context window.", limit),
		})
		return
	}
	r.add(Check{
		Group: group, Name: "num-ctx", Status: StatusPass, Required: true,
		Detail: fmt.Sprintf("requested %d <= %s (%d)", requested, source, limit),
	})
}

func resolveContextLimit(info OllamaInfo) (int, string) {
	if info.ServingContextLength > 0 && (info.ModelContextLength == 0 || info.ServingContextLength <= info.ModelContextLength) {
		return info.ServingContextLength, "serving context limit"
	}
	if info.ModelContextLength > 0 {
		return info.ModelContextLength, "model context length"
	}
	return 0, ""
}

func hasAWSServiceFlag(cfg *config.Config) bool {
	return cfg.EnableCloudWatch || cfg.EnableRDS || cfg.EnableSQS ||
		cfg.EnableElastiCache || cfg.EnableEC2 || cfg.EnableECS ||
		cfg.EnableOpenSearch || cfg.EnableMSK || cfg.EnableLambda
}

func targetClusters(cfg *config.Config) []string {
	if len(cfg.Clusters) > 0 {
		return cfg.Clusters
	}
	if cfg.Cluster != "" {
		return []string{cfg.Cluster}
	}
	return nil
}

func checkAWS(ctx context.Context, r *Report, opts Options, timeout time.Duration) {
	cfg := opts.Cfg
	clusters := targetClusters(cfg)
	hasEKS := len(clusters) > 0
	hasService := hasAWSServiceFlag(cfg)
	hasRegion := strings.TrimSpace(cfg.Region) != ""
	if opts.AWS != nil && strings.TrimSpace(opts.AWS.Region) != "" {
		hasRegion = true
	}

	if !hasEKS && !hasService && !hasRegion {
		r.add(Check{
			Group: "aws", Name: "credentials", Status: StatusSkip, Required: false,
			Detail: "not configured (kubeconfig mode without --region)",
			Hint:   "Pass --region <region> (or --cluster <name> --region <region>) to check AWS credentials.",
		})
		return
	}

	region := strings.TrimSpace(cfg.Region)
	if opts.AWS != nil && strings.TrimSpace(opts.AWS.Region) != "" {
		region = strings.TrimSpace(opts.AWS.Region)
	}
	if region == "" {
		r.add(Check{
			Group: "aws", Name: "region", Status: StatusFail, Required: true,
			Detail: "no AWS region configured",
			Hint:   "Set --region, AWS_REGION, or configure region in your AWS profile.",
		})
	} else {
		r.add(Check{Group: "aws", Name: "region", Status: StatusPass, Required: true, Detail: region})
	}

	awsReady := checkAWSCredentials(ctx, r, opts.AWS, timeout)
	if !hasEKS {
		return
	}
	checkEKSClusters(ctx, r, opts.AWS, clusters, awsReady, timeout)
}

func checkAWSCredentials(ctx context.Context, r *Report, awsProbe *AWSProbe, timeout time.Duration) bool {
	if awsProbe == nil || awsProbe.InitErr != nil {
		detail := "AWS client could not be initialized"
		if awsProbe != nil && awsProbe.InitErr != nil {
			detail = tools.ScrubRedact(awsProbe.InitErr.Error())
		}
		r.add(Check{
			Group: "aws", Name: "credentials", Status: StatusFail, Required: true,
			Detail: detail,
			Hint:   "Configure AWS credentials via --profile, environment variables, SSO (`aws sso login`), or IRSA/Pod Identity.",
		})
		return false
	}
	if awsProbe.STS == nil {
		r.add(Check{Group: "aws", Name: "credentials", Status: StatusSkip, Required: false, Detail: "STS client unavailable"})
		return true
	}

	cctx, cancel := withTimeout(ctx, timeout)
	id, err := awsProbe.STS.GetCallerIdentity(cctx)
	cancel()
	if err != nil {
		r.add(Check{
			Group: "aws", Name: "credentials", Status: StatusFail, Required: true,
			Detail: tools.ScrubRedact(err.Error()),
			Hint:   "Verify AWS credentials (for example run `aws sso login` or check --profile and IAM role).",
		})
		return false
	}
	detail := id.Arn
	if id.Account != "" && id.Arn != "" {
		detail = fmt.Sprintf("account %s (%s)", id.Account, id.Arn)
	} else if id.Account != "" {
		detail = "account " + id.Account
	}
	r.add(Check{Group: "aws", Name: "credentials", Status: StatusPass, Required: true, Detail: detail})
	return true
}

func checkEKSClusters(ctx context.Context, r *Report, awsProbe *AWSProbe, clusters []string, awsReady bool, timeout time.Duration) {
	for _, name := range clusters {
		checkName := "eks:" + name
		if !awsReady || awsProbe == nil || awsProbe.EKS == nil {
			r.add(Check{
				Group: "aws", Name: checkName, Status: StatusSkip, Required: true,
				Detail: "skipped: AWS credentials unavailable",
			})
			continue
		}
		cctx, cancel := withTimeout(ctx, timeout)
		err := awsProbe.EKS.DescribeCluster(cctx, name)
		cancel()
		if err != nil {
			r.add(Check{
				Group: "aws", Name: checkName, Status: StatusFail, Required: true,
				Detail: tools.ScrubRedact(err.Error()),
				Hint:   "Ensure your AWS identity has eks:DescribeCluster permission and the cluster name and region are correct.",
			})
			continue
		}
		r.add(Check{Group: "aws", Name: checkName, Status: StatusPass, Required: true, Detail: "DescribeCluster succeeded"})
	}
}

func checkKubernetes(ctx context.Context, r *Report, opts Options, timeout time.Duration) {
	if opts.KubeConnectErr != nil || len(opts.KubeClusters) == 0 {
		detail := "no Kubernetes cluster configured"
		if opts.KubeConnectErr != nil {
			detail = tools.ScrubRedact(opts.KubeConnectErr.Error())
		}
		hint := "Check --kubeconfig/--context and ensure the cluster uses a supported auth mechanism (see docs/permissions.md)."
		if len(targetClusters(opts.Cfg)) > 0 {
			hint = "Verify --cluster, --region, and AWS credentials (eks:DescribeCluster)."
		}
		r.add(Check{
			Group: "kubernetes", Name: "connect", Status: StatusFail, Required: true,
			Detail: detail,
			Hint:   hint,
		})
		return
	}

	multi := len(opts.KubeClusters) > 1
	for _, kc := range opts.KubeClusters {
		group := "kubernetes"
		if multi && kc.Name != "" {
			group = "kubernetes/" + kc.Name
		}
		if kc.Kube == nil {
			r.add(Check{
				Group: group, Name: "connect", Status: StatusFail, Required: true,
				Detail: "Kubernetes client is nil",
				Hint:   "Check --kubeconfig/--context or --cluster configuration.",
			})
			continue
		}
		checkKubeServer(ctx, r, group, kc.Kube, timeout)
		if !checkKubeAuth(ctx, r, group, kc.Kube, timeout) {
			continue
		}
		checkKubeRBAC(ctx, r, group, kc.Kube, opts.Cfg.Namespace, timeout)
	}
}

func checkKubeServer(ctx context.Context, r *Report, group string, kube kubernetes.Interface, timeout time.Duration) {
	cctx, cancel := withTimeout(ctx, timeout)
	ver, err := fetchKubeVersion(cctx, kube)
	cancel()
	if err == nil {
		detail := "reachable"
		if ver != nil && ver.GitVersion != "" {
			detail = ver.GitVersion
		}
		r.add(Check{Group: group, Name: "api-server", Status: StatusPass, Required: true, Detail: detail})
		return
	}
	if k8serrors.IsForbidden(err) {
		r.add(Check{Group: group, Name: "api-server", Status: StatusPass, Required: true, Detail: "reachable (HTTP 403 on /version)"})
		return
	}
	if k8serrors.IsUnauthorized(err) {
		r.add(Check{
			Group: group, Name: "api-server", Status: StatusFail, Required: true,
			Detail: "reachable, HTTP 401 Unauthorized on /version",
			Hint:   "Credentials were rejected by the API server; see the auth check below.",
		})
		return
	}
	r.add(Check{
		Group: group, Name: "api-server", Status: StatusFail, Required: true,
		Detail: tools.ScrubRedact(err.Error()),
		Hint:   "Check network connectivity, VPN/proxy settings, and the API server URL.",
	})
}

func fetchKubeVersion(ctx context.Context, kube kubernetes.Interface) (*version.Info, error) {
	disc := kube.Discovery()
	if rc := disc.RESTClient(); rc != nil {
		body, err := rc.Get().AbsPath("/version").Do(ctx).Raw()
		if err != nil {
			return nil, err
		}
		var info version.Info
		if err := json.Unmarshal(body, &info); err != nil {
			return nil, err
		}
		return &info, nil
	}
	return disc.ServerVersion()
}

func checkKubeAuth(ctx context.Context, r *Report, group string, kube kubernetes.Interface, timeout time.Duration) bool {
	cctx, cancel := withTimeout(ctx, timeout)
	_, err := kube.CoreV1().Namespaces().List(cctx, metav1.ListOptions{Limit: 1})
	cancel()
	switch {
	case err == nil:
		r.add(Check{Group: group, Name: "auth", Status: StatusPass, Required: true, Detail: "authenticated (list namespaces allowed)"})
		return true
	case k8serrors.IsForbidden(err):
		r.add(Check{
			Group: group, Name: "auth", Status: StatusPass, Required: true,
			Detail: "authenticated (HTTP 403 Forbidden on list namespaces; RBAC limited)",
		})
		return true
	case k8serrors.IsUnauthorized(err):
		r.add(Check{
			Group: group, Name: "auth", Status: StatusFail, Required: true,
			Detail: "HTTP 401 Unauthorized: API server rejected credentials",
			Hint:   "For --cluster, verify the AWS identity has an EKS access entry or aws-auth mapping. For kubeconfig, refresh/check user credentials. RBAC changes do not fix a 401.",
		})
		return false
	default:
		r.add(Check{
			Group: group, Name: "auth", Status: StatusFail, Required: true,
			Detail: tools.ScrubRedact(err.Error()),
			Hint:   "Check API server connectivity and TLS configuration.",
		})
		return false
	}
}

func checkKubeRBAC(ctx context.Context, r *Report, group string, kube kubernetes.Interface, namespace string, timeout time.Duration) {
	for _, req := range alwaysOnRBAC {
		ns := ""
		scope := "cluster"
		if req.namespaced {
			ns = namespace
			if ns != "" {
				scope = "namespace " + ns
			} else {
				scope = "all namespaces"
			}
		}

		allowed, denied, reasons, err := checkResourceVerbs(ctx, kube, req, ns, timeout)
		if err != nil {
			status := StatusWarn
			hint := "Could not run SelfSubjectAccessReview; verify permissions manually against docs/permissions.md."
			if k8serrors.IsUnauthorized(err) {
				status = StatusFail
				hint = "Credentials were rejected (HTTP 401 Unauthorized). RBAC changes do not fix a 401."
			}
			r.add(Check{
				Group: group, Name: "rbac:" + req.name, Status: status, Required: status == StatusFail,
				Detail: tools.ScrubRedact(err.Error()),
				Hint:   hint,
			})
			return
		}

		if len(denied) == 0 {
			r.add(Check{
				Group: group, Name: "rbac:" + req.name, Status: StatusPass, Required: req.required,
				Detail: fmt.Sprintf("allowed (%s) in %s", strings.Join(allowed, ", "), scope),
			})
			continue
		}

		detail := formatDeniedDetail(allowed, denied, reasons, scope)
		status := StatusWarn
		if req.required {
			status = StatusFail
		}
		r.add(Check{
			Group: group, Name: "rbac:" + req.name, Status: status, Required: req.required,
			Detail: detail,
			Hint:   req.hint,
		})
	}
}

func checkResourceVerbs(
	ctx context.Context, kube kubernetes.Interface, req rbacRequirement, namespace string, timeout time.Duration,
) (allowed, denied, reasons []string, err error) {
	for _, verb := range req.verbs {
		sar := &authorizationv1.SelfSubjectAccessReview{
			Spec: authorizationv1.SelfSubjectAccessReviewSpec{
				ResourceAttributes: &authorizationv1.ResourceAttributes{
					Namespace:   namespace,
					Verb:        verb,
					Group:       req.group,
					Resource:    req.resource,
					Subresource: req.subresource,
				},
			},
		}
		cctx, cancel := withTimeout(ctx, timeout)
		res, serr := kube.AuthorizationV1().SelfSubjectAccessReviews().Create(cctx, sar, metav1.CreateOptions{})
		cancel()
		if serr != nil {
			return nil, nil, nil, serr
		}
		if res.Status.Allowed {
			allowed = append(allowed, verb)
			continue
		}
		denied = append(denied, verb)
		if res.Status.Reason != "" && !slices.Contains(reasons, res.Status.Reason) {
			reasons = append(reasons, tools.ScrubRedact(res.Status.Reason))
		}
	}
	return allowed, denied, reasons, nil
}

func formatDeniedDetail(allowed, denied, reasons []string, scope string) string {
	detail := fmt.Sprintf("denied (%s) in %s", strings.Join(denied, ", "), scope)
	if len(allowed) > 0 {
		detail += "; allowed: " + strings.Join(allowed, ", ")
	}
	if len(reasons) > 0 {
		detail += "; reason: " + strings.Join(reasons, "; ")
	}
	return detail
}

func checkPrometheus(ctx context.Context, r *Report, opts Options, timeout time.Duration) {
	cfg := opts.Cfg
	urlSet := strings.TrimSpace(cfg.PrometheusURL) != ""
	if !cfg.EnablePrometheus && !urlSet {
		r.add(Check{Group: "prometheus", Name: "server", Status: StatusSkip, Required: false, Detail: "not enabled"})
		return
	}

	required := cfg.EnablePrometheus
	failStatus := StatusWarn
	if required {
		failStatus = StatusFail
	}

	if opts.PrometheusErr != nil || opts.Prometheus == nil {
		detail := "Prometheus client could not be initialized"
		if opts.PrometheusErr != nil {
			detail = tools.ScrubRedact(opts.PrometheusErr.Error())
		}
		r.add(Check{
			Group: "prometheus", Name: "server", Status: failStatus, Required: required,
			Detail: detail,
			Hint:   "Verify --prometheus-url and --proxy settings.",
		})
		return
	}

	cctx, cancel := withTimeout(ctx, timeout)
	err := opts.Prometheus.Check(cctx)
	cancel()
	if err != nil {
		r.add(Check{
			Group: "prometheus", Name: "server", Status: failStatus, Required: required,
			Detail: tools.ScrubRedact(err.Error()),
			Hint:   prometheusErrorHint(err),
		})
		return
	}

	detail := scrubURL(cfg.PrometheusURL)
	if detail == "" {
		detail = "reachable and authenticated"
	}
	if !cfg.EnablePrometheus {
		detail += " (--enable-prometheus is off; tools will not be registered)"
	}
	r.add(Check{Group: "prometheus", Name: "server", Status: StatusPass, Required: required, Detail: detail})
}

func prometheusErrorHint(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "401") || strings.Contains(strings.ToLower(msg), "unauthorized") {
		return "Check --prometheus-headers or --secrets-file authentication credentials."
	}
	if strings.Contains(msg, "403") || strings.Contains(strings.ToLower(msg), "forbidden") {
		return "Credentials were accepted, but access was denied (HTTP 403). Check Prometheus or proxy authorization."
	}
	return "Verify --prometheus-url is reachable from this host and check --proxy."
}

func checkMCP(ctx context.Context, r *Report, opts Options, timeout time.Duration) {
	cfg := opts.Cfg
	if !cfg.EnableMCP {
		if strings.TrimSpace(cfg.MCPConfig) != "" {
			r.add(Check{
				Group: "mcp", Name: "config", Status: StatusWarn, Required: false,
				Detail: fmt.Sprintf("--mcp-config %q set without --enable-mcp (servers not contacted)", cfg.MCPConfig),
				Hint:   "Add --enable-mcp to enable and verify MCP servers.",
			})
			return
		}
		r.add(Check{Group: "mcp", Name: "servers", Status: StatusSkip, Required: false, Detail: "not enabled"})
		return
	}

	if opts.MCP == nil {
		detail := "MCP probe unavailable"
		if opts.MCPErr != nil {
			detail = tools.ScrubRedact(opts.MCPErr.Error())
		}
		r.add(Check{
			Group: "mcp", Name: "config", Status: StatusFail, Required: true,
			Detail: detail,
			Hint:   "Verify --mcp-config and --proxy settings, then retry.",
		})
		return
	}

	path, err := opts.MCP.ConfigPath()
	if err != nil {
		r.add(Check{
			Group: "mcp", Name: "config", Status: StatusFail, Required: true,
			Detail: tools.ScrubRedact(err.Error()),
			Hint:   "Check --mcp-config path and permissions.",
		})
		return
	}
	if path == "" {
		r.add(Check{
			Group: "mcp", Name: "config", Status: StatusFail, Required: true,
			Detail: "no MCP config found",
			Hint:   "Pass --mcp-config <path> or create .opsllama/mcp.json.",
		})
		return
	}

	names, err := opts.MCP.LoadServers(path)
	if err != nil {
		r.add(Check{
			Group: "mcp", Name: "config", Status: StatusFail, Required: true,
			Detail: tools.ScrubRedact(err.Error()),
			Hint:   "Check JSON/YAML syntax, required fields, and environment variables referenced by your MCP config.",
		})
		return
	}
	r.add(Check{Group: "mcp", Name: "config", Status: StatusPass, Required: true, Detail: path})

	for _, name := range names {
		cctx, cancel := withTimeout(ctx, timeout)
		toolCount, cerr := opts.MCP.CheckServer(cctx, name)
		cancel()
		if cerr != nil {
			r.add(Check{
				Group: "mcp", Name: name, Status: StatusFail, Required: true,
				Detail: tools.ScrubRedact(cerr.Error()),
				Hint:   "Check the server URL/command, credentials/env vars, and network access.",
			})
			continue
		}
		r.add(Check{
			Group: "mcp", Name: name, Status: StatusPass, Required: true,
			Detail: fmt.Sprintf("connected (%d tools discovered)", toolCount),
		})
	}
}

func scrubURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	toParse := trimmed
	if !strings.Contains(toParse, "://") {
		toParse = "//" + toParse
	}
	u, err := url.Parse(toParse)
	if err != nil {
		return tools.ScrubRedact(trimmed)
	}
	if u.Scheme == "" {
		return u.Host
	}
	return u.Scheme + "://" + u.Host
}
