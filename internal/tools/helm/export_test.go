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

// This file is compiled only during test runs (it ends in _test.go) and
// does not widen the production API. It exposes internal hooks needed by
// the external helm_test package.
package helm

import (
	apimeta "k8s.io/apimachinery/pkg/api/meta"

	helmstorage "helm.sh/helm/v3/pkg/storage"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// SetHelmStoreFn overrides the Helm store factory. Tests only.
func SetHelmStoreFn(fn func(tools.Deps, string) (*helmstorage.Storage, error)) {
	helmStoreFn = fn
}

// ResetHelmStoreFn restores the default Helm store factory. Tests only.
func ResetHelmStoreFn() { helmStoreFn = defaultHelmStore }

// SetBuildRESTMapperFn overrides the REST mapper factory. Tests only.
func SetBuildRESTMapperFn(fn func(tools.Deps) (apimeta.RESTMapper, error)) {
	buildRESTMapper = fn
}

// ResetBuildRESTMapperFn restores the default REST mapper factory. Tests only.
func ResetBuildRESTMapperFn() { buildRESTMapper = defaultBuildRESTMapper }

// SetRecordRollbackFn overrides the recordRollback implementation. Tests only.
func SetRecordRollbackFn(fn func(*helmstorage.Storage, string, int) error) {
	recordRollbackFn = fn
}

// ResetRecordRollbackFn restores the default recordRollback implementation. Tests only.
func ResetRecordRollbackFn() { recordRollbackFn = recordRollback }

// DefaultBuildRESTMapper exposes defaultBuildRESTMapper for direct unit testing.
var DefaultBuildRESTMapper = defaultBuildRESTMapper

// MapHelmError exposes mapHelmError for direct unit testing.
var MapHelmError = mapHelmError

// ScrubValues exposes scrubValues for direct unit testing.
var ScrubValues = scrubValues

// RecordRollback exposes recordRollback for direct unit testing.
var RecordRollback = recordRollback

// ErrNoSuchRevision exposes errNoSuchRevision for direct unit testing.
var ErrNoSuchRevision = errNoSuchRevision
