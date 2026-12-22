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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	prometheusv1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/opsllama/opsllama/internal/clients"
	mcpclient "github.com/opsllama/opsllama/internal/clients/mcp"
	"github.com/opsllama/opsllama/internal/config"
	"github.com/opsllama/opsllama/internal/doctor"
	"github.com/opsllama/opsllama/internal/ollama"
	"github.com/opsllama/opsllama/internal/tools"
)

// errDoctorFailed is returned when one or more required doctor checks fail.
var errDoctorFailed = errors.New("doctor: one or more required checks failed")

// buildDoctorOptions builds the live probes used by `opsllama doctor`.
// Overridden in unit tests.
var buildDoctorOptions = defaultDoctorOptions

func newDoctorCmd() *cobra.Command {
	v, cfgErr := newConfigViper()
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check Ollama, Kubernetes, AWS, and enabled integrations without calling the model",
		Long: `Run pre-flight checks against Ollama, Kubernetes, AWS, and any enabled
integrations (Prometheus, MCP servers) without calling the model.

Accepts the same flags, OPSLLAMA_* environment variables, and config files as a
normal run. Exits non-zero when any required check fails.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDoctor(cmd, v, cfgErr)
		},
	}
	registerFlags(cmd)
	_ = v.BindPFlags(cmd.Flags())
	return cmd
}

func runDoctor(cmd *cobra.Command, v *viper.Viper, cfgErr error) error {
	if cfgErr != nil {
		return cfgErr
	}
	var warnBuf bytes.Buffer
	prevWarnWriter := config.WarningWriter()
	config.SetWarningWriter(&warnBuf)
	cfg, _, err := resolveRunConfig(cmd, v)
	config.SetWarningWriter(prevWarnWriter)
	if err != nil {
		if warnBuf.Len() > 0 && prevWarnWriter != nil {
			_, _ = io.Copy(prevWarnWriter, &warnBuf)
		}
		return err
	}
	if !cfg.JSONOutput && warnBuf.Len() > 0 && prevWarnWriter != nil {
		_, _ = io.Copy(prevWarnWriter, &warnBuf)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	opts, cleanup := buildDoctorOptions(ctx, cfg)
	defer cleanup()

	report := doctor.Run(ctx, opts)
	var renderErr error
	if cfg.JSONOutput {
		renderErr = doctor.RenderJSON(cmd.OutOrStdout(), report)
	} else {
		renderErr = doctor.RenderTable(cmd.OutOrStdout(), report)
	}
	if renderErr != nil {
		return fmt.Errorf("doctor render: %w", renderErr)
	}
	if report.HasFailure() {
		return errDoctorFailed
	}
	return nil
}

func defaultDoctorOptions(ctx context.Context, cfg *config.Config) (doctor.Options, func()) {
	opts := doctor.Options{Cfg: cfg}

	if err := tools.ConfigureHTTPProxy(cfg.ProxyURL); err != nil {
		proxyErr := fmt.Errorf("proxy: %w", err)
		opts.OllamaErr = proxyErr
		opts.KubeConnectErr = proxyErr
		opts.PrometheusErr = proxyErr
		opts.MCPErr = proxyErr
		if needsAWSChecks(cfg) {
			opts.AWS = &doctor.AWSProbe{Region: strings.TrimSpace(cfg.Region), InitErr: proxyErr}
		}
		return opts, func() {}
	}

	if cfg.OllamaHost != "" {
		_ = os.Setenv("OLLAMA_HOST", cfg.OllamaHost)
	}
	ollamaClient, ollamaErr := ollama.New(cfg.Model, ollama.Options{NumCtx: cfg.NumCtx})
	if ollamaErr != nil {
		opts.OllamaErr = ollamaErr
	} else {
		opts.Ollama = &ollamaProbeAdapter{client: ollamaClient}
	}

	// Use resolveKubernetes (not connectKubernetes) so doctor itself executes
	// and reports the HTTP 401 vs 403 auth check alongside every other check.
	allClusters, awsClients, kubeErr := resolveKubernetes(ctx, cfg, slog.New(slog.DiscardHandler))
	if kubeErr != nil {
		opts.KubeConnectErr = kubeErr
	} else {
		opts.KubeClusters = sortedKubeClusters(allClusters)
	}

	opts.AWS = buildDoctorAWSProbe(ctx, cfg, awsClients)

	if cfg.EnablePrometheus || strings.TrimSpace(cfg.PrometheusURL) != "" {
		promAPI, promErr := newPrometheusAPI(cfg)
		if promErr != nil {
			opts.PrometheusErr = promErr
		} else {
			opts.Prometheus = &prometheusProbeAdapter{api: promAPI}
		}
	}

	if cfg.EnableMCP {
		opts.MCP = &mcpProbeAdapter{
			explicitPath: cfg.MCPConfig,
			proxyURL:     cfg.ProxyURL,
		}
	}

	cleanup := func() {
		if ollamaClient != nil {
			ollamaClient.Close()
		}
	}
	return opts, cleanup
}

func sortedKubeClusters(all map[string]*clients.KubeClients) []doctor.KubeCluster {
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]doctor.KubeCluster, 0, len(names))
	for _, name := range names {
		kc := all[name]
		if kc == nil {
			out = append(out, doctor.KubeCluster{Name: name})
			continue
		}
		out = append(out, doctor.KubeCluster{Name: name, Kube: kc.Kube})
	}
	return out
}

func needsAWSChecks(cfg *config.Config) bool {
	return cfg.Cluster != "" || len(cfg.Clusters) > 0 ||
		strings.TrimSpace(cfg.Region) != "" ||
		cfg.EnableCloudWatch || cfg.EnableRDS || cfg.EnableSQS ||
		cfg.EnableElastiCache || cfg.EnableEC2 || cfg.EnableECS ||
		cfg.EnableOpenSearch || cfg.EnableMSK || cfg.EnableLambda
}

func buildDoctorAWSProbe(ctx context.Context, cfg *config.Config, existing *clients.AWSClients) *doctor.AWSProbe {
	if !needsAWSChecks(cfg) {
		return nil
	}

	awsClients := existing
	var initErr error
	if awsClients == nil {
		awsClients, initErr = newAWSClients(ctx, cfg.Profile, cfg.Region, cfg.ProxyURL)
	}
	if initErr != nil || awsClients == nil {
		return &doctor.AWSProbe{Region: cfg.Region, InitErr: initErr}
	}

	region := awsClients.Config.Region
	if region == "" {
		region = cfg.Region
	}
	return &doctor.AWSProbe{
		Region: region,
		STS:    &stsProbeAdapter{client: sts.NewFromConfig(awsClients.Config)},
		EKS:    &eksProbeAdapter{clients: awsClients},
	}
}

type ollamaProbeAdapter struct {
	client *ollama.Client
}

func (a *ollamaProbeAdapter) Version(ctx context.Context) (string, error) {
	return a.client.Version(ctx)
}

func (a *ollamaProbeAdapter) InspectModel(ctx context.Context) (doctor.OllamaInfo, error) {
	info, err := a.client.InspectModel(ctx)
	if err != nil {
		return doctor.OllamaInfo{}, err
	}
	return doctor.OllamaInfo{
		Capabilities:         info.Capabilities,
		ServingContextLength: info.ServingContextLength,
		ModelContextLength:   info.ModelContextLength,
	}, nil
}

type stsProbeAdapter struct {
	client *sts.Client
}

func (a *stsProbeAdapter) GetCallerIdentity(ctx context.Context) (doctor.STSIdentity, error) {
	out, err := a.client.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return doctor.STSIdentity{}, err
	}
	return doctor.STSIdentity{
		Account: aws.ToString(out.Account),
		Arn:     aws.ToString(out.Arn),
	}, nil
}

type eksProbeAdapter struct {
	clients *clients.AWSClients
}

func (a *eksProbeAdapter) DescribeCluster(ctx context.Context, name string) error {
	_, err := a.clients.DescribeCluster(ctx, name)
	return err
}

type prometheusProbeAdapter struct {
	api prometheusv1.API
}

func (a *prometheusProbeAdapter) Check(ctx context.Context) error {
	_, _, _, err := a.api.Query(ctx, "1", time.Now())
	return err
}

type mcpProbeAdapter struct {
	explicitPath string
	proxyURL     string
	servers      map[string]mcpclient.ServerConfig
}

func (a *mcpProbeAdapter) ConfigPath() (string, error) {
	return mcpclient.ResolveConfigPath(a.explicitPath)
}

func (a *mcpProbeAdapter) LoadServers(path string) ([]string, error) {
	servers, err := mcpclient.LoadConfig(path)
	if err != nil {
		return nil, err
	}
	a.servers = make(map[string]mcpclient.ServerConfig, len(servers))
	names := make([]string, 0, len(servers))
	for _, srv := range servers {
		a.servers[srv.Name] = srv
		names = append(names, srv.Name)
	}
	return names, nil
}

func (a *mcpProbeAdapter) CheckServer(ctx context.Context, name string) (int, error) {
	srv, ok := a.servers[name]
	if !ok {
		return 0, fmt.Errorf("mcp server %q not loaded", name)
	}
	mgr, cerr := mcpclient.Connect(ctx, []mcpclient.ServerConfig{srv}, a.proxyURL, nil)
	if cerr != nil {
		return 0, cerr
	}
	toolCount := len(mgr.Tools())
	if closeErr := mgr.Close(); closeErr != nil {
		return toolCount, closeErr
	}
	return toolCount, nil
}
