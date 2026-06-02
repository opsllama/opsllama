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
	cw, e := requireCloudWatch(deps, "cloudwatch metric read")
	if e != nil {
		return nil, 0, e, nil
	}

	for _, s := range specs {
		// Validate the period before the datapoint math: a zero or non-60-multiple
		// period would otherwise divide by zero / produce Inf below. As an exported
		// helper, FetchMetrics enforces the same period bounds as cloudwatch_get_metric.
		if s.Period < minPeriod || s.Period > maxPeriod || s.Period%60 != 0 {
			return nil, 0, &tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: "period must be a multiple of 60 between 60 and 86400 seconds",
			}, nil
		}
		// Reject requests whose datapoint count (range/period) would exceed the cap
		// for any series. The widest series governs.
		want := int(math.Ceil(end.Sub(start).Seconds() / float64(s.Period)))
		if want > maxDatapoints {
			return nil, 0, &tools.Envelope{
				Outcome: tools.OutcomeInvalidArgs,
				Summary: fmt.Sprintf("requested %d datapoints exceeds the cap of %d; widen period or narrow the time range", want, maxDatapoints),
			}, nil
		}
	}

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
					Namespace:  aws.String(namespace),
					MetricName: aws.String(s.MetricName),
					Dimensions: dims,
				},
				Period: aws.Int32(s.Period),
				Stat:   aws.String(s.Stat),
			},
			ReturnData: aws.Bool(true),
		})
	}

	res, ferr := withCloudWatchBreaker(deps, func() (any, error) {
		return cw.GetMetricData(ctx, &cloudwatch.GetMetricDataInput{
			StartTime:         aws.Time(start),
			EndTime:           aws.Time(end),
			MaxDatapoints:     aws.Int32(maxDatapoints),
			MetricDataQueries: queries,
		})
	})
	if ferr != nil {
		return nil, 0, nil, ferr
	}
	out := res.(*cloudwatch.GetMetricDataOutput)

	// Index results by query id so the returned series follow the spec order
	// regardless of the order CloudWatch returns them in.
	byID := make(map[string]cwtypes.MetricDataResult, len(out.MetricDataResults))
	for _, r := range out.MetricDataResults {
		byID[aws.ToString(r.Id)] = r
	}

	series = make([]MetricSeries, 0, len(specs))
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
	return series, total, nil, nil
}
