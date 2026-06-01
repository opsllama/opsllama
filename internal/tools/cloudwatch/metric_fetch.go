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
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"

	"github.com/devops-thiago/opsllama/internal/tools"
)

// Dimension is a single CloudWatch metric dimension. It mirrors the shape used
// internally by get_metric and is re-exported so that other AWS provider
// packages (ElastiCache, RDS, etc.) can build metric queries without depending
// on the AWS SDK types directly.
type Dimension struct {
	Name  string
	Value string
}

// MetricQuery describes a single CloudWatch metric to fetch over a window.
type MetricQuery struct {
	Namespace  string
	MetricName string
	Dimensions []Dimension
	Statistic  string
	Period     int32
}

// MetricPoint is one (time, value) sample, value rendered as a string for
// lossless JSON.
type MetricPoint struct {
	Time  string `json:"time"`
	Value string `json:"value"`
}

// MetricSeries is the resolved timeseries for one MetricQuery.
type MetricSeries struct {
	MetricName string        `json:"metric_name"`
	Label      string        `json:"label,omitempty"`
	StatusCode string        `json:"status_code,omitempty"`
	Points     []MetricPoint `json:"points"`
}

// FetchMetrics fetches one or more CloudWatch metrics over [start, end] in a
// single GetMetricData call, routing through the shared CloudWatch circuit
// breaker. It is the building block reused by metric-returning AWS provider
// tools (ElastiCache, RDS, …) so that every such call shares one breaker and
// the same bounded behaviour.
//
// On success it returns the resolved series (one per query, in order). When no
// CloudWatch client is configured it returns a populated *tools.Envelope. SDK
// failures are returned as the third (error) value for the caller to map via
// tools.MapExecutionError.
func FetchMetrics(ctx context.Context, deps tools.Deps, tool string, queries []MetricQuery, start, end time.Time) ([]MetricSeries, *tools.Envelope, error) {
	cw, env := requireCloudWatch(deps, tool)
	if env != nil {
		return nil, env, nil
	}

	mdq := make([]cwtypes.MetricDataQuery, 0, len(queries))
	for i, q := range queries {
		dims := make([]cwtypes.Dimension, 0, len(q.Dimensions))
		for _, d := range q.Dimensions {
			dims = append(dims, cwtypes.Dimension{Name: aws.String(d.Name), Value: aws.String(d.Value)})
		}
		mdq = append(mdq, cwtypes.MetricDataQuery{
			Id: aws.String(fmt.Sprintf("m%d", i)),
			MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{
					Namespace:  aws.String(q.Namespace),
					MetricName: aws.String(q.MetricName),
					Dimensions: dims,
				},
				Period: aws.Int32(q.Period),
				Stat:   aws.String(q.Statistic),
			},
			ReturnData: aws.Bool(true),
		})
	}

	res, err := withCloudWatchBreaker(deps, func() (any, error) {
		return cw.GetMetricData(ctx, &cloudwatch.GetMetricDataInput{
			StartTime:         aws.Time(start),
			EndTime:           aws.Time(end),
			MaxDatapoints:     aws.Int32(maxDatapoints),
			MetricDataQueries: mdq,
		})
	})
	if err != nil {
		return nil, nil, err
	}
	out := res.(*cloudwatch.GetMetricDataOutput)

	// Map results back to queries by the m<i> id we assigned, so each series is
	// matched to its requested metric name even when AWS reorders results.
	byID := make(map[string]cwtypes.MetricDataResult, len(out.MetricDataResults))
	for _, r := range out.MetricDataResults {
		byID[aws.ToString(r.Id)] = r
	}

	series := make([]MetricSeries, 0, len(queries))
	for i, q := range queries {
		s := MetricSeries{MetricName: q.MetricName}
		if r, ok := byID[fmt.Sprintf("m%d", i)]; ok {
			s.Label = tools.ScrubRedact(aws.ToString(r.Label))
			s.StatusCode = string(r.StatusCode)
			pts := make([]MetricPoint, 0, len(r.Timestamps))
			for j := range r.Timestamps {
				if j >= len(r.Values) {
					break
				}
				pts = append(pts, MetricPoint{
					Time:  r.Timestamps[j].UTC().Format("2006-01-02T15:04:05Z07:00"),
					Value: strconv.FormatFloat(r.Values[j], 'f', -1, 64),
				})
			}
			s.Points = pts
		}
		series = append(series, s)
	}
	return series, nil, nil
}
