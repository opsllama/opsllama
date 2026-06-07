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

package cloudwatch

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// Dimension is a CloudWatch metric dimension. Exported so other AWS provider
// tools (e.g. RDS) can build metric queries against the shared fetch path.
type Dimension struct {
	Name  string
	Value string
}

// MetricSpec identifies one metric series to fetch within a single batched
// GetMetricData call. ID must be unique within the batch and follow CloudWatch
// query-id rules (start with a lowercase letter, then letters/digits/underscore).
type MetricSpec struct {
	ID         string
	MetricName string
	Dimensions []Dimension
	Stat       string
	Period     int32
}

// MetricPoint is one timestamped datapoint. Value is a string so float
// precision is preserved in the model-facing JSON.
type MetricPoint struct {
	Time  string `json:"time"`
	Value string `json:"value"`
}

// MetricSeries holds the points returned for one MetricSpec.
type MetricSeries struct {
	ID         string        `json:"id"`
	MetricName string        `json:"metric_name"`
	Label      string        `json:"label,omitempty"`
	StatusCode string        `json:"status_code,omitempty"`
	Points     []MetricPoint `json:"points"`
}

// ResolveWindow exposes the bounded [start, end] resolution used by every
// metric/log tool (defaults to the last hour, hard-capped at 7d) for AWS
// provider metric tools that build their own envelopes. Empty strings default
// to the last hour ending now. On any violation it returns a populated
// *tools.Envelope.
func ResolveWindow(deps tools.Deps, startStr, endStr string) (start, end time.Time, env *tools.Envelope) {
	return resolveWindow(deps, startStr, endStr)
}

// ResolveMetricWindow resolves a metric time window for turn-coalesced tools.
// When a turn batch is active it anchors implicit end_time to the batch start
// so prefetch and execute share the same resolved window.
func ResolveMetricWindow(deps tools.Deps, startStr, endStr string) (start, end time.Time, env *tools.Envelope) {
	now := time.Now().UTC()
	if deps.Clock != nil {
		now = deps.Clock.Now().UTC()
	}
	if batch := turnBatch(deps); batch != nil && batch.active && !batch.anchor.IsZero() {
		now = batch.anchor
	}
	return resolveWindowAt(startStr, endStr, now)
}

// MetricBatchGroupKey builds a coalesce key from the resolved time window so
// prefetched batches cannot be reused across different implicit windows.
func MetricBatchGroupKey(scope, resourceID string, period int32, start, end time.Time) string {
	return fmt.Sprintf("%s:%s:%d:%s:%s",
		scope, resourceID, period,
		start.UTC().Format(time.RFC3339Nano),
		end.UTC().Format(time.RFC3339Nano))
}

// FetchMetrics runs a bounded, batched GetMetricData call through the shared
// CloudWatch circuit breaker and returns each spec's series plus the total
// datapoint count. namespace applies to every spec (e.g. "AWS/RDS"). start and
// end must already be resolved and bounded by the caller via ResolveWindow.
//
// It returns a populated *tools.Envelope (and nil error) when CloudWatch is not
// configured or the requested datapoint count exceeds the cap, an error when the
// underlying AWS call fails or the breaker is open, and the series otherwise.
// This is the shared path AWS provider metric tools use so every metric read
// goes through one breaker and the same datapoint cap as cloudwatch_get_metric.
func FetchMetrics(ctx context.Context, deps tools.Deps, namespace string, specs []MetricSpec, start, end time.Time) (series []MetricSeries, total int, env *tools.Envelope, err error) {
	nsSpecs := make([]NamespacedMetricSpec, len(specs))
	for i, s := range specs {
		nsSpecs[i] = NamespacedMetricSpec{Namespace: namespace, MetricSpec: s}
	}
	return FetchMetricsBulk(ctx, deps, nsSpecs, start, end)
}

// FetchMetricsBulk runs a bounded GetMetricData call for specs that may span
// multiple CloudWatch namespaces in a single request.
func FetchMetricsBulk(ctx context.Context, deps tools.Deps, specs []NamespacedMetricSpec, start, end time.Time) (series []MetricSeries, total int, env *tools.Envelope, err error) {
	cw, e := requireCloudWatch(deps, "cloudwatch metric read")
	if e != nil {
		return nil, 0, e, nil
	}
	flat := make([]MetricSpec, len(specs))
	for i, s := range specs {
		flat[i] = s.MetricSpec
	}
	if venv := validateSpecs(flat, start, end); venv != nil {
		return nil, 0, venv, nil
	}
	if venv := validateUniqueSpecIDs(flat); venv != nil {
		return nil, 0, venv, nil
	}
	if venv := validateNamespacedSpecs(specs); venv != nil {
		return nil, 0, venv, nil
	}

	res, ferr := withCloudWatchBreaker(deps, func() (any, error) {
		return cw.GetMetricData(ctx, &cloudwatch.GetMetricDataInput{
			StartTime:         aws.Time(start),
			EndTime:           aws.Time(end),
			MaxDatapoints:     aws.Int32(maxDatapoints),
			MetricDataQueries: buildBulkQueries(specs),
		})
	})
	if ferr != nil {
		return nil, 0, nil, ferr
	}
	out := res.(*cloudwatch.GetMetricDataOutput)

	series, total = mapSeries(flat, out.MetricDataResults)
	return series, total, nil, nil
}

// validateSpecs enforces the per-spec period bounds and the request-wide
// datapoint cap before any AWS call. It returns an invalid_args envelope on the
// first violation, nil when the request is in range.
//
// CloudWatch's GetMetricDataInput.MaxDatapoints caps the entire request across
// all MetricDataQueries, not each query individually, and FetchMetrics does not
// follow NextToken pages. The *combined* datapoint count across every spec must
// therefore stay within the cap, otherwise CloudWatch would paginate and this
// helper would silently drop the trailing data.
func validateSpecs(specs []MetricSpec, start, end time.Time) *tools.Envelope {
	total := 0
	for _, s := range specs {
		// Validate the period before the datapoint math: a zero or non-60-multiple
		// period would otherwise divide by zero / produce Inf below. As an exported
		// helper, FetchMetrics enforces the same period bounds as cloudwatch_get_metric.
		if s.Period < minPeriod || s.Period > maxPeriod || s.Period%60 != 0 {
			return &tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: "period must be a multiple of 60 between 60 and 86400 seconds",
			}
		}
		total += int(math.Ceil(end.Sub(start).Seconds() / float64(s.Period)))
	}
	if total > maxDatapoints {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: fmt.Sprintf("requested %d datapoints across %d metric(s) exceeds the cap of %d; widen period or narrow the time range", total, len(specs), maxDatapoints),
		}
	}
	return nil
}

// validateUniqueSpecIDs rejects batches where two specs share the same query ID.
func validateUniqueSpecIDs(specs []MetricSpec) *tools.Envelope {
	seen := make(map[string]struct{}, len(specs))
	for _, s := range specs {
		if _, dup := seen[s.ID]; dup {
			return &tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: fmt.Sprintf("duplicate CloudWatch query id %q in batched metric request", s.ID),
			}
		}
		seen[s.ID] = struct{}{}
	}
	return nil
}

// validateNamespacedSpecs rejects batches with missing CloudWatch namespaces.
func validateNamespacedSpecs(specs []NamespacedMetricSpec) *tools.Envelope {
	for _, s := range specs {
		if strings.TrimSpace(s.Namespace) == "" {
			return &tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: "CloudWatch namespace is required for each metric in a batched request",
			}
		}
	}
	return nil
}

// buildBulkQueries converts namespaced specs into batched GetMetricData queries.
func buildBulkQueries(specs []NamespacedMetricSpec) []cwtypes.MetricDataQuery {
	queries := make([]cwtypes.MetricDataQuery, 0, len(specs))
	for _, s := range specs {
		dims := make([]cwtypes.Dimension, 0, len(s.Dimensions))
		for _, d := range s.Dimensions {
			dims = append(dims, cwtypes.Dimension{Name: aws.String(d.Name), Value: aws.String(d.Value)})
		}
		queries = append(queries, cwtypes.MetricDataQuery{
			Id: aws.String(s.ID),
			MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{
					Namespace:  aws.String(s.Namespace),
					MetricName: aws.String(s.MetricName),
					Dimensions: dims,
				},
				Period: aws.Int32(s.Period),
				Stat:   aws.String(s.Stat),
			},
			ReturnData: aws.Bool(true),
		})
	}
	return queries
}

// mapSeries converts CloudWatch results into MetricSeries in spec order and
// returns the total datapoint count. Results are indexed by query id so the
// output order follows specs regardless of the order CloudWatch returns them in.
func mapSeries(specs []MetricSpec, results []cwtypes.MetricDataResult) ([]MetricSeries, int) {
	byID := make(map[string]cwtypes.MetricDataResult, len(results))
	for _, r := range results {
		byID[aws.ToString(r.Id)] = r
	}

	total := 0
	series := make([]MetricSeries, 0, len(specs))
	for _, s := range specs {
		r := byID[s.ID]
		pts := make([]MetricPoint, 0, len(r.Timestamps))
		for i := range r.Timestamps {
			if i >= len(r.Values) {
				break
			}
			pts = append(pts, MetricPoint{
				Time:  r.Timestamps[i].UTC().Format(time.RFC3339),
				Value: strconv.FormatFloat(r.Values[i], 'f', -1, 64),
			})
		}
		total += len(pts)
		series = append(series, MetricSeries{
			ID:         s.ID,
			MetricName: s.MetricName,
			Label:      tools.ScrubRedact(aws.ToString(r.Label)),
			StatusCode: string(r.StatusCode),
			Points:     pts,
		})
	}
	return series, total
}
