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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	helmrelease "helm.sh/helm/v3/pkg/release"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	errInvalidJSON = "invalid JSON"
)

// ReleaseSummary holds structured information for a listed Helm release.
type ReleaseSummary struct {
	Name         string `json:"name"`
	Namespace    string `json:"namespace"`
	Revision     int    `json:"revision"`
	Status       string `json:"status"`
	Chart        string `json:"chart"`
	ChartVersion string `json:"chart_version"`
	AppVersion   string `json:"app_version"`
	LastDeployed string `json:"last_deployed"`
}

// ListReleasesArgs holds the arguments for the helm_list_releases tool.
type ListReleasesArgs struct {
	Namespace string `json:"namespace,omitempty"`
}

// ListReleasesTool implements tools.Tool for helm_list_releases.
type ListReleasesTool struct{}

// Name returns the tool identifier.
func (ListReleasesTool) Name() string { return "helm_list_releases" }

// Description returns a short summary for the model.
func (ListReleasesTool) Description() string {
	return "List Helm releases in a namespace (name, chart, version, status, last deployed)."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ListReleasesTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","maxLength":63,"pattern":"^([a-z0-9]([-a-z0-9]*[a-z0-9])?)?$"}
		},
		"required":[]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (ListReleasesTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ListReleasesArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	if a.Namespace != "" {
		if errs := validation.IsDNS1123Label(a.Namespace); len(errs) > 0 {
			return nil, &tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: "namespace is not a valid RFC 1123 DNS label: " + strings.Join(errs, "; "),
			}
		}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ListReleasesTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if err := ctx.Err(); err != nil {
		return tools.Envelope{}, err
	}
	a := args.(ListReleasesArgs)
	ns := a.Namespace
	if ns == "" {
		ns = deps.Target.Namespace
	}
	if ns == "" {
		ns = "default"
	}

	store, err := helmStoreFn(deps, ns)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return tools.Envelope{}, err
		}
		return mapHelmError(err, ns, ""), nil
	}

	if err := ctx.Err(); err != nil {
		return tools.Envelope{}, err
	}

	releases, err := store.ListReleases()
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return tools.Envelope{}, err
		}
		return mapHelmError(err, ns, ""), nil
	}

	summaries := buildReleaseSummaries(releases)

	raw, marshalErr := json.Marshal(summaries)
	if marshalErr != nil {
		return tools.Envelope{Outcome: tools.OutcomeError, Summary: "failed to marshal releases", Error: marshalErr.Error()}, nil
	}
	data, truncated := tools.TruncateRawForModel(raw, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("%d Helm release(s) found in namespace %q", len(summaries), ns)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}

	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

func buildReleaseSummaries(releases []*helmrelease.Release) []ReleaseSummary {
	latestMap := make(map[string]*helmrelease.Release)
	for _, rel := range releases {
		if rel == nil {
			continue
		}
		if current, ok := latestMap[rel.Name]; !ok || rel.Version > current.Version {
			latestMap[rel.Name] = rel
		}
	}

	var summaries []ReleaseSummary
	for _, rel := range latestMap {
		chartName := ""
		chartVersion := ""
		appVersion := ""
		if rel.Chart != nil && rel.Chart.Metadata != nil {
			chartName = rel.Chart.Metadata.Name
			chartVersion = rel.Chart.Metadata.Version
			appVersion = rel.Chart.Metadata.AppVersion
		}

		lastDeployedStr := ""
		if rel.Info != nil && !rel.Info.LastDeployed.IsZero() {
			lastDeployedStr = rel.Info.LastDeployed.Format(time.RFC3339)
		}

		statusStr := ""
		if rel.Info != nil {
			statusStr = string(rel.Info.Status)
		}

		summaries = append(summaries, ReleaseSummary{
			Name:         rel.Name,
			Namespace:    rel.Namespace,
			Revision:     rel.Version,
			Status:       statusStr,
			Chart:        chartName,
			ChartVersion: chartVersion,
			AppVersion:   appVersion,
			LastDeployed: lastDeployedStr,
		})
	}

	sort.Slice(summaries, func(i, j int) bool { return summaries[i].Name < summaries[j].Name })
	return summaries
}

// fetchRelease retrieves a Helm release revision from the configured store.
func fetchRelease(ctx context.Context, deps tools.Deps, namespace, release string, revision int) (*helmrelease.Release, *tools.Envelope, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	store, err := helmStoreFn(deps, namespace)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, err
		}
		env := mapHelmError(err, namespace, release)
		return nil, &env, nil
	}

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	var rel *helmrelease.Release
	if revision == 0 {
		rel, err = store.Last(release)
	} else {
		rel, err = store.Get(release, revision)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, err
		}
		env := mapHelmError(err, namespace, release)
		return nil, &env, nil
	}
	return rel, nil, nil
}

// GetValuesArgs holds the arguments for the helm_get_values tool.
type GetValuesArgs struct {
	Namespace string `json:"namespace"`
	Release   string `json:"release"`
	Revision  int    `json:"revision,omitempty"`
}

// GetValuesTool implements tools.Tool for helm_get_values.
type GetValuesTool struct{}

// Name returns the tool identifier.
func (GetValuesTool) Name() string { return "helm_get_values" }

// Description returns a short summary for the model.
func (GetValuesTool) Description() string {
	return "Return the user-supplied values for a release."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetValuesTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","minLength":1,"maxLength":63,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"},
			"release":{"type":"string","minLength":1,"maxLength":253,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$"},
			"revision":{"type":"integer","minimum":0,"description":"Optional revision number; if omitted or 0, returns values for the latest revision"}
		},
		"required":["namespace","release"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetValuesTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetValuesArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	if env := validateNamespaceAndRelease(a.Namespace, a.Release); env != nil {
		return nil, env
	}
	if a.Revision < 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "revision must be >= 0"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetValuesTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if err := ctx.Err(); err != nil {
		return tools.Envelope{}, err
	}
	a := args.(GetValuesArgs)
	rel, env, err := fetchRelease(ctx, deps, a.Namespace, a.Release, a.Revision)
	if env != nil || err != nil {
		if env != nil {
			return *env, nil
		}
		return tools.Envelope{}, err
	}

	values := rel.Config
	if values == nil {
		values = make(map[string]interface{})
	}
	scrubbed := scrubValues(values, false)

	data, truncated := tools.TruncateForModel(scrubbed, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("User-supplied values for release %s/%s revision %d", a.Namespace, a.Release, rel.Version)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}

	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// GetManifestArgs holds the arguments for the helm_get_manifest tool.
type GetManifestArgs struct {
	Namespace string `json:"namespace"`
	Release   string `json:"release"`
	Revision  int    `json:"revision,omitempty"`
}

// GetManifestTool implements tools.Tool for helm_get_manifest.
type GetManifestTool struct{}

// Name returns the tool identifier.
func (GetManifestTool) Name() string { return "helm_get_manifest" }

// Description returns a short summary for the model.
func (GetManifestTool) Description() string {
	return "Return the rendered manifests for a release."
}

// Schema returns the JSON Schema for the tool's arguments.
func (GetManifestTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","minLength":1,"maxLength":63,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"},
			"release":{"type":"string","minLength":1,"maxLength":253,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$"},
			"revision":{"type":"integer","minimum":0,"description":"Optional revision number; if omitted or 0, returns the manifest for the latest revision"}
		},
		"required":["namespace","release"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (GetManifestTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a GetManifestArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	if env := validateNamespaceAndRelease(a.Namespace, a.Release); env != nil {
		return nil, env
	}
	if a.Revision < 0 {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "revision must be >= 0"}
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (GetManifestTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if err := ctx.Err(); err != nil {
		return tools.Envelope{}, err
	}
	a := args.(GetManifestArgs)
	rel, env, err := fetchRelease(ctx, deps, a.Namespace, a.Release, a.Revision)
	if env != nil || err != nil {
		if env != nil {
			return *env, nil
		}
		return tools.Envelope{}, err
	}

	scrubbedManifest := tools.ScrubRedact(rel.Manifest)
	data, truncated := tools.TruncateForModel(scrubbedManifest, deps.Limits.MaxToolBytes)

	sum := fmt.Sprintf("Rendered manifests for release %s/%s revision %d", a.Namespace, a.Release, rel.Version)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}

	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// ReleaseHistoryArgs holds the arguments for the helm_release_history tool.
type ReleaseHistoryArgs struct {
	Namespace string `json:"namespace"`
	Release   string `json:"release"`
}

// HistorySummary holds structured information for a release revision.
type HistorySummary struct {
	Revision     int    `json:"revision"`
	Updated      string `json:"updated"`
	Status       string `json:"status"`
	Chart        string `json:"chart"`
	ChartVersion string `json:"chart_version"`
	AppVersion   string `json:"app_version"`
	Description  string `json:"description"`
}

// ReleaseHistoryTool implements tools.Tool for helm_release_history.
type ReleaseHistoryTool struct{}

// Name returns the tool identifier.
func (ReleaseHistoryTool) Name() string { return "helm_release_history" }

// Description returns a short summary for the model.
func (ReleaseHistoryTool) Description() string {
	return "Return the revision history for a Helm release."
}

// Schema returns the JSON Schema for the tool's arguments.
func (ReleaseHistoryTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"additionalProperties":false,
		"properties":{
			"namespace":{"type":"string","minLength":1,"maxLength":63,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"},
			"release":{"type":"string","minLength":1,"maxLength":253,"pattern":"^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$"}
		},
		"required":["namespace","release"]
	}`)
}

// Validate parses and validates raw JSON arguments.
func (ReleaseHistoryTool) Validate(raw json.RawMessage) (any, *tools.Envelope) {
	var a ReleaseHistoryArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: errInvalidJSON, Error: err.Error()}
	}
	if env := validateNamespaceAndRelease(a.Namespace, a.Release); env != nil {
		return nil, env
	}
	return a, nil
}

// Execute runs the tool and returns an envelope.
func (ReleaseHistoryTool) Execute(ctx context.Context, args any, deps tools.Deps) (tools.Envelope, error) {
	if err := ctx.Err(); err != nil {
		return tools.Envelope{}, err
	}
	a := args.(ReleaseHistoryArgs)

	store, err := helmStoreFn(deps, a.Namespace)
	if env, ctxErr := classifyStoreError(err, a.Namespace, a.Release); env != nil || ctxErr != nil {
		if ctxErr != nil {
			return tools.Envelope{}, ctxErr
		}
		return *env, nil
	}

	if err := ctx.Err(); err != nil {
		return tools.Envelope{}, err
	}

	hist, err := store.History(a.Release)
	if env, ctxErr := classifyStoreError(err, a.Namespace, a.Release); env != nil || ctxErr != nil {
		if ctxErr != nil {
			return tools.Envelope{}, ctxErr
		}
		return *env, nil
	}

	if err := ctx.Err(); err != nil {
		return tools.Envelope{}, err
	}

	summaries := collectHistorySummaries(hist)

	data, truncated := tools.TruncateForModel(summaries, deps.Limits.MaxToolBytes)
	sum := fmt.Sprintf("%d revision(s) in history for release %s/%s", len(summaries), a.Namespace, a.Release)
	if truncated {
		sum += tools.OutputTruncatedSuffix
	}

	return tools.Envelope{Outcome: tools.OutcomeOK, Summary: sum, Data: data, Truncated: truncated}, nil
}

// classifyStoreError distinguishes context errors from Helm storage errors.
// It returns (nil, nil) when err is nil, (*Envelope, nil) for a mapped Helm
// error, and (nil, err) for context cancellation/deadline.
func classifyStoreError(err error, namespace, release string) (*tools.Envelope, error) {
	if err == nil {
		return nil, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	env := mapHelmError(err, namespace, release)
	return &env, nil
}

// collectHistorySummaries filters nil releases, sorts by version, and builds
// a HistorySummary slice.
func collectHistorySummaries(hist []*helmrelease.Release) []HistorySummary {
	var active []*helmrelease.Release
	for _, rel := range hist {
		if rel != nil {
			active = append(active, rel)
		}
	}
	sort.Slice(active, func(i, j int) bool { return active[i].Version < active[j].Version })

	summaries := make([]HistorySummary, 0, len(active))
	for _, rel := range active {
		summaries = append(summaries, buildHistorySummary(rel))
	}
	return summaries
}

// buildHistorySummary converts a single Helm release into a HistorySummary.
func buildHistorySummary(rel *helmrelease.Release) HistorySummary {
	chartName, chartVersion, appVersion := "", "", ""
	if rel.Chart != nil && rel.Chart.Metadata != nil {
		chartName = rel.Chart.Metadata.Name
		chartVersion = rel.Chart.Metadata.Version
		appVersion = rel.Chart.Metadata.AppVersion
	}
	lastDeployedStr := ""
	if rel.Info != nil && !rel.Info.LastDeployed.IsZero() {
		lastDeployedStr = rel.Info.LastDeployed.Format(time.RFC3339)
	}
	statusStr, descStr := "", ""
	if rel.Info != nil {
		statusStr = string(rel.Info.Status)
		descStr = rel.Info.Description
	}
	return HistorySummary{
		Revision:     rel.Version,
		Updated:      lastDeployedStr,
		Status:       statusStr,
		Chart:        chartName,
		ChartVersion: chartVersion,
		AppVersion:   appVersion,
		Description:  descStr,
	}
}

func isSensitiveKey(k string) bool {
	kl := strings.ToLower(k)
	return strings.Contains(kl, "password") ||
		strings.Contains(kl, "secret") ||
		strings.Contains(kl, "token") ||
		strings.Contains(kl, "apikey") ||
		strings.Contains(kl, "api_key") ||
		strings.Contains(kl, "accesskey") ||
		strings.Contains(kl, "access_key") ||
		strings.Contains(kl, "privatekey") ||
		strings.Contains(kl, "private_key")
}

func scrubScalar(v interface{}, sensitive bool) interface{} {
	if sensitive {
		return "[REDACTED]"
	}
	if s, ok := v.(string); ok {
		return tools.ScrubRedact(s)
	}
	if b, ok := v.([]byte); ok {
		return tools.ScrubRedact(string(b))
	}
	return v
}

func scrubValues(val map[string]interface{}, parentSensitive bool) map[string]interface{} {
	if val == nil {
		return nil
	}
	res := make(map[string]interface{})
	for k, v := range val {
		sensitive := parentSensitive || isSensitiveKey(k)
		switch tv := v.(type) {
		case map[string]interface{}:
			res[k] = scrubValues(tv, sensitive)
		case []interface{}:
			res[k] = scrubSlice(tv, sensitive)
		default:
			res[k] = scrubScalar(v, sensitive)
		}
	}
	return res
}

func scrubSlice(slice []interface{}, parentSensitive bool) []interface{} {
	res := make([]interface{}, len(slice))
	for i, v := range slice {
		switch tv := v.(type) {
		case map[string]interface{}:
			res[i] = scrubValues(tv, parentSensitive)
		case []interface{}:
			res[i] = scrubSlice(tv, parentSensitive)
		default:
			res[i] = scrubScalar(v, parentSensitive)
		}
	}
	return res
}
