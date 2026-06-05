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
	"testing"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestFunctionNameFromARN(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "Commercial partition ARN",
			input:    "arn:aws:lambda:us-east-1:123456789012:function:my-function",
			expected: "my-function",
		},
		{
			name:     "GovCloud partition ARN",
			input:    "arn:aws-us-gov:lambda:us-gov-west-1:123456789012:function:my-gov-function",
			expected: "my-gov-function",
		},
		{
			name:     "China partition ARN with version",
			input:    "arn:aws-cn:lambda:cn-north-1:123456789012:function:my-cn-function:42",
			expected: "my-cn-function",
		},
		{
			name:     "Simple function name",
			input:    "my-simple-function",
			expected: "my-simple-function",
		},
		{
			name:     "Simple function name with version",
			input:    "my-simple-function:1",
			expected: "my-simple-function",
		},
		{
			name:     "Simple function name with alias",
			input:    "my-simple-function:prod",
			expected: "my-simple-function",
		},
		{
			name:     "Non-lambda ARN should fall through",
			input:    "arn:aws:s3:::my-bucket",
			expected: "arn:aws:s3:::my-bucket",
		},
		{
			name:     "Invalid ARN should fall through",
			input:    "arn:invalid",
			expected: "arn:invalid",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := functionNameFromARN(tt.input)
			if got != tt.expected {
				t.Errorf("functionNameFromARN(%q) = %q; want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestMapConfigurationToDetails_Nil(t *testing.T) {
	d1 := mapConfigurationToDetails(nil)
	if d1.FunctionName != "" {
		t.Errorf("expected empty FunctionDetails on nil input")
	}

	d2 := mapTypesConfigurationToDetails(nil)
	if d2.FunctionName != "" {
		t.Errorf("expected empty FunctionDetails on nil input")
	}
}

func TestWithLambdaBreaker_NilBreaker(t *testing.T) {
	deps := tools.Deps{}
	res, err := withLambdaBreaker(deps, func() (any, error) {
		return "ok", nil
	})
	if err != nil || res != "ok" {
		t.Errorf("expected withLambdaBreaker to execute fn directly when breakers are missing")
	}
}
