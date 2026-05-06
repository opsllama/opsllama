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

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// Kubernetes naming rules (authoritative):
// https://kubernetes.io/docs/concepts/overview/working-with-objects/names/
//
// - Namespace names are RFC 1123 DNS labels: ≤63 chars, no dots.
// - Most object names (pods, workloads, etc.) are RFC 1123 DNS subdomains:
//   ≤253 chars, lowercase alphanumeric, '-' or '.', each dot-separated segment
//   is a DNS label.

func envelopeDNS1123Errors(field string, errs []string) *tools.Envelope {
	if len(errs) == 0 {
		return nil
	}
	msg := strings.Join(errs, "; ")
	return &tools.Envelope{
		Outcome: tools.OutcomeInvalidArgs,
		Summary: field + " is not a valid RFC 1123 DNS label: " + msg,
		Error:   msg,
	}
}

func envelopeDNS1123SubdomainErrors(field string, errs []string) *tools.Envelope {
	if len(errs) == 0 {
		return nil
	}
	msg := strings.Join(errs, "; ")
	return &tools.Envelope{
		Outcome: tools.OutcomeInvalidArgs,
		Summary: field + " is not a valid RFC 1123 DNS subdomain name: " + msg,
		Error:   msg,
	}
}

// validateNamespaceLabel validates a non-empty namespace string.
func validateNamespaceLabel(ns string) *tools.Envelope {
	return envelopeDNS1123Errors("namespace", validation.IsDNS1123Label(ns))
}

// validateOptionalNamespaceLabel validates namespace when non-empty.
// Empty string means “all namespaces” for list-style tools.
func validateOptionalNamespaceLabel(ns string) *tools.Envelope {
	if ns == "" {
		return nil
	}
	return validateNamespaceLabel(ns)
}

// validateDNS1123Subdomain validates pod / workload / rollout resource names.
func validateDNS1123Subdomain(field string, name string) *tools.Envelope {
	return envelopeDNS1123SubdomainErrors(field, validation.IsDNS1123Subdomain(name))
}

// validateDNS1123LabelOptional validates an optional label-shaped field (e.g. container name).
func validateDNS1123LabelOptional(field string, s string) *tools.Envelope {
	if s == "" {
		return nil
	}
	return envelopeDNS1123Errors(field, validation.IsDNS1123Label(s))
}
