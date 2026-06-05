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

package lambda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// GetFunctionArgs holds the arguments for lambda_get_function.
type GetFunctionArgs struct {
	FunctionName string `json:"function_name"`
}

// GetFunctionTool implements lambda_get_function.
type GetFunctionTool struct{}

// Name returns the tool identifier.
func (GetFunctionTool) Name() string { return "lambda_get_function" }

// Description returns a short summary for the model.
func (GetFunctionTool) Description() string {
	return "Get configuration details for an AWS Lambda function, version, or alias. Returns runtime, memory, timeout, handler, state/reason, layers, and VPC configuration. Read-only. Requires --enable-lambda."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetFunctionTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"function_name":{"type":"string","description":"The name of the Lambda function, version ARN, or alias ARN (e.g. 'my-function' or 'arn:aws:lambda:us-east-1:123456789012:function:my-function:prod')","minLength":1,"maxLength":140}
		},
		"required":["function_name"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetFunctionTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetFunctionArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
	}
	a.FunctionName = strings.TrimSpace(a.FunctionName)
	if a.FunctionName == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "function_name is required"}
	}
	if len(a.FunctionName) > maxFunctionNameLen {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: fmt.Sprintf("function_name must be ≤%d characters", maxFunctionNameLen)}
	}
	return a, nil
}

// FunctionDetails is the structured output returned to the model.
type FunctionDetails struct {
	FunctionName string         `json:"function_name"`
	FunctionArn  string         `json:"function_arn,omitempty"`
	Runtime      string         `json:"runtime,omitempty"`
	MemorySize   int32          `json:"memory_size,omitempty"`
	Timeout      int32          `json:"timeout_seconds,omitempty"`
	Handler      string         `json:"handler,omitempty"`
	LastModified string         `json:"last_modified,omitempty"`
	State        string         `json:"state,omitempty"`
	StateReason  string         `json:"state_reason,omitempty"`
	Layers       []string       `json:"layers,omitempty"`
	VPCConfig    *VPCConfigInfo `json:"vpc_config,omitempty"`
	Concurrency  *int32         `json:"concurrency,omitempty"`
	CodeSize     int64          `json:"code_size,omitempty"`
	CodeSource   string         `json:"code_source,omitempty"` // "GetFunction" or "GetFunctionConfiguration" (fallback)
}

// VPCConfigInfo exposes subnet and security group details.
type VPCConfigInfo struct {
	VpcID            string   `json:"vpc_id,omitempty"`
	SubnetIDs        []string `json:"subnet_ids,omitempty"`
	SecurityGroupIDs []string `json:"security_group_ids,omitempty"`
}

// Execute runs the tool and returns an envelope.
func (GetFunctionTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	client, env := requireLambda(deps, "lambda_get_function")
	if env != nil {
		return *env, nil
	}
	a := args.(GetFunctionArgs)

	// Attempt GetFunction first to get complete metadata (including concurrency and code size)
	var getFuncOut *lambda.GetFunctionOutput
	var getFuncErr error

	res, err := withLambdaBreaker(deps, func() (any, error) {
		return client.GetFunction(ctx, &lambda.GetFunctionInput{FunctionName: aws.String(a.FunctionName)})
	})
	if err != nil {
		var notFound *types.ResourceNotFoundException
		if errors.As(err, &notFound) {
			return *notFoundEnvelope(a.FunctionName), nil
		}
		getFuncErr = err
	} else {
		getFuncOut = res.(*lambda.GetFunctionOutput)
	}

	var details FunctionDetails

	// Fallback to GetFunctionConfiguration if GetFunction fails with AccessDenied
	if getFuncErr != nil && (strings.Contains(getFuncErr.Error(), "AccessDenied") || strings.Contains(getFuncErr.Error(), "Unauthorized")) {
		resConf, errConf := withLambdaBreaker(deps, func() (any, error) {
			return client.GetFunctionConfiguration(ctx, &lambda.GetFunctionConfigurationInput{FunctionName: aws.String(a.FunctionName)})
		})
		if errConf != nil {
			var nf *types.ResourceNotFoundException
			if errors.As(errConf, &nf) {
				return *notFoundEnvelope(a.FunctionName), nil
			}
			return tools.MapExecutionError(errConf, "Lambda GetFunctionConfiguration failed")
		}

		outConf := resConf.(*lambda.GetFunctionConfigurationOutput)
		details = mapConfigurationToDetails(outConf)
		details.CodeSource = "GetFunctionConfiguration"
	} else if getFuncErr != nil {
		return tools.MapExecutionError(getFuncErr, "Lambda GetFunction failed")
	} else {
		// Populate from GetFunctionOutput
		details = mapTypesConfigurationToDetails(getFuncOut.Configuration)
		details.CodeSource = "GetFunction"
		if getFuncOut.Concurrency != nil {
			details.Concurrency = getFuncOut.Concurrency.ReservedConcurrentExecutions
		}
		if getFuncOut.Configuration != nil {
			details.CodeSize = getFuncOut.Configuration.CodeSize
		}
	}

	data, truncated := tools.TruncateForModel(details, deps.Limits.MaxToolBytes)
	summary := fmt.Sprintf("Retrieved configuration details for Lambda function %q (source: %s)",
		tools.ScrubRedact(details.FunctionName), details.CodeSource)
	if truncated {
		summary += " (output truncated to byte limit)"
	}

	return tools.Envelope{
		Outcome:   tools.OutcomeOK,
		Summary:   summary,
		Data:      data,
		Truncated: truncated,
		NextTools: []string{"lambda_get_invocation_metrics", "lambda_describe_event_source_mappings", "lambda_query_error_logs"},
	}, nil
}

func mapConfigurationToDetails(conf *lambda.GetFunctionConfigurationOutput) FunctionDetails {
	if conf == nil {
		return FunctionDetails{}
	}

	var layers []string
	for _, lay := range conf.Layers {
		layers = append(layers, aws.ToString(lay.Arn))
	}

	var vpc *VPCConfigInfo
	if conf.VpcConfig != nil {
		vpc = &VPCConfigInfo{
			VpcID:            aws.ToString(conf.VpcConfig.VpcId),
			SubnetIDs:        conf.VpcConfig.SubnetIds,
			SecurityGroupIDs: conf.VpcConfig.SecurityGroupIds,
		}
	}

	return FunctionDetails{
		FunctionName: aws.ToString(conf.FunctionName),
		FunctionArn:  aws.ToString(conf.FunctionArn),
		Runtime:      string(conf.Runtime),
		MemorySize:   aws.ToInt32(conf.MemorySize),
		Timeout:      aws.ToInt32(conf.Timeout),
		Handler:      aws.ToString(conf.Handler),
		LastModified: aws.ToString(conf.LastModified),
		State:        string(conf.State),
		StateReason:  aws.ToString(conf.StateReason),
		Layers:       layers,
		VPCConfig:    vpc,
	}
}

func mapTypesConfigurationToDetails(conf *types.FunctionConfiguration) FunctionDetails {
	if conf == nil {
		return FunctionDetails{}
	}

	var layers []string
	for _, lay := range conf.Layers {
		layers = append(layers, aws.ToString(lay.Arn))
	}

	var vpc *VPCConfigInfo
	if conf.VpcConfig != nil {
		vpc = &VPCConfigInfo{
			VpcID:            aws.ToString(conf.VpcConfig.VpcId),
			SubnetIDs:        conf.VpcConfig.SubnetIds,
			SecurityGroupIDs: conf.VpcConfig.SecurityGroupIds,
		}
	}

	return FunctionDetails{
		FunctionName: aws.ToString(conf.FunctionName),
		FunctionArn:  aws.ToString(conf.FunctionArn),
		Runtime:      string(conf.Runtime),
		MemorySize:   aws.ToInt32(conf.MemorySize),
		Timeout:      aws.ToInt32(conf.Timeout),
		Handler:      aws.ToString(conf.Handler),
		LastModified: aws.ToString(conf.LastModified),
		State:        string(conf.State),
		StateReason:  aws.ToString(conf.StateReason),
		Layers:       layers,
		VPCConfig:    vpc,
	}
}
