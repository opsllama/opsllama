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

package helm

import (
	"errors"
	"fmt"
	"strings"

	helmdriver "helm.sh/helm/v3/pkg/storage/driver"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/opsllama/opsllama/internal/tools"
)

// errNoSuchRevision is returned by findTargetManifest when the requested
// revision number does not exist in the release history.
var errNoSuchRevision = errors.New("no such revision")

// validateNamespaceAndRelease validates that both namespace and release names conform to DNS specs.
func validateNamespaceAndRelease(namespace, release string) *tools.Envelope {
	if namespace == "" {
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace is required"}
	}
	if errs := validation.IsDNS1123Label(namespace); len(errs) > 0 {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "namespace is not a valid RFC 1123 DNS label: " + strings.Join(errs, "; "),
		}
	}
	if release == "" {
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "release is required"}
	}
	if errs := validation.IsDNS1123Subdomain(release); len(errs) > 0 {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "release is not a valid RFC 1123 DNS subdomain: " + strings.Join(errs, "; "),
		}
	}
	return nil
}

// mapHelmError maps standard Helm storage/Kubernetes errors to a tools.Envelope outcome.
func mapHelmError(err error, namespace, release string) tools.Envelope {
	if errors.Is(err, helmdriver.ErrReleaseNotFound) || errors.Is(err, helmdriver.ErrNoDeployedReleases) || errors.Is(err, errNoSuchRevision) {
		if release == "" {
			return tools.Envelope{
				Outcome: tools.OutcomeNotFound,
				Summary: fmt.Sprintf("helm releases in namespace %q: %s", namespace, err.Error()),
			}
		}
		return tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: fmt.Sprintf("release %s/%s: %s", namespace, release, err.Error()),
		}
	}
	if k8serrors.IsNotFound(err) {
		if release == "" {
			return tools.Envelope{
				Outcome: tools.OutcomeNotFound,
				Summary: fmt.Sprintf("helm releases in namespace %q: %s", namespace, err.Error()),
			}
		}
		return tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: fmt.Sprintf("release %s/%s: %s", namespace, release, err.Error()),
		}
	}
	if k8serrors.IsUnauthorized(err) {
		return tools.Envelope{Outcome: tools.OutcomeBlocked, Summary: tools.SummaryKubeUnauthorized, Error: err.Error()}
	}
	if k8serrors.IsForbidden(err) {
		return tools.Envelope{Outcome: tools.OutcomeBlocked, Summary: err.Error(), Error: err.Error()}
	}
	return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error()}
}
