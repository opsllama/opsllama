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

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/discovery"
	memorycache "k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/restmapper"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

// RollbackArgs holds the arguments for the helm_rollback tool.
type RollbackArgs struct {
	Namespace string `json:"namespace"`
	Release   string `json:"release"`
	Revision  int    `json:"revision,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
}

// RollbackTool implements tools.Tool for helm_rollback.
type RollbackTool struct {
	// DeleteStale enables deletion of resources present in the current release
	// revision but absent from the target revision, giving true Helm rollback
	// semantics. It is destructive and defaults to false; the CLI sets it from
	// --enable-helm-rollback-delete-stale.
	DeleteStale bool
}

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
			"revision":{"type":"integer","minimum":0,"description":"Target revision number; 0 (default) means the previous revision"},
			"cluster":{"type":"string","description":"Cluster name to target; omit for primary cluster","maxLength":253}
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
	if env := validateNamespaceAndRelease(a.Namespace, a.Release); env != nil {
		return nil, env
	}
	if a.Revision < 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "revision must be >= 0"}
	}
	return a, nil
}

// applyManifestIfNotEmpty server-side-applies every resource in manifest,
// returning early as a no-op when the manifest is empty.
//
// Error contract: the returned Envelope always describes the outcome and is
// safe to surface on its own. The returned error mirrors the underlying
// failure so callers can distinguish two classes of failure:
//
//   - Context cancellation/deadline (context.Canceled, context.DeadlineExceeded):
//     returned as a non-nil error that callers are expected to propagate to the
//     agent loop unchanged. The accompanying Envelope only sets Outcome.
//   - Any other failure (missing dynamic client, REST mapper construction,
//     manifest decode, GVR lookup, server-side apply): the failure is fully
//     captured in the returned Envelope (Outcome/Summary/Error) and the same
//     error is returned for audit/logging. Callers may safely discard the error
//     and return the Envelope, which is what Execute does.
//
// On success both return values are zero: an empty Envelope and a nil error.
func (RollbackTool) applyManifestIfNotEmpty(ctx context.Context, manifest string, deps tools.Deps, namespace string) (tools.Envelope, error) {
	if strings.TrimSpace(manifest) == "" {
		return tools.Envelope{}, nil
	}

	mapper, mapperEnv, mapperErr := resolveRESTMapper(deps)
	if mapperErr != nil {
		return mapperEnv, mapperErr
	}

	rollbackErr := applyManifest(ctx, mapper, deps, namespace, manifest)
	if rollbackErr != nil {
		return classifyRollbackError(rollbackErr)
	}

	return tools.Envelope{}, nil
}

// resolveRESTMapper verifies the dynamic client is available and builds a REST
// mapper. On failure it returns an error envelope alongside the error so callers
// can return both directly.
func resolveRESTMapper(deps tools.Deps) (apimeta.RESTMapper, tools.Envelope, error) {
	if deps.Dynamic == nil {
		err := errors.New("kubernetes dynamic client unavailable")
		return nil, tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error()}, err
	}
	mapper, mapperErr := buildRESTMapper(deps)
	if mapperErr != nil {
		return nil, tools.Envelope{Outcome: tools.OutcomeError, Summary: fmt.Sprintf("build REST mapper: %v", mapperErr), Error: mapperErr.Error()}, mapperErr
	}
	return mapper, tools.Envelope{}, nil
}

// classifyRollbackError maps an error raised while applying or deleting
// resources into the (Envelope, error) pair Execute expects. Context errors
// propagate unchanged; real Kubernetes API StatusErrors are classified via
// TryMapKubeError; everything else carries its own message.
func classifyRollbackError(err error) (tools.Envelope, error) {
	// Context errors propagate to the agent loop unchanged.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return tools.Envelope{Outcome: tools.OutcomeError}, err
	}
	// Only real Kubernetes API StatusErrors are classified via TryMapKubeError.
	// Non-API failures (YAML decode, GVR lookup, etc.) carry their own message.
	var statusErr *k8serrors.StatusError
	if errors.As(err, &statusErr) {
		env, _ := tools.TryMapKubeError(err)
		return env, err
	}
	return tools.Envelope{Outcome: tools.OutcomeError, Summary: err.Error(), Error: err.Error()}, err
}

// pruneStaleResources deletes resources present in currentManifest but absent
// from targetManifest (matched by Group+Kind + namespace + name). It is a no-op
// when no stale resources exist. Deletion goes through the dynamic client and
// respects the Kubernetes circuit breaker. NotFound errors are ignored (the
// resource is already gone).
func (t RollbackTool) pruneStaleResources(ctx context.Context, deps tools.Deps, namespace, currentManifest, targetManifest string) (tools.Envelope, error) {
	currentRes, err := decodeManifestResources(currentManifest)
	if err != nil {
		return classifyRollbackError(err)
	}
	targetRes, err := decodeManifestResources(targetManifest)
	if err != nil {
		return classifyRollbackError(err)
	}

	targetKeys := make(map[string]struct{}, len(targetRes))
	for _, obj := range targetRes {
		targetKeys[resourceKey(obj, namespace)] = struct{}{}
	}

	var stale []unstructured.Unstructured
	for _, obj := range currentRes {
		if _, ok := targetKeys[resourceKey(obj, namespace)]; !ok {
			stale = append(stale, obj)
		}
	}
	if len(stale) == 0 {
		return tools.Envelope{}, nil
	}

	mapper, mapperEnv, mapperErr := resolveRESTMapper(deps)
	if mapperErr != nil {
		return mapperEnv, mapperErr
	}

	for _, obj := range stale {
		if delErr := deleteOneResource(ctx, mapper, deps, namespace, obj); delErr != nil {
			return classifyRollbackError(delErr)
		}
	}

	return tools.Envelope{}, nil
}

// Execute runs the tool and returns an envelope.
func (t RollbackTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	a := args.(RollbackArgs)
	deps, clusterEnv := deps.ForCluster(a.Cluster)
	if clusterEnv != nil {
		return *clusterEnv, nil
	}

	var rollbackErr error
	var env tools.Envelope

	defer func() {
		emitHelmAudit(ctx, deps, a.Namespace, a.Release, env.Outcome, rollbackErr)
	}()

	if scopeEnv := tools.CheckWriteNamespaceScope(a.Namespace, deps); scopeEnv != nil {
		env = *scopeEnv
		return env, nil
	}

	store, err := helmStoreFn(deps, a.Namespace)
	if err != nil {
		rollbackErr = err
		env = mapHelmError(err, a.Namespace, a.Release)
		return env, nil
	}

	targetRev, manifest, currentManifest, rollbackErr := findTargetManifest(store, a.Release, a.Revision)
	if rollbackErr != nil {
		env = mapHelmError(rollbackErr, a.Namespace, a.Release)
		return env, nil
	}

	env, rollbackErr = t.applyManifestIfNotEmpty(ctx, manifest, deps, a.Namespace)
	if rollbackErr != nil {
		// If it's a context error, propagate it
		if errors.Is(rollbackErr, context.Canceled) || errors.Is(rollbackErr, context.DeadlineExceeded) {
			env.Outcome = tools.OutcomeError
			return tools.Envelope{}, rollbackErr
		}
		return env, nil
	}

	if t.DeleteStale {
		env, rollbackErr = t.pruneStaleResources(ctx, deps, a.Namespace, currentManifest, manifest)
		if rollbackErr != nil {
			// If it's a context error, propagate it
			if errors.Is(rollbackErr, context.Canceled) || errors.Is(rollbackErr, context.DeadlineExceeded) {
				env.Outcome = tools.OutcomeError
				return tools.Envelope{}, rollbackErr
			}
			return env, nil
		}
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
		return nil, errors.New("kubernetes client unavailable")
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
		return nil, errors.New("kubernetes client unavailable; ensure cluster connection is established")
	}
	return restmapper.NewDeferredDiscoveryRESTMapper(memorycache.NewMemCacheClient(dc)), nil
}

// findTargetManifest returns the revision number, rendered manifest of the
// target release, and the rendered manifest of the current release.
// revision=0 means "previous" (current version − 1).
func findTargetManifest(store *helmstorage.Storage, name string, revision int) (int, string, string, error) {
	current, err := store.Last(name)
	if err != nil {
		return 0, "", "", err
	}

	targetRev := revision
	if targetRev == 0 {
		targetRev = current.Version - 1
		if targetRev < 1 {
			return 0, "", "", fmt.Errorf("no previous revision exists: %w", errNoSuchRevision)
		}
	}

	hist, err := store.History(name)
	if err != nil {
		return 0, "", "", err
	}
	sort.Slice(hist, func(i, j int) bool { return hist[i].Version < hist[j].Version })

	for _, rel := range hist {
		if rel.Version == targetRev {
			return targetRev, rel.Manifest, current.Manifest, nil
		}
	}
	return 0, "", "", fmt.Errorf("revision %d: %w", targetRev, errNoSuchRevision)
}

// withKubeBreaker wraps fn in the Kubernetes circuit breaker when one is
// configured in deps. When deps.Breakers is nil the function is called directly.
func withKubeBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil {
		return guard.Execute(deps.Breakers.Kubernetes, fn)
	}
	return fn()
}

// validateResourceScope checks that obj's metadata.namespace is consistent with
// its REST scope (cluster-scoped vs namespace-scoped) and the target namespace.
func validateResourceScope(mapping *apimeta.RESTMapping, obj unstructured.Unstructured, namespace string) error {
	gvk := obj.GroupVersionKind()
	if mapping.Scope.Name() == apimeta.RESTScopeNameRoot {
		if objNS := obj.GetNamespace(); objNS != "" {
			return fmt.Errorf("%s %q is cluster-scoped but targets namespace %q; cluster-scoped resources must not set namespace",
				gvk.Kind, obj.GetName(), objNS)
		}
		return nil
	}
	// Reject objects whose metadata.namespace differs from the requested
	// namespace. Allowing a manifest to target an arbitrary namespace would
	// silently mutate resources outside the operator's intended scope, which
	// is a security-boundary violation.
	if objNS := obj.GetNamespace(); objNS != "" && objNS != namespace {
		return fmt.Errorf("%s %q targets namespace %q but rollback was requested for %q; cross-namespace rollback is not permitted",
			gvk.Kind, obj.GetName(), objNS, namespace)
	}
	return nil
}

// applyOneResource server-side-applies a single resource from the manifest.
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

	if err := validateResourceScope(mapping, obj, namespace); err != nil {
		return err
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

// resourceKey returns a stable identity for a manifest resource based on its
// Group+Kind, namespace, and name. Version is intentionally excluded: Kubernetes
// resource identity is Group+Kind+namespace+name, and a chart may change the
// apiVersion (e.g. apps/v1beta1 → apps/v1) across releases without the resource
// itself changing. Including version would misclassify that resource as stale and
// delete it. An empty metadata.namespace is normalized to defaultNamespace (the
// rollback namespace), matching how apply/delete default the namespace for
// namespaced resources. This keeps the key stable across revisions when a chart
// switches between omitting and explicitly setting the namespace. Cluster-scoped
// resources always carry an empty namespace and are normalized identically on
// both sides, so their matching is unaffected.
func resourceKey(obj unstructured.Unstructured, defaultNamespace string) string {
	gk := obj.GroupVersionKind().GroupKind()
	ns := obj.GetNamespace()
	if ns == "" {
		ns = defaultNamespace
	}
	return strings.Join([]string{gk.String(), ns, obj.GetName()}, "|")
}

// decodeManifestResources decodes a YAML multi-document manifest into a slice of
// unstructured resources. Empty documents (decoded to a nil Object) are skipped.
func decodeManifestResources(manifest string) ([]unstructured.Unstructured, error) {
	var out []unstructured.Unstructured
	if strings.TrimSpace(manifest) == "" {
		return out, nil
	}
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewBufferString(manifest), 4096)
	for {
		var obj unstructured.Unstructured
		if err := decoder.Decode(&obj); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("decode manifest: %w", err)
		}
		if obj.Object == nil {
			continue
		}
		out = append(out, obj)
	}
	return out, nil
}

// deleteOneResource deletes a single resource that is no longer present in the
// target revision. Resources without a Kind or name are skipped (nothing
// addressable to delete). NotFound errors are treated as success.
func deleteOneResource(ctx context.Context, mapper apimeta.RESTMapper, deps tools.Deps, namespace string, obj unstructured.Unstructured) error {
	gvk := obj.GroupVersionKind()
	if gvk.Kind == "" || obj.GetName() == "" {
		return nil
	}

	mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return fmt.Errorf("resolve GVR for %s: %w", gvk.Kind, err)
	}

	if err := validateResourceScope(mapping, obj, namespace); err != nil {
		return err
	}

	ns := obj.GetNamespace()
	if ns == "" && mapping.Scope.Name() == apimeta.RESTScopeNameNamespace {
		ns = namespace
	}

	var delErr error
	if mapping.Scope.Name() == apimeta.RESTScopeNameNamespace {
		_, delErr = withKubeBreaker(deps, func() (any, error) {
			return nil, deps.Dynamic.Resource(mapping.Resource).Namespace(ns).Delete(ctx, obj.GetName(), metav1.DeleteOptions{})
		})
	} else {
		_, delErr = withKubeBreaker(deps, func() (any, error) {
			return nil, deps.Dynamic.Resource(mapping.Resource).Delete(ctx, obj.GetName(), metav1.DeleteOptions{})
		})
	}
	if delErr != nil && !k8serrors.IsNotFound(delErr) {
		return fmt.Errorf("delete %s %s: %w", gvk.Kind, obj.GetName(), delErr)
	}
	return nil
}

// applyManifest server-side-applies each resource in the YAML multi-document
// manifest. Empty manifests (no resources) are a no-op.
func applyManifest(ctx context.Context, mapper apimeta.RESTMapper, deps tools.Deps, namespace, manifest string) error {
	resources, err := decodeManifestResources(manifest)
	if err != nil {
		return err
	}
	force := true
	for _, obj := range resources {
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

func emitHelmAudit(ctx context.Context, deps tools.Deps, namespace, release string, outcome tools.Outcome, err error) {
	if deps.Audit == nil {
		return
	}
	errStr, runHash, traceID, spanID := deps.ParseAuditParams(ctx, err)
	deps.Audit.Emit(&audit.Event{
		Action:     "helm_rollback",
		Cluster:    deps.Target.Cluster,
		Namespace:  namespace,
		Kind:       "Release",
		Name:       release,
		Outcome:    string(outcome),
		Error:      errStr,
		PromptHash: runHash,
		RunID:      deps.RunID,
		TraceID:    traceID,
		SpanID:     spanID,
	})
}
