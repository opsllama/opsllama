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
	"fmt"
	"strings"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const (
	eksAWSCommand           = "aws"
	eksIAMAuthenticatorCmd  = "aws-iam-authenticator"
	eksAllowedOutputFormat  = "json"
	eksEnvProfile           = "AWS_PROFILE"
	eksEnvRegion            = "AWS_REGION"
	eksEnvDefaultRegion     = "AWS_DEFAULT_REGION"
	eksWindowsExecutableExt = ".exe"
)

// awsConfigLoader is a test seam for loadAWSConfig.
var awsConfigLoader = loadAWSConfig

// eksExecConfig holds the validated parameters extracted from a recognised EKS
// kubeconfig exec credential plugin entry.
type eksExecConfig struct {
	clusterName   string
	region        string
	defaultRegion string
	profile       string
}

func (c eksExecConfig) effectiveRegion(getenv func(string) string) string {
	if c.region != "" {
		return c.region
	}
	if getenv(eksEnvRegion) != "" {
		return ""
	}
	return c.defaultRegion
}

type eksExecEnv struct {
	profile       string
	region        string
	defaultRegion string
}

type parsedEKSArgs struct {
	clusterName         string
	region              string
	profile             string
	output              string
	unsupportedRoleFlag string
}

// parseEKSExecPlugin checks whether exec matches one of the two recognised EKS
// credential plugin forms:
//
//   - aws [--region R] [--profile P] [--output json] eks get-token --cluster-name C [--region R] [--profile P] [--output json]
//   - aws-iam-authenticator token -i C [--region R]  (or --cluster-id C)
//
// Both "--flag value" and "--flag=value" forms are accepted, along with bare
// command names or absolute POSIX/Windows paths (including a trailing ".exe").
// Only AWS_PROFILE, AWS_REGION, and AWS_DEFAULT_REGION are permitted in exec.Env.
//
// If exec is not a recognised form (including unknown flags, extra positional
// arguments, missing cluster name, or disallowed env entries), it returns
// (zero, false, nil) so the caller rejects it with the standard exec-plugin
// error. If exec is otherwise valid except for an explicit role-assumption flag
// (--role-arn, -r, or --role), it returns (zero, true, err) with an actionable
// message.
func parseEKSExecPlugin(exec *clientcmdapi.ExecConfig) (eksExecConfig, bool, error) {
	if exec == nil || !isAllowedEKSCommandPath(exec.Command) {
		return eksExecConfig{}, false, nil
	}

	var (
		parsed parsedEKSArgs
		ok     bool
	)
	switch execCommandBase(exec.Command) {
	case eksAWSCommand:
		parsed, ok = parseAWSGetTokenArgs(exec.Args)
	case eksIAMAuthenticatorCmd:
		parsed, ok = parseIAMAuthenticatorArgs(exec.Args)
	default:
		return eksExecConfig{}, false, nil
	}
	if !ok || parsed.clusterName == "" {
		return eksExecConfig{}, false, nil
	}

	env, ok := parseEKSExecEnv(exec.Env)
	if !ok {
		return eksExecConfig{}, false, nil
	}

	if parsed.unsupportedRoleFlag != "" {
		return eksExecConfig{}, true, fmt.Errorf(
			"exec plugin uses %s which is not supported in-process; configure role_arn and source_profile in your AWS profile or use --cluster/--region instead",
			parsed.unsupportedRoleFlag,
		)
	}

	region := parsed.region
	if region == "" {
		region = env.region
	}
	profile := parsed.profile
	if profile == "" {
		profile = env.profile
	}

	return eksExecConfig{
		clusterName:   parsed.clusterName,
		region:        region,
		defaultRegion: env.defaultRegion,
		profile:       profile,
	}, true, nil
}

// isAllowedEKSCommandPath accepts bare command names (no path separators) and
// absolute POSIX or Windows paths, rejecting relative paths such as "./aws".
func isAllowedEKSCommandPath(cmd string) bool {
	if cmd == "" {
		return false
	}
	if strings.ContainsAny(cmd, `/\`) {
		return strings.HasPrefix(cmd, "/") || isWindowsAbsPath(cmd)
	}
	return true
}

func isWindowsAbsPath(p string) bool {
	return len(p) >= 3 &&
		((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) &&
		p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// execCommandBase returns the final path segment of cmd (handling both POSIX
// and Windows separators) with any trailing case-insensitive ".exe" stripped.
func execCommandBase(cmd string) string {
	base := cmd
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	if len(base) > len(eksWindowsExecutableExt) &&
		strings.EqualFold(base[len(base)-len(eksWindowsExecutableExt):], eksWindowsExecutableExt) {
		base = base[:len(base)-len(eksWindowsExecutableExt)]
	}
	return base
}

func parseAWSGetTokenArgs(args []string) (parsedEKSArgs, bool) {
	var parsed parsedEKSArgs
	i := 0

	// aws eks update-kubeconfig commonly emits global flags such as --region
	// before "eks get-token".
	for i < len(args) {
		if args[i] == "eks" {
			break
		}
		next, ok := parseAWSGlobalFlag(args, i, &parsed)
		if !ok {
			return parsedEKSArgs{}, false
		}
		i = next + 1
	}

	if i+1 >= len(args) || args[i] != "eks" || args[i+1] != "get-token" {
		return parsedEKSArgs{}, false
	}
	i += 2

	for i < len(args) {
		name, inlineVal, hasEq := splitFlag(args[i])
		switch name {
		case "--cluster-name":
			val, next, ok := consumeFlagValue(args, i, inlineVal, hasEq)
			if !ok || !setFlag(&parsed.clusterName, val) {
				return parsedEKSArgs{}, false
			}
			i = next + 1
		case "--role-arn":
			_, next, ok := consumeFlagValue(args, i, inlineVal, hasEq)
			if !ok || !setFlag(&parsed.unsupportedRoleFlag, name) {
				return parsedEKSArgs{}, false
			}
			i = next + 1
		default:
			next, ok := parseAWSGlobalFlag(args, i, &parsed)
			if !ok {
				return parsedEKSArgs{}, false
			}
			i = next + 1
		}
	}

	return parsed, true
}

func parseAWSGlobalFlag(args []string, i int, parsed *parsedEKSArgs) (int, bool) {
	name, inlineVal, hasEq := splitFlag(args[i])
	switch name {
	case "--region":
		val, next, ok := consumeFlagValue(args, i, inlineVal, hasEq)
		if !ok || !setFlag(&parsed.region, val) {
			return i, false
		}
		return next, true
	case "--profile":
		val, next, ok := consumeFlagValue(args, i, inlineVal, hasEq)
		if !ok || !setFlag(&parsed.profile, val) {
			return i, false
		}
		return next, true
	case "--output":
		val, next, ok := consumeFlagValue(args, i, inlineVal, hasEq)
		if !ok || val != eksAllowedOutputFormat || !setFlag(&parsed.output, val) {
			return i, false
		}
		return next, true
	default:
		return i, false
	}
}

func parseIAMAuthenticatorArgs(args []string) (parsedEKSArgs, bool) {
	if len(args) == 0 || args[0] != "token" {
		return parsedEKSArgs{}, false
	}

	var parsed parsedEKSArgs
	for i := 1; i < len(args); {
		name, inlineVal, hasEq := splitFlag(args[i])
		switch name {
		case "-i", "--cluster-id":
			val, next, ok := consumeFlagValue(args, i, inlineVal, hasEq)
			if !ok || !setFlag(&parsed.clusterName, val) {
				return parsedEKSArgs{}, false
			}
			i = next + 1
		case "--region":
			val, next, ok := consumeFlagValue(args, i, inlineVal, hasEq)
			if !ok || !setFlag(&parsed.region, val) {
				return parsedEKSArgs{}, false
			}
			i = next + 1
		case "-r", "--role":
			_, next, ok := consumeFlagValue(args, i, inlineVal, hasEq)
			if !ok || !setFlag(&parsed.unsupportedRoleFlag, name) {
				return parsedEKSArgs{}, false
			}
			i = next + 1
		default:
			return parsedEKSArgs{}, false
		}
	}

	return parsed, true
}

func parseEKSExecEnv(env []clientcmdapi.ExecEnvVar) (eksExecEnv, bool) {
	var out eksExecEnv
	for _, e := range env {
		if strings.TrimSpace(e.Value) == "" {
			return eksExecEnv{}, false
		}
		switch e.Name {
		case eksEnvProfile:
			if !setFlag(&out.profile, e.Value) {
				return eksExecEnv{}, false
			}
		case eksEnvRegion:
			if !setFlag(&out.region, e.Value) {
				return eksExecEnv{}, false
			}
		case eksEnvDefaultRegion:
			if !setFlag(&out.defaultRegion, e.Value) {
				return eksExecEnv{}, false
			}
		default:
			return eksExecEnv{}, false
		}
	}
	return out, true
}

func splitFlag(arg string) (name, val string, hasEq bool) {
	if idx := strings.IndexByte(arg, '='); idx >= 0 {
		return arg[:idx], arg[idx+1:], true
	}
	return arg, "", false
}

func consumeFlagValue(args []string, i int, inlineVal string, hasEq bool) (string, int, bool) {
	if hasEq {
		if strings.TrimSpace(inlineVal) == "" {
			return "", i, false
		}
		return inlineVal, i, true
	}
	if i+1 >= len(args) {
		return "", i, false
	}
	val := args[i+1]
	if strings.TrimSpace(val) == "" || strings.HasPrefix(val, "-") {
		return "", i, false
	}
	return val, i + 1, true
}

func setFlag(dst *string, val string) bool {
	if *dst != "" {
		return false
	}
	*dst = val
	return true
}
