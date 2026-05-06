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

package k8s

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/tools"
)

func TestValidateNamespaceLabel_Valid(t *testing.T) {
	require.Nil(t, validateNamespaceLabel("default"))
	require.Nil(t, validateNamespaceLabel("sre-demo"))
	require.Nil(t, validateNamespaceLabel("a"))
	require.Nil(t, validateNamespaceLabel("ns-1"))
}

func TestValidateNamespaceLabel_Invalid(t *testing.T) {
	env := validateNamespaceLabel("BadCase")
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "namespace")
	assert.Contains(t, env.Summary, "DNS label")

	env = validateNamespaceLabel("has.dot")
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	long := strings.Repeat("a", 64)
	env = validateNamespaceLabel(long)
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestValidateOptionalNamespaceLabel(t *testing.T) {
	require.Nil(t, validateOptionalNamespaceLabel(""))
	require.Nil(t, validateOptionalNamespaceLabel("kube-system"))
	env := validateOptionalNamespaceLabel("Invalid_")
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestValidateDNS1123Subdomain_Valid(t *testing.T) {
	require.Nil(t, validateDNS1123Subdomain("pod", "my-pod"))
	require.Nil(t, validateDNS1123Subdomain("name", "web-7f9c8d-xfk2"))
	require.Nil(t, validateDNS1123Subdomain("name", "foo.bar.baz"))
}

func TestValidateDNS1123Subdomain_Invalid(t *testing.T) {
	env := validateDNS1123Subdomain("pod", "BAD")
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "pod")
	assert.Contains(t, env.Summary, "DNS subdomain")

	env = validateDNS1123Subdomain("name", strings.Repeat("a", 254))
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)

	env = validateDNS1123Subdomain("name", "bad..dots")
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
}

func TestValidateDNS1123LabelOptional(t *testing.T) {
	require.Nil(t, validateDNS1123LabelOptional("container", ""))
	require.Nil(t, validateDNS1123LabelOptional("container", "main"))

	env := validateDNS1123LabelOptional("container", "NO")
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "container")
}

func TestEnvelopeDNS1123Helpers_NoErrorsNil(t *testing.T) {
	require.Nil(t, envelopeDNS1123Errors("x", nil))
	require.Nil(t, envelopeDNS1123Errors("x", []string{}))
	require.Nil(t, envelopeDNS1123SubdomainErrors("y", nil))
	require.Nil(t, envelopeDNS1123SubdomainErrors("y", []string{}))
}

func TestEnvelopeDNS1123Helpers_WithErrors(t *testing.T) {
	env := envelopeDNS1123Errors("field", []string{"reason one", "reason two"})
	require.NotNil(t, env)
	assert.Equal(t, tools.OutcomeInvalidArgs, env.Outcome)
	assert.Contains(t, env.Summary, "field")
	assert.Contains(t, env.Error, "reason one")

	env = envelopeDNS1123SubdomainErrors("pod", []string{"too long"})
	require.NotNil(t, env)
	assert.Contains(t, env.Summary, "pod")
	assert.Contains(t, env.Summary, "DNS subdomain")
}
