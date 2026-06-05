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

// Package lambda provides diagnostic tools for AWS Lambda functions.
package lambda

import (
	"fmt"
	"strings"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	// defaultMetricPeriod is the aggregation period (seconds) used for metrics when not overridden.
	defaultMetricPeriod = 60
	// maxFunctionNameLen is the maximum length of a Lambda function name or ARN.
	maxFunctionNameLen = 140
)

// requireLambda returns the Lambda client or a standard error envelope if not configured.
func requireLambda(deps tools.Deps, tool string) (clients.LambdaAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.Lambda == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-lambda and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.Lambda, nil
}

// withLambdaBreaker routes fn through the dedicated Lambda circuit breaker when configured.
func withLambdaBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.Lambda != nil {
		return guard.Execute(deps.Breakers.Lambda, fn)
	}
	return fn()
}

// functionNameFromARN extracts the short function name from a Lambda function ARN or version/alias qualifier.
func functionNameFromARN(arn string) string {
	arn = strings.TrimSpace(arn)
	if strings.HasPrefix(arn, "arn:") {
		parts := strings.Split(arn, ":")
		if len(parts) >= 7 && parts[2] == "lambda" && parts[5] == "function" {
			return parts[6]
		}
	}
	// Handle function-name:version or function-name:alias
	if !strings.HasPrefix(arn, "arn:") {
		if idx := strings.Index(arn, ":"); idx != -1 {
			return arn[:idx]
		}
	}
	return arn
}

// notFoundEnvelope returns a clean not found envelope for a missing Lambda function.
func notFoundEnvelope(functionName string) *tools.Envelope {
	return &tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: fmt.Sprintf("No Lambda function found with name %q", tools.ScrubRedact(functionName)),
	}
}

// validateFunctionName validates and trims the function name, returning an invalid args envelope if it is empty or too long.
func validateFunctionName(name string) (string, *tools.Envelope) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "function_name is required"}
	}
	if len(name) > maxFunctionNameLen {
		return "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("function_name must be ≤%d characters", maxFunctionNameLen)}
	}
	return name, nil
}
