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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	helmrelease "helm.sh/helm/v3/pkg/release"
	helmstorage "helm.sh/helm/v3/pkg/storage"
	helmdriver "helm.sh/helm/v3/pkg/storage/driver"
	helmtime "helm.sh/helm/v3/pkg/time"

	"go.opentelemetry.io/otel/trace"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/discovery"
	memorycache "k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/restmapper"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// errNoSuchRevision is returned by findTargetManifest when the requested
// revision number does not exist in the release history.
var errNoSuchRevision = errors.New("no such revision")

// RollbackArgs holds the arguments for the helm_rollback tool.
type RollbackArgs struct {
	Namespace string `json:"namespace"`
	Release   string `json:"release"`
	Revision  int    `json:"revision,omitempty"`
}

// RollbackTool implements tools.Tool for helm_rollback.
type RollbackTool struct{}

// Name returns the tool identifier.
func (RollbackTool) Name() string { return "helm_rollback" }

// Description returns a short summary for the model.
func (RollbackTool) Description() string {
	return "Roll back a Helm release to a specified or the previous revision. Use only after confirming the current release is degraded. Requires --enable-helm-rollback."
}

// Schema returns the JSON Schema for the tool's arguments.
func (RollbackTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","minLength":1,"maxLength":63,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"},
			"release":{"type":"string","minLength":1,"maxLength":253,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$"},
			"revision":{"type":"integer","minimum":0,"description":"Target revision number; 0 (default) means the previous revision"}
		},
		"required":["namespace","release"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (RollbackTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a RollbackArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON", Error: err.Error()}
	}
	if a.Namespace == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "namespace is required"}
	}
	if errs := validation.IsDNS1123Label(a.Namespace); len(errs) > 0 {
		return nil, &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "namespace is not a valid RFC 1123 DNS label: " + strings.Join(errs, "; "),
		}
	}
	if a.Release == "" {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "release is required"}
	}
	if errs := validation.IsDNS1123Subdomain(a.Release); len(errs) > 0 {
		return nil, &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "release is not a valid RFC 1123 DNS subdomain: " + strings.Join(errs, "; "),
		}
	}
	if a.Revision < 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "revision must be >= 0"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (RollbackTool) applyManifestIfNotEmpty(ctx context.Context, manifest string, deps tools.Deps, namespace string) (tools.Envelope, error) {
	if strings.TrimSpace(manifest) == "" {
		return tools.Envelope{}, nil
	}

	if deps.Dynamic == nil {
		err := fmt.Errorf("kubernetes dynamic client unavailable")
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error()}, err
	}

	mapper, mapperErr := buildRESTMapper(deps)
	if mapperErr != nil {
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: fmt.Sprintf("build REST mapper: %v", mapperErr), Error: mapperErr.Error()}, mapperErr
	}

	rollbackErr := applyManifest(ctx, mapper, deps, namespace, manifest)
	if rollbackErr != nil {
		// Context errors propagate to the agent loop unchanged.
		if errors.Is(rollbackErr, context.Canceled) || errors.Is(rollbackErr, context.DeadlineExceeded) {
			return tools.Envelope{Outcome: tools.OutcomeError}, rollbackErr
		}
		// Only real Kubernetes API StatusErrors are classified via TryMapKubeError.
		// Non-API failures (YAML decode, GVR lookup, etc.) carry their own message.
		var statusErr *k8serrors.StatusError
		if errors.As(rollbackErr, &statusErr) {
			env, _ := tools.TryMapKubeError(rollbackErr)
			return env, rollbackErr
		}
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: rollbackErr.Error(), Error: rollbackErr.Error()}, rollbackErr
	}

	return tools.Envelope{}, nil
}

// Execute runs the tool and returns an envelope.
func (t RollbackTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(RollbackArgs)

	var rollbackErr error
	var env tools.Envelope

	defer func() {
		emitHelmAudit(ctx, deps, a.Namespace, a.Release, env.Outcome, rollbackErr)
	}()

	store, err := helmStoreFn(deps, a.Namespace)
	if err != nil {
		rollbackErr = err
		env = tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error()}
		return env, nil
	}

	targetRev, manifest, rollbackErr := findTargetManifest(store, a.Release, a.Revision)
	if rollbackErr != nil {
		env = mapHelmError(rollbackErr, a.Namespace, a.Release)
		return env, nil
	}

	env, rollbackErr = t.applyManifestIfNotEmpty(ctx, manifest, deps, a.Namespace)
	if rollbackErr != nil {
		// If it's a context error, propagate it
		if errors.Is(rollbackErr, context.Canceled) || errors.Is(rollbackErr, context.DeadlineExceeded) {
			return tools.Envelope{}, rollbackErr
		}
		return env, nil
	}

	if storeErr := recordRollbackFn(store, a.Release, targetRev); storeErr != nil {
		// Resources were applied but the Helm store record failed — the cluster is in
		// the rolled-back state but `helm list` will not reflect it. Expose this as an
		// error so callers know the operation is incomplete.
		rollbackErr = storeErr
		env = tools.Envelope{
			Outcome: tools.OutcomeError,
			Summary: fmt.Sprintf("applied rollback for %s/%s to revision %d but failed to update Helm store: %v", a.Namespace, a.Release, targetRev, storeErr),
			Error:   storeErr.Error(),
		}
		return env, nil
	}

	env = tools.Envelope{
		Outcome: tools.OutcomeOK,
		Summary: fmt.Sprintf("Rolled back release %s/%s to revision %d", a.Namespace, a.Release, targetRev),
	}
	return env, nil
}

// helmStoreFn builds a Helm storage backed by Kubernetes secrets.
// Overridden in tests via export_test.go.
var helmStoreFn = defaultHelmStore

func defaultHelmStore(deps tools.Deps, namespace string) (*helmstorage.Storage, error) {
	if deps.Kube == nil {
		return nil, fmt.Errorf("kubernetes client unavailable")
	}
	d := helmdriver.NewSecrets(deps.Kube.CoreV1().Secrets(namespace))
	return helmstorage.Init(d), nil
}

// buildRESTMapper creates a REST mapper from the configured REST config.
// Overridden in tests via export_test.go.
var buildRESTMapper = defaultBuildRESTMapper

func defaultBuildRESTMapper(deps tools.Deps) (apimeta.RESTMapper, error) {
	var dc discovery.DiscoveryInterface
	switch {
	case deps.RESTConfig != nil:
		var err error
		dc, err = discovery.NewDiscoveryClientForConfig(deps.RESTConfig)
		if err != nil {
			return nil, err
		}
	case deps.Kube != nil:
		dc = deps.Kube.Discovery()
	default:
		return nil, fmt.Errorf("kubernetes client unavailable; ensure cluster connection is established")
	}
	return restmapper.NewDeferredDiscoveryRESTMapper(memorycache.NewMemCacheClient(dc)), nil
}

// findTargetManifest returns the revision number and rendered manifest of the
// target release. revision=0 means "previous" (current version − 1).
func findTargetManifest(store *helmstorage.Storage, name string, revision int) (int, string, error) {
	current, err := store.Last(name)
	if err != nil {
		return 0, "", err
	}

	targetRev := revision
	if targetRev == 0 {
		targetRev = current.Version - 1
		if targetRev < 1 {
			return 0, "", fmt.Errorf("no previous revision exists: %w", errNoSuchRevision)
		}
	}

	hist, err := store.History(name)
	if err != nil {
		return 0, "", err
	}
	sort.Slice(hist, func(i, j int) bool { return hist[i].Version < hist[j].Version })

	for _, rel := range hist {
		if rel.Version == targetRev {
			return targetRev, rel.Manifest, nil
		}
	}
	return 0, "", fmt.Errorf("revision %d: %w", targetRev, errNoSuchRevision)
}

// withKubeBreaker wraps fn in the Kubernetes circuit breaker when one is
// configured in deps. When deps.Breakers is nil the function is called directly.
func withKubeBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil {
		return guard.Execute(deps.Breakers.Kubernetes, fn)
	}
	return fn()
}

// applyManifest server-side-applies each resource in the YAML multi-document
// manifest. Empty manifests (no resources) are a no-op.
func applyOneResource(ctx context.Context, mapper apimeta.RESTMapper, deps tools.Deps, namespace string, obj unstructured.Unstructured, force bool) error {
	gvk := obj.GroupVersionKind()
	if gvk.Kind == "" {
		return nil
	}
	if obj.GetName() == "" {
		return fmt.Errorf("%s resource has no metadata.name; generateName is not supported", gvk.Kind)
	}

	mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return fmt.Errorf("resolve GVR for %s: %w", gvk.Kind, err)
	}

	if mapping.Scope.Name() == apimeta.RESTScopeNameRoot {
		if objNS := obj.GetNamespace(); objNS != "" {
			return fmt.Errorf("%s %q is cluster-scoped but targets namespace %q; cluster-scoped resources must not set namespace",
				gvk.Kind, obj.GetName(), objNS)
		}
	} else {
		// Reject objects whose metadata.namespace differs from the requested
		// namespace. Allowing a manifest to target an arbitrary namespace would
		// silently mutate resources outside the operator's intended scope, which
		// is a security-boundary violation.
		if objNS := obj.GetNamespace(); objNS != "" && objNS != namespace {
			return fmt.Errorf("%s %q targets namespace %q but rollback was requested for %q; cross-namespace rollback is not permitted",
				gvk.Kind, obj.GetName(), objNS, namespace)
		}
	}

	ns := obj.GetNamespace()
	if ns == "" && mapping.Scope.Name() == apimeta.RESTScopeNameNamespace {
		ns = namespace
	}

	data, marshalErr := json.Marshal(obj.Object)
	if marshalErr != nil {
		return marshalErr
	}

	var applyErr error
	opts := metav1.PatchOptions{FieldManager: "opsllama", Force: &force}
	if mapping.Scope.Name() == apimeta.RESTScopeNameNamespace {
		_, applyErr = withKubeBreaker(deps, func() (any, error) {
			return deps.Dynamic.Resource(mapping.Resource).Namespace(ns).Patch(
				ctx, obj.GetName(), types.ApplyPatchType, data, opts,
			)
		})
	} else {
		_, applyErr = withKubeBreaker(deps, func() (any, error) {
			return deps.Dynamic.Resource(mapping.Resource).Patch(
				ctx, obj.GetName(), types.ApplyPatchType, data, opts,
			)
		})
	}
	if applyErr != nil {
		return fmt.Errorf("apply %s %s: %w", gvk.Kind, obj.GetName(), applyErr)
	}
	return nil
}

// applyManifest server-side-applies each resource in the YAML multi-document
// manifest. Empty manifests (no resources) are a no-op.
func applyManifest(ctx context.Context, mapper apimeta.RESTMapper, deps tools.Deps, namespace, manifest string) error {
	if strings.TrimSpace(manifest) == "" {
		return nil
	}
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewBufferString(manifest), 4096)
	force := true
	for {
		var obj unstructured.Unstructured
		if err := decoder.Decode(&obj); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("decode manifest: %w", err)
		}
		if obj.Object == nil {
			continue
		}
		if err := applyOneResource(ctx, mapper, deps, namespace, obj, force); err != nil {
			return err
		}
	}
	return nil
}

// recordRollbackFn is the live implementation; overridden in tests via export_test.go.
var recordRollbackFn = recordRollback

// recordRollback stores the newly rolled-back release version in Helm's secret
// store so `helm list` reflects the post-rollback state.
func recordRollback(store *helmstorage.Storage, name string, targetRev int) error {
	prev, err := store.Get(name, targetRev)
	if err != nil {
		return err
	}
	current, err := store.Last(name)
	if err != nil {
		return err
	}
	if current.Info == nil {
		current.Info = &helmrelease.Info{}
	}
	newRel := &helmrelease.Release{
		Name:      prev.Name,
		Namespace: prev.Namespace,
		Chart:     prev.Chart,
		Config:    prev.Config,
		Manifest:  prev.Manifest,
		Hooks:     prev.Hooks,
		Labels:    prev.Labels,
		Version:   current.Version + 1,
		Info: &helmrelease.Info{
			FirstDeployed: current.Info.FirstDeployed,
			LastDeployed:  helmtime.Now(),
			Status:        helmrelease.StatusDeployed,
			Description:   fmt.Sprintf("Rollback to %d", targetRev),
		},
	}
	if err := store.Create(newRel); err != nil {
		return err
	}
	current.Info.Status = helmrelease.StatusSuperseded
	return store.Update(current)
}

func mapHelmError(err error, namespace, release string) tools.Envelope {
	// Type-based checks are preferred over string matching.
	if errors.Is(err, helmdriver.ErrReleaseNotFound) || errors.Is(err, helmdriver.ErrNoDeployedReleases) || errors.Is(err, errNoSuchRevision) {
		return tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: fmt.Sprintf("release %s/%s: %s", namespace, release, err.Error()),
		}
	}
	// A Kubernetes 404 from the secrets driver means the namespace or the
	// secret itself does not exist — treat it as not-found, not an error.
	if k8serrors.IsNotFound(err) {
		return tools.Envelope{
			Outcome: tools.OutcomeNotFound,
			Summary: fmt.Sprintf("release %s/%s: %s", namespace, release, err.Error()),
		}
	}
	if k8serrors.IsForbidden(err) || k8serrors.IsUnauthorized(err) {
		return tools.Envelope{Outcome: tools.OutcomeBlocked, Summary: err.Error(), Error: err.Error()}
	}
	return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error()}
}

func emitHelmAudit(ctx context.Context, deps tools.Deps, namespace, release string, outcome tools.Outcome, err error) {
	if deps.Audit == nil {
		return
	}
	errStr := ""
	if err != nil {
		errStr = tools.ScrubRedact(err.Error())
	}
	ph := ""
	if deps.RunID != "" {
		sum := sha256.Sum256([]byte(deps.RunID))
		ph = fmt.Sprintf("%x", sum[:8])
	}
	sc := trace.SpanFromContext(ctx).SpanContext()
	traceID, spanID := "", ""
	if sc.IsValid() {
		traceID = sc.TraceID().String()
		spanID = sc.SpanID().String()
	}
	deps.Audit.Emit(audit.Event{
		Action:     "helm_rollback",
		Cluster:    deps.Target.Cluster,
		Namespace:  namespace,
		Kind:       "Release",
		Name:       release,
		Outcome:    string(outcome),
		Error:      errStr,
		PromptHash: ph,
		RunID:      deps.RunID,
		TraceID:    traceID,
		SpanID:     spanID,
	})
}
