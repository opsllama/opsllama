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
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/stretchr/testify/require"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestParseEKSExecPlugin_Recognised(t *testing.T) {
	cases := []struct {
		name string
		exec *clientcmdapi.ExecConfig
		want eksExecConfig
	}{
		{
			name: "aws eks get-token minimal",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws",
				Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
			},
			want: eksExecConfig{clusterName: "prod"},
		},
		{
			name: "aws eks update-kubeconfig standard form with region before subcommand and AWS_PROFILE env",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws",
				Args:    []string{"--region", "us-west-2", "eks", "get-token", "--cluster-name", "prod", "--output", "json"},
				Env: []clientcmdapi.ExecEnvVar{
					{Name: "AWS_PROFILE", Value: "sso-prod"},
				},
			},
			want: eksExecConfig{clusterName: "prod", region: "us-west-2", profile: "sso-prod"},
		},
		{
			name: "aws eks get-token equals syntax for all flags",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws",
				Args:    []string{"--profile=cli-prof", "--output=json", "eks", "get-token", "--cluster-name=prod", "--region=eu-west-1"},
			},
			want: eksExecConfig{clusterName: "prod", region: "eu-west-1", profile: "cli-prof"},
		},
		{
			name: "aws flags override exec env",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws",
				Args:    []string{"eks", "get-token", "--cluster-name", "prod", "--region", "ap-southeast-1", "--profile", "arg-prof"},
				Env: []clientcmdapi.ExecEnvVar{
					{Name: "AWS_PROFILE", Value: "env-prof"},
					{Name: "AWS_REGION", Value: "us-east-1"},
					{Name: "AWS_DEFAULT_REGION", Value: "eu-central-1"},
				},
			},
			want: eksExecConfig{clusterName: "prod", region: "ap-southeast-1", defaultRegion: "eu-central-1", profile: "arg-prof"},
		},
		{
			name: "AWS_REGION overrides AWS_DEFAULT_REGION",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws",
				Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
				Env: []clientcmdapi.ExecEnvVar{
					{Name: "AWS_DEFAULT_REGION", Value: "eu-central-1"},
					{Name: "AWS_REGION", Value: "us-east-2"},
				},
			},
			want: eksExecConfig{clusterName: "prod", region: "us-east-2", defaultRegion: "eu-central-1"},
		},
		{
			name: "AWS_DEFAULT_REGION preserved separately when AWS_REGION absent",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws",
				Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
				Env: []clientcmdapi.ExecEnvVar{
					{Name: "AWS_DEFAULT_REGION", Value: "eu-central-1"},
				},
			},
			want: eksExecConfig{clusterName: "prod", defaultRegion: "eu-central-1"},
		},
		{
			name: "aws POSIX full path",
			exec: &clientcmdapi.ExecConfig{
				Command: "/usr/local/bin/aws",
				Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
			},
			want: eksExecConfig{clusterName: "prod"},
		},
		{
			name: "aws Windows full path with .exe",
			exec: &clientcmdapi.ExecConfig{
				Command: `C:\Program Files\Amazon\AWSCLIV2\aws.exe`,
				Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
			},
			want: eksExecConfig{clusterName: "prod"},
		},
		{
			name: "aws bare .EXE uppercase",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws.EXE",
				Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
			},
			want: eksExecConfig{clusterName: "prod"},
		},
		{
			name: "aws-iam-authenticator short -i",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws-iam-authenticator",
				Args:    []string{"token", "-i", "prod"},
			},
			want: eksExecConfig{clusterName: "prod"},
		},
		{
			name: "aws-iam-authenticator equals --cluster-id and --region with env",
			exec: &clientcmdapi.ExecConfig{
				Command: "/opt/homebrew/bin/aws-iam-authenticator",
				Args:    []string{"token", "--cluster-id=prod", "--region=us-west-1"},
				Env: []clientcmdapi.ExecEnvVar{
					{Name: "AWS_PROFILE", Value: "iam-prof"},
				},
			},
			want: eksExecConfig{clusterName: "prod", region: "us-west-1", profile: "iam-prof"},
		},
		{
			name: "aws-iam-authenticator Windows .exe with -i=",
			exec: &clientcmdapi.ExecConfig{
				Command: `C:\bin\aws-iam-authenticator.exe`,
				Args:    []string{"token", "-i=prod"},
			},
			want: eksExecConfig{clusterName: "prod"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok, err := parseEKSExecPlugin(tc.exec)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestParseEKSExecPlugin_UnsupportedRoleFlag(t *testing.T) {
	cases := []struct {
		name     string
		exec     *clientcmdapi.ExecConfig
		wantFlag string
	}{
		{
			name: "aws --role-arn",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws",
				Args:    []string{"eks", "get-token", "--cluster-name", "prod", "--role-arn", "arn:aws:iam::123456789012:role/eks"},
			},
			wantFlag: "--role-arn",
		},
		{
			name: "aws --role-arn=value",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws",
				Args:    []string{"eks", "get-token", "--cluster-name=prod", "--role-arn=arn:aws:iam::123456789012:role/eks"},
			},
			wantFlag: "--role-arn",
		},
		{
			name: "aws-iam-authenticator -r",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws-iam-authenticator",
				Args:    []string{"token", "-i", "prod", "-r", "arn:aws:iam::123456789012:role/eks"},
			},
			wantFlag: "-r",
		},
		{
			name: "aws-iam-authenticator --role=value",
			exec: &clientcmdapi.ExecConfig{
				Command: "aws-iam-authenticator",
				Args:    []string{"token", "--cluster-id", "prod", "--role=arn:aws:iam::123456789012:role/eks"},
			},
			wantFlag: "--role",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ok, err := parseEKSExecPlugin(tc.exec)
			require.True(t, ok)
			require.ErrorContains(t, err, tc.wantFlag)
			require.ErrorContains(t, err, "role_arn")
		})
	}
}

func TestParseEKSExecPlugin_Rejected(t *testing.T) {
	cases := []struct {
		name string
		exec *clientcmdapi.ExecConfig
	}{
		{name: "nil", exec: nil},
		{name: "empty command", exec: &clientcmdapi.ExecConfig{}},
		{name: "relative path ./aws", exec: &clientcmdapi.ExecConfig{Command: "./aws", Args: []string{"eks", "get-token", "--cluster-name", "prod"}}},
		{name: "relative path bin/aws", exec: &clientcmdapi.ExecConfig{Command: "bin/aws", Args: []string{"eks", "get-token", "--cluster-name", "prod"}}},
		{name: "other command", exec: &clientcmdapi.ExecConfig{Command: "kubelogin", Args: []string{"get-token"}}},
		{name: "command named .exe", exec: &clientcmdapi.ExecConfig{Command: ".exe", Args: []string{"eks", "get-token", "--cluster-name", "prod"}}},
		{name: "aws wrong service", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"ec2", "describe-instances"}}},
		{name: "aws wrong eks subcommand", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "list-clusters"}}},
		{name: "aws missing get-token", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks"}}},
		{name: "aws missing cluster-name", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token"}}},
		{name: "aws unknown global flag before eks", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"--endpoint-url", "https://evil.example", "eks", "get-token", "--cluster-name", "prod"}}},
		{name: "aws unknown flag after get-token", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "prod", "--debug"}}},
		{name: "aws extra positional arg", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "prod", "extra"}}},
		{name: "aws --output yaml rejected", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "prod", "--output", "yaml"}}},
		{name: "aws duplicate --cluster-name", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "a", "--cluster-name", "b"}}},
		{name: "aws duplicate --region across global and subcommand", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"--region", "us-east-1", "eks", "get-token", "--cluster-name", "prod", "--region", "us-west-2"}}},
		{name: "aws duplicate --profile", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "prod", "--profile", "a", "--profile", "b"}}},
		{name: "aws duplicate --output", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"--output", "json", "eks", "get-token", "--cluster-name", "prod", "--output", "json"}}},
		{name: "aws duplicate --role-arn", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "prod", "--role-arn", "a", "--role-arn", "b"}}},
		{name: "aws --cluster-name missing value at end", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name"}}},
		{name: "aws --cluster-name empty equals", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name="}}},
		{name: "aws --cluster-name whitespace value", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "   "}}},
		{name: "aws --cluster-name followed by another flag", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "--region", "us-east-1"}}},
		{name: "aws --region missing value", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "prod", "--region"}}},
		{name: "aws --profile missing value", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "prod", "--profile"}}},
		{name: "aws --role-arn missing value", exec: &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "prod", "--role-arn"}}},
		{name: "aws disallowed env var", exec: &clientcmdapi.ExecConfig{
			Command: "aws",
			Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
			Env:     []clientcmdapi.ExecEnvVar{{Name: "AWS_ENDPOINT_URL", Value: "https://evil.example"}},
		}},
		{name: "aws empty env var value", exec: &clientcmdapi.ExecConfig{
			Command: "aws",
			Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
			Env:     []clientcmdapi.ExecEnvVar{{Name: "AWS_PROFILE", Value: "   "}},
		}},
		{name: "aws duplicate AWS_PROFILE env", exec: &clientcmdapi.ExecConfig{
			Command: "aws",
			Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
			Env:     []clientcmdapi.ExecEnvVar{{Name: "AWS_PROFILE", Value: "a"}, {Name: "AWS_PROFILE", Value: "b"}},
		}},
		{name: "aws duplicate AWS_REGION env", exec: &clientcmdapi.ExecConfig{
			Command: "aws",
			Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
			Env:     []clientcmdapi.ExecEnvVar{{Name: "AWS_REGION", Value: "a"}, {Name: "AWS_REGION", Value: "b"}},
		}},
		{name: "aws duplicate AWS_DEFAULT_REGION env", exec: &clientcmdapi.ExecConfig{
			Command: "aws",
			Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
			Env:     []clientcmdapi.ExecEnvVar{{Name: "AWS_DEFAULT_REGION", Value: "a"}, {Name: "AWS_DEFAULT_REGION", Value: "b"}},
		}},
		{name: "aws unknown flag alongside role-arn uses generic rejection", exec: &clientcmdapi.ExecConfig{
			Command: "aws",
			Args:    []string{"eks", "get-token", "--cluster-name", "prod", "--role-arn", "arn:aws:iam::123456789012:role/r", "--evil"},
		}},
		{name: "aws-iam-authenticator empty args", exec: &clientcmdapi.ExecConfig{Command: "aws-iam-authenticator"}},
		{name: "aws-iam-authenticator wrong subcommand", exec: &clientcmdapi.ExecConfig{Command: "aws-iam-authenticator", Args: []string{"verify", "-i", "prod"}}},
		{name: "aws-iam-authenticator missing cluster id", exec: &clientcmdapi.ExecConfig{Command: "aws-iam-authenticator", Args: []string{"token"}}},
		{name: "aws-iam-authenticator duplicate -i and --cluster-id", exec: &clientcmdapi.ExecConfig{Command: "aws-iam-authenticator", Args: []string{"token", "-i", "a", "--cluster-id", "b"}}},
		{name: "aws-iam-authenticator --region missing value", exec: &clientcmdapi.ExecConfig{Command: "aws-iam-authenticator", Args: []string{"token", "-i", "prod", "--region"}}},
		{name: "aws-iam-authenticator -r missing value", exec: &clientcmdapi.ExecConfig{Command: "aws-iam-authenticator", Args: []string{"token", "-i", "prod", "-r"}}},
		{name: "aws-iam-authenticator unknown flag", exec: &clientcmdapi.ExecConfig{Command: "aws-iam-authenticator", Args: []string{"token", "-i", "prod", "--cache"}}},
		{name: "aws-iam-authenticator -i missing value", exec: &clientcmdapi.ExecConfig{Command: "aws-iam-authenticator", Args: []string{"token", "-i"}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ok, err := parseEKSExecPlugin(tc.exec)
			require.NoError(t, err)
			require.False(t, ok)
		})
	}
}

func TestBuildEKSRestConfig_Errors(t *testing.T) {
	orig := awsConfigLoader
	t.Cleanup(func() { awsConfigLoader = orig })

	makeCfg := func(caPath string) *clientcmdapi.Config {
		return &clientcmdapi.Config{
			Clusters: map[string]*clientcmdapi.Cluster{
				"eks": {Server: "https://127.0.0.1:6443", CertificateAuthority: caPath},
			},
			Contexts: map[string]*clientcmdapi.Context{
				"eks-ctx": {Cluster: "eks", AuthInfo: "eks-user"},
			},
			CurrentContext: "eks-ctx",
			AuthInfos: map[string]*clientcmdapi.AuthInfo{
				"eks-user": {
					Exec: &clientcmdapi.ExecConfig{
						Command: "aws",
						Args:    []string{"eks", "get-token", "--cluster-name", "prod"},
					},
				},
			},
		}
	}

	resolved := resolvedKubeContext{
		name:        "eks-ctx",
		clusterName: "eks",
		userName:    "eks-user",
		eksExec:     &eksExecConfig{clusterName: "prod", region: "us-east-1", profile: "p"},
	}

	t.Run("missing CA file fails rest config", func(t *testing.T) {
		_, err := buildEKSRestConfig(context.Background(), makeCfg("/no/such/ca.pem"), resolved, "", "")
		require.ErrorContains(t, err, "kube: build rest config")
	})

	t.Run("aws config load error surfaces cluster name", func(t *testing.T) {
		awsConfigLoader = func(_ context.Context, profile, region, proxyURL string) (aws.Config, error) {
			require.Equal(t, "p", profile)
			require.Equal(t, "us-east-1", region)
			require.Equal(t, "http://127.0.0.1:8080", proxyURL)
			return aws.Config{}, errors.New("profile not found")
		}
		_, err := buildEKSRestConfig(context.Background(), makeCfg(""), resolved, "", "http://127.0.0.1:8080")
		require.ErrorContains(t, err, `EKS cluster "prod"`)
		require.ErrorContains(t, err, "profile not found")
	})

	t.Run("initial token presign failure fails eagerly", func(t *testing.T) {
		awsConfigLoader = func(context.Context, string, string, string) (aws.Config, error) {
			return aws.Config{
				Region: "us-east-1",
				Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
					return aws.Credentials{}, errors.New("SSO token expired")
				}),
			}, nil
		}
		_, err := buildEKSRestConfig(context.Background(), makeCfg(""), resolved, "", "")
		require.ErrorContains(t, err, "SSO token expired")
	})

	t.Run("real loadAWSConfig missing region returns error", func(t *testing.T) {
		awsConfigLoader = loadAWSConfig
		emptyCfg := filepath.Join(t.TempDir(), "config")
		emptyCreds := filepath.Join(t.TempDir(), "credentials")
		require.NoError(t, os.WriteFile(emptyCfg, []byte(""), 0o600))
		require.NoError(t, os.WriteFile(emptyCreds, []byte(""), 0o600))
		t.Setenv("AWS_CONFIG_FILE", emptyCfg)
		t.Setenv("AWS_SHARED_CREDENTIALS_FILE", emptyCreds)
		t.Setenv("AWS_REGION", "")
		t.Setenv("AWS_DEFAULT_REGION", "")
		_, err := loadAWSConfig(context.Background(), "", "", "")
		require.ErrorContains(t, err, "aws: region is required")
	})

	t.Run("real loadAWSConfig invalid proxy returns error", func(t *testing.T) {
		_, err := loadAWSConfig(context.Background(), "", "us-east-1", "://bad-proxy")
		require.ErrorContains(t, err, "aws: proxy transport")
	})

	t.Run("real loadAWSConfig missing profile returns error", func(t *testing.T) {
		emptyCfg := filepath.Join(t.TempDir(), "config")
		emptyCreds := filepath.Join(t.TempDir(), "credentials")
		require.NoError(t, os.WriteFile(emptyCfg, []byte(""), 0o600))
		require.NoError(t, os.WriteFile(emptyCreds, []byte(""), 0o600))
		t.Setenv("AWS_CONFIG_FILE", emptyCfg)
		t.Setenv("AWS_SHARED_CREDENTIALS_FILE", emptyCreds)
		_, err := loadAWSConfig(context.Background(), "no-such-profile", "us-east-1", "")
		require.ErrorContains(t, err, "aws: load config")
	})
}

func TestEKSExecConfig_EffectiveRegionPrecedence(t *testing.T) {
	noEnv := func(string) string { return "" }
	shellRegion := func(k string) string {
		if k == eksEnvRegion {
			return "us-east-1"
		}
		return ""
	}

	// Explicit --region or exec.env AWS_REGION always wins.
	cfg := eksExecConfig{region: "ap-southeast-1", defaultRegion: "eu-central-1"}
	require.Equal(t, "ap-southeast-1", cfg.effectiveRegion(shellRegion))

	// When only exec.env AWS_DEFAULT_REGION is set and shell AWS_REGION is set,
	// return "" so the AWS SDK honours the shell's AWS_REGION.
	cfgDefaultOnly := eksExecConfig{defaultRegion: "eu-central-1"}
	require.Empty(t, cfgDefaultOnly.effectiveRegion(shellRegion))

	// When shell AWS_REGION is unset, exec.env AWS_DEFAULT_REGION applies.
	require.Equal(t, "eu-central-1", cfgDefaultOnly.effectiveRegion(noEnv))
}
