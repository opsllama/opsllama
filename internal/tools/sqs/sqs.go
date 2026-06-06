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

package sqs

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/devops-thiago/opsllama/internal/clients"
	"github.com/devops-thiago/opsllama/internal/guard"
	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	// sqsNamespace is the CloudWatch namespace for SQS queue metrics.
	sqsNamespace = "AWS/SQS"
	// queueNameDimension is the CloudWatch dimension identifying a queue.
	queueNameDimension = "QueueName"

	// defaultWindow is the look-back applied to metric tools when the caller
	// does not provide a time range. Kept small so an unscoped call cannot pull
	// a large series.
	defaultWindow = time.Hour
	// maxWindow is the hard cap on a metric tool's requested time range.
	maxWindow = 7 * 24 * time.Hour

	// defaultPeriod / minPeriod / maxPeriod bound the metric aggregation period
	// in seconds. Periods must be a multiple of 60 within [minPeriod, maxPeriod].
	defaultPeriod = 300
	minPeriod     = 60
	maxPeriod     = 86400
	// maxDatapoints caps the number of datapoints (range/period) a single metric
	// call may request, mirroring the CloudWatch foundation tool.
	maxDatapoints = 1440

	// SQS queue names are at most 80 characters; URLs are longer. This bound is
	// generous enough for either while rejecting obviously malformed input.
	maxQueueIdentifierLen = 1024
)

const (
	// queueSelectorSchema is the JSON Schema shared by the attribute tools: exactly
	// one of queue_url or queue_name identifies the target queue.
	queueSelectorSchema = `{
	"type":"object",
	"additionalProperties":false,
	"properties":{
		"queue_url":{"type":"string","description":"Full SQS queue URL, e.g. 'https://sqs.us-east-1.amazonaws.com/123456789012/my-queue'. Provide this or queue_name (not both).","maxLength":1024},
		"queue_name":{"type":"string","description":"SQS queue name, e.g. 'my-queue'. Resolved to a URL via GetQueueUrl. Provide this or queue_url (not both).","maxLength":1024}
	},
	"required":[]
}`

	// metricSelectorSchema is the JSON Schema shared by the CloudWatch-backed metric
	// tools: a queue selector plus a bounded time range and aggregation period.
	metricSelectorSchema = `{
	"type":"object",
	"additionalProperties":false,
	"properties":{
		"queue_url":{"type":"string","description":"Full SQS queue URL. Provide this or queue_name (not both).","maxLength":1024},
		"queue_name":{"type":"string","description":"SQS queue name. Provide this or queue_url (not both).","maxLength":1024},
		"period":{"type":"integer","description":"Aggregation period in seconds; multiple of 60 between 60 and 86400 (default 300)","minimum":60,"maximum":86400},
		"start_time":{"type":"string","description":"RFC3339 start time; defaults to 1h before end_time"},
		"end_time":{"type":"string","description":"RFC3339 end time; defaults to now"}
	},
	"required":[]
}`
)

// requireSQS returns an error envelope when no SQS client is configured for the
// run, and the client otherwise.
func requireSQS(deps tools.Deps, tool string) (clients.SQSAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.SQS == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " requires AWS access; start opsllama with --enable-sqs and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.SQS, nil
}

// requireCloudWatch returns an error envelope when no CloudWatch client is
// configured for the run, and the client otherwise. SQS metric tools read from
// CloudWatch (namespace AWS/SQS), so they need the CloudWatch client in addition
// to SQS.
func requireCloudWatch(deps tools.Deps, tool string) (clients.CloudWatchAPI, *tools.Envelope) {
	if deps.AWS == nil || deps.AWS.CloudWatch == nil {
		return nil, &tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   tool + " reads SQS metrics from CloudWatch; start opsllama with --enable-sqs and --region (plus AWS credentials)",
			Retryable: false,
		}
	}
	return deps.AWS.CloudWatch, nil
}

// withSQSBreaker routes fn through the shared SQS circuit breaker when one is
// configured, falling back to a direct call otherwise.
func withSQSBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.SQS != nil {
		return guard.Execute(deps.Breakers.SQS, fn)
	}
	return fn()
}

// withCloudWatchBreaker routes fn through the single shared CloudWatch circuit
// breaker when one is configured, falling back to a direct call otherwise.
func withCloudWatchBreaker(deps tools.Deps, fn func() (any, error)) (any, error) {
	if deps.Breakers != nil && deps.Breakers.CloudWatch != nil {
		return guard.Execute(deps.Breakers.CloudWatch, fn)
	}
	return fn()
}

// resolveWindow derives the [start, end] bounds for a metric tool call. Empty
// strings default to the last defaultWindow ending now. Both bounds, when
// supplied, must be RFC3339, end must be after start, and the span must not
// exceed maxWindow. On any violation it returns a populated *tools.Envelope.
func resolveWindow(deps tools.Deps, startStr, endStr string) (start, end time.Time, env *tools.Envelope) {
	now := time.Now().UTC()
	if deps.Clock != nil {
		now = deps.Clock.Now().UTC()
	}

	if endStr == "" {
		end = now
	} else {
		t, err := time.Parse(time.RFC3339, endStr)
		if err != nil {
			return start, end, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "end_time must be RFC3339 format", Error: err.Error()}
		}
		end = t.UTC()
	}

	if startStr == "" {
		start = end.Add(-defaultWindow)
	} else {
		t, err := time.Parse(time.RFC3339, startStr)
		if err != nil {
			return start, end, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "start_time must be RFC3339 format", Error: err.Error()}
		}
		start = t.UTC()
	}

	if !end.After(start) {
		return start, end, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "end_time must be after start_time"}
	}
	if end.Sub(start) > maxWindow {
		return start, end, &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "time range exceeds the maximum of " + maxWindow.String() + "; narrow start_time/end_time",
		}
	}
	return start, end, nil
}

// validatePeriod normalises and bounds a metric aggregation period. A zero
// period defaults to defaultPeriod. The returned envelope is non-nil on error.
func validatePeriod(period int32) (int32, *tools.Envelope) {
	if period == 0 {
		return defaultPeriod, nil
	}
	if period < minPeriod || period > maxPeriod || period%60 != 0 {
		return 0, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "period must be a multiple of 60 between 60 and 86400 seconds"}
	}
	return period, nil
}

// capDatapoints rejects requests whose datapoint count (range/period) would
// exceed maxDatapoints. The returned envelope is non-nil on violation.
func capDatapoints(start, end time.Time, period int32) *tools.Envelope {
	want := int(math.Ceil(end.Sub(start).Seconds() / float64(period)))
	if want > maxDatapoints {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "requested datapoints exceed the cap of " + strconv.Itoa(maxDatapoints) + "; widen period or narrow the time range",
		}
	}
	return nil
}

// queueRef holds the resolved identity of a queue: its URL (required by SQS
// attribute calls) and its short name (the CloudWatch QueueName dimension).
type queueRef struct {
	URL  string
	Name string
}

// queueNameFromURL extracts the queue name (final path segment) from a queue
// URL, e.g. "https://sqs.us-east-1.amazonaws.com/123456789012/my-queue" ->
// "my-queue". Returns "" when the URL has no path segment.
func queueNameFromURL(url string) string {
	url = strings.TrimRight(url, "/")
	if i := strings.LastIndex(url, "/"); i >= 0 && i < len(url)-1 {
		return url[i+1:]
	}
	return ""
}

// resolveQueue turns the queue_url / queue_name arguments into a queueRef.
// Exactly one of queueURL or queueName must be non-empty (enforced by each
// tool's Validate). When only the name is given, GetQueueUrl resolves the URL;
// when the URL is given, the name is derived from its final path segment with
// no extra API call.
func resolveQueue(ctx context.Context, deps tools.Deps, client clients.SQSAPI, queueURL, queueName string) (queueRef, *tools.Envelope, error) {
	if queueURL != "" {
		name := queueNameFromURL(queueURL)
		if name == "" {
			return queueRef{}, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "queue_url does not contain a queue name path segment"}, nil
		}
		return queueRef{URL: queueURL, Name: name}, nil, nil
	}

	res, err := withSQSBreaker(deps, func() (any, error) {
		return client.GetQueueUrl(ctx, &awssqs.GetQueueUrlInput{QueueName: aws.String(queueName)})
	})
	if err != nil {
		return queueRef{}, nil, err
	}
	out := res.(*awssqs.GetQueueUrlOutput)
	return queueRef{URL: aws.ToString(out.QueueUrl), Name: queueName}, nil, nil
}

// metricPoint is a single timestamped metric value, formatted as strings for
// stable JSON across integer and floating-point metrics.
type metricPoint struct {
	Time  string `json:"time"`
	Value string `json:"value"`
}

// metricSeries is the result of one metric query within a GetMetricData call.
type metricSeries struct {
	id     string
	metric string
	stat   string
}

// fetchQueueMetricsInput groups the per-call parameters of fetchQueueMetrics
// (the queue name, the metric series to read, and the bounded time range plus
// aggregation period). ctx, deps, and cw stay separate as idiomatic arguments.
type fetchQueueMetricsInput struct {
	QueueName string
	Series    []metricSeries
	Period    int32
	Start     time.Time
	End       time.Time
}

// fetchQueueMetrics issues a single CloudWatch GetMetricData call for the given
// SQS queue metrics over [start, end] at period seconds, routed through the
// shared CloudWatch breaker. It returns the datapoints keyed by query id. The
// error (if any) is returned unmapped for the caller to pass to MapExecutionError.
func fetchQueueMetrics(ctx context.Context, deps tools.Deps, cw clients.CloudWatchAPI, in fetchQueueMetricsInput) (map[string][]metricPoint, error) {
	dims := []cwtypes.Dimension{{Name: aws.String(queueNameDimension), Value: aws.String(in.QueueName)}}
	queries := make([]cwtypes.MetricDataQuery, 0, len(in.Series))
	for _, s := range in.Series {
		queries = append(queries, cwtypes.MetricDataQuery{
			Id: aws.String(s.id),
			MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{
					Namespace:  aws.String(sqsNamespace),
					MetricName: aws.String(s.metric),
					Dimensions: dims,
				},
				Period: aws.Int32(in.Period),
				Stat:   aws.String(s.stat),
			},
			ReturnData: aws.Bool(true),
		})
	}

	// MaxDatapoints caps the datapoints for the *whole* request, not per series.
	// capDatapoints already bounds each series at maxDatapoints, so scale the
	// request cap by the number of queries to avoid silently truncating a
	// multi-series call (e.g. throughput's three queries).
	maxPerRequest := int32(maxDatapoints * len(in.Series)) //nolint:gosec // G115: len(in.Series) is 1-3 (caller-controlled), no overflow
	input := &cloudwatch.GetMetricDataInput{
		StartTime:         aws.Time(in.Start),
		EndTime:           aws.Time(in.End),
		MaxDatapoints:     aws.Int32(maxPerRequest),
		MetricDataQueries: queries,
	}

	res, err := withCloudWatchBreaker(deps, func() (any, error) {
		return cw.GetMetricData(ctx, input)
	})
	if err != nil {
		return nil, err
	}
	out := res.(*cloudwatch.GetMetricDataOutput)

	byID := make(map[string][]metricPoint, len(in.Series))
	for _, r := range out.MetricDataResults {
		pts := make([]metricPoint, 0, len(r.Timestamps))
		for i := range r.Timestamps {
			if i >= len(r.Values) {
				break
			}
			pts = append(pts, metricPoint{
				Time:  r.Timestamps[i].UTC().Format("2006-01-02T15:04:05Z07:00"),
				Value: strconv.FormatFloat(r.Values[i], 'f', -1, 64),
			})
		}
		byID[aws.ToString(r.Id)] = pts
	}
	return byID, nil
}

// queueArgs is the shared selector for the attribute tools (queue depth, DLQ):
// exactly one of QueueURL or QueueName identifies the queue.
type queueArgs struct {
	QueueURL  string `json:"queue_url,omitempty"`
	QueueName string `json:"queue_name,omitempty"`
}

// metricArgs is the shared argument set for the CloudWatch-backed metric tools:
// a queue selector plus a bounded time range and aggregation period.
type metricArgs struct {
	QueueURL  string `json:"queue_url,omitempty"`
	QueueName string `json:"queue_name,omitempty"`
	Period    int32  `json:"period,omitempty"`
	StartTime string `json:"start_time,omitempty"`
	EndTime   string `json:"end_time,omitempty"`
}

// unmarshalArgs decodes optional JSON arguments into dst, treating empty/null as
// an empty object. The returned envelope is non-nil only on malformed JSON.
func unmarshalArgs(raw json.RawMessage, dst any) *tools.Envelope {
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, dst); err != nil {
			return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "invalid JSON arguments", Error: err.Error()}
		}
	}
	return nil
}

// parseQueueArgs validates the shared queue selector for the attribute tools.
func parseQueueArgs(raw json.RawMessage) (queueArgs, *tools.Envelope) {
	var a queueArgs
	if env := unmarshalArgs(raw, &a); env != nil {
		return queueArgs{}, env
	}
	url, name, env := validateQueueArgs(a.QueueURL, a.QueueName)
	if env != nil {
		return queueArgs{}, env
	}
	a.QueueURL, a.QueueName = url, name
	return a, nil
}

// parseMetricArgs validates the shared metric-tool arguments (queue selector,
// period, and time range).
func parseMetricArgs(raw json.RawMessage) (metricArgs, *tools.Envelope) {
	var a metricArgs
	if env := unmarshalArgs(raw, &a); env != nil {
		return metricArgs{}, env
	}
	url, name, env := validateQueueArgs(a.QueueURL, a.QueueName)
	if env != nil {
		return metricArgs{}, env
	}
	period, penv := validatePeriod(a.Period)
	if penv != nil {
		return metricArgs{}, penv
	}
	a.QueueURL, a.QueueName, a.Period = url, name, period
	return a, nil
}

// mapErrEnvelope adapts tools.MapExecutionError to the (*Envelope, error)
// convention used by the run helpers below: a context error propagates as err,
// any other failure becomes a ready-to-return envelope.
func mapErrEnvelope(err error, summary string) (*tools.Envelope, error) {
	env, merr := tools.MapExecutionError(err, summary)
	if merr != nil {
		return nil, merr
	}
	return &env, nil
}

// resolveQueueForTool runs the shared prologue for the attribute tools: it
// requires an SQS client and resolves the queue identity. A non-nil envelope (or
// error) means the caller should return immediately.
func resolveQueueForTool(ctx context.Context, deps tools.Deps, tool string, a queueArgs) (clients.SQSAPI, queueRef, *tools.Envelope, error) {
	client, env := requireSQS(deps, tool)
	if env != nil {
		return nil, queueRef{}, env, nil
	}
	ref, qenv, err := resolveQueue(ctx, deps, client, a.QueueURL, a.QueueName)
	if qenv != nil {
		return nil, queueRef{}, qenv, nil
	}
	if err != nil {
		menv, merr := mapErrEnvelope(err, "SQS GetQueueUrl failed")
		return nil, queueRef{}, menv, merr
	}
	return client, ref, nil, nil
}

// runQueueMetricQuery runs the full pipeline shared by the CloudWatch-backed
// metric tools: it validates the SQS and CloudWatch clients, resolves the time
// window and queue, caps the datapoint count, and fetches the requested series.
// A non-nil envelope (or error) means the caller should return immediately;
// otherwise byID holds the datapoints keyed by series id and start/end bound the
// queried window.
func runQueueMetricQuery(ctx context.Context, deps tools.Deps, tool string, a metricArgs, series []metricSeries) (ref queueRef, byID map[string][]metricPoint, start, end time.Time, env *tools.Envelope, err error) {
	client, senv := requireSQS(deps, tool)
	if senv != nil {
		return ref, nil, start, end, senv, nil
	}
	cw, cenv := requireCloudWatch(deps, tool)
	if cenv != nil {
		return ref, nil, start, end, cenv, nil
	}
	start, end, wenv := resolveWindow(deps, a.StartTime, a.EndTime)
	if wenv != nil {
		return ref, nil, start, end, wenv, nil
	}
	if denv := capDatapoints(start, end, a.Period); denv != nil {
		return ref, nil, start, end, denv, nil
	}
	ref, qenv, qerr := resolveQueue(ctx, deps, client, a.QueueURL, a.QueueName)
	if qenv != nil {
		return ref, nil, start, end, qenv, nil
	}
	if qerr != nil {
		menv, merr := mapErrEnvelope(qerr, "SQS GetQueueUrl failed")
		return ref, nil, start, end, menv, merr
	}
	byID, qerr = fetchQueueMetrics(ctx, deps, cw, fetchQueueMetricsInput{
		QueueName: ref.Name,
		Series:    series,
		Period:    a.Period,
		Start:     start,
		End:       end,
	})
	if qerr != nil {
		menv, merr := mapErrEnvelope(qerr, "CloudWatch GetMetricData failed")
		return ref, nil, start, end, menv, merr
	}
	return ref, byID, start, end, nil, nil
}

// validateQueueArgs validates the shared queue_url / queue_name selector. It
// trims both, requires exactly one to be set, and enforces the length bound.
func validateQueueArgs(queueURL, queueName string) (url, name string, env *tools.Envelope) {
	url = strings.TrimSpace(queueURL)
	name = strings.TrimSpace(queueName)
	switch {
	case url == "" && name == "":
		return "", "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "exactly one of queue_url or queue_name is required"}
	case url != "" && name != "":
		return "", "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "provide only one of queue_url or queue_name, not both"}
	}
	if len(url) > maxQueueIdentifierLen || len(name) > maxQueueIdentifierLen {
		return "", "", &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "queue identifier is too long"}
	}
	return url, name, nil
}
