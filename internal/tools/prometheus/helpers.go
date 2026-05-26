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

package prometheus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	prometheusv1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"github.com/devops-thiago/opsllama/internal/tools"
)

const (
	invalidJSONSummary = "invalid JSON arguments"
	maxQueryLen        = 2000
	maxLabelLen        = 256
	maxLimitDefault    = 200
	maxLimitCap        = 500
	defaultToolTimeout = 30 * time.Second
)

// unmarshalArgs decodes raw JSON into T, returning an error Envelope on failure.
func unmarshalArgs[T any](raw json.RawMessage) (T, *tools.Envelope) {
	var a T
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: invalidJSONSummary, Error: err.Error()}
	}
	return a, nil
}

// notConfigured returns the standard "enable-prometheus not set" envelope.
func notConfigured() (tools.Envelope, error) {
	return tools.Envelope{
		Outcome: tools.OutcomeError,
		Summary: "Prometheus not configured; start opsllama with --enable-prometheus --prometheus-url <url>",
	}, nil
}

// withPrometheus guards an Execute body: if deps.Prometheus is nil it returns
// the standard notConfigured envelope; otherwise it delegates to fn.
func withPrometheus(deps tools.Deps, fn func() (tools.Envelope, error)) (tools.Envelope, error) {
	if deps.Prometheus == nil {
		return notConfigured()
	}
	return fn()
}

// mapPrometheusError converts a Prometheus API error to an Envelope.
// parentCtx is the caller's (un-derived) context: if it is already done the
// error is propagated so the agent loop can clean up; if the tool's own derived
// context timed out/was canceled while the parent is still alive a retryable
// Envelope is returned instead.  All other errors become a non-nil Envelope
// with nil error.
func mapPrometheusError(parentCtx context.Context, err error) (tools.Envelope, error) {
	// Parent context is done → propagate so the agent loop can handle it.
	if parentCtx.Err() != nil {
		return tools.Envelope{}, parentCtx.Err()
	}
	// Tool-local context expired or was canceled while the parent is still alive.
	if errors.Is(err, context.DeadlineExceeded) {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "Prometheus request timed out",
			Retryable: true,
		}, nil
	}
	if errors.Is(err, context.Canceled) {
		return tools.Envelope{
			Outcome:   tools.OutcomeError,
			Summary:   "Prometheus request canceled",
			Retryable: true,
		}, nil
	}
	var pErr *prometheusv1.Error
	if errors.As(err, &pErr) {
		switch pErr.Type {
		case prometheusv1.ErrBadData:
			// Bad PromQL or bad input — tell the model what's wrong so it can retry.
			// Scrub before returning: the detail can echo the submitted query which may
			// contain secret-like label matchers (e.g. {token="secret123"}).
			detail := tools.ScrubRedact(pErr.Detail)
			if detail == "" {
				detail = tools.ScrubRedact(pErr.Msg)
			}
			return tools.Envelope{
				Outcome:   tools.OutcomeError,
				Summary:   "invalid query or bad input: " + detail,
				Error:     tools.ScrubRedact(pErr.Error()),
				Retryable: true,
			}, nil
		case prometheusv1.ErrTimeout:
			return tools.Envelope{
				Outcome:   tools.OutcomeError,
				Summary:   "Prometheus query timed out",
				Error:     tools.ScrubRedact(pErr.Error()),
				Retryable: true,
			}, nil
		case prometheusv1.ErrServer:
			return tools.Envelope{
				Outcome:   tools.OutcomeError,
				Summary:   "Prometheus server error",
				Error:     tools.ScrubRedact(pErr.Error()),
				Retryable: true,
			}, nil
		case prometheusv1.ErrClient:
			// 4xx — check for auth errors on the raw message before scrubbing.
			if strings.Contains(pErr.Msg, "401") || strings.Contains(pErr.Msg, "403") {
				return tools.Envelope{
					Outcome:   tools.OutcomeBlocked,
					Summary:   "access denied",
					Error:     tools.ScrubRedact(pErr.Error()),
					Retryable: false,
				}, nil
			}
			return tools.Envelope{
				Outcome:   tools.OutcomeError,
				Summary:   "Prometheus client error: " + tools.ScrubRedact(pErr.Msg),
				Error:     tools.ScrubRedact(pErr.Error()),
				Retryable: false,
			}, nil
		default:
			return tools.Envelope{
				Outcome:   tools.OutcomeError,
				Summary:   "Prometheus error",
				Error:     tools.ScrubRedact(pErr.Error()),
				Retryable: false,
			}, nil
		}
	}
	return tools.Envelope{
		Outcome:   tools.OutcomeError,
		Summary:   "Prometheus error",
		Error:     tools.ScrubRedact(err.Error()),
		Retryable: false,
	}, nil
}

// validateQueryString checks a PromQL query for basic structural validity.
func validateQueryString(q string) *tools.Envelope {
	if strings.TrimSpace(q) == "" {
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "query is required"}
	}
	if len(q) > maxQueryLen {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: fmt.Sprintf("query exceeds maximum length of %d chars (%d)", maxQueryLen, len(q)),
		}
	}
	return nil
}

var labelNameRegex = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// validateLabelName checks that a Prometheus label name is non-empty, within
// length limits, matches the standard Prometheus label name pattern, and does
// not start with __ (reserved for internal labels).
func validateLabelName(label *string) *tools.Envelope {
	*label = strings.TrimSpace(*label)
	l := *label
	if l == "" {
		return &tools.Envelope{Outcome: tools.OutcomeInvalidArgs, Summary: "label is required"}
	}
	if len(l) > maxLabelLen {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: fmt.Sprintf("label exceeds maximum length of %d chars", maxLabelLen),
		}
	}
	if strings.HasPrefix(l, "__") {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "label names starting with __ are reserved; use a user-defined label",
		}
	}
	if !labelNameRegex.MatchString(l) {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "label must match pattern ^[a-zA-Z_][a-zA-Z0-9_]*$",
		}
	}
	return nil
}

// clampLimit returns limit clamped to [1, maxCap], defaulting to def when limit <= 0.
func clampLimit(limit, def, maxCap int) int {
	if limit <= 0 {
		return def
	}
	if limit > maxCap {
		return maxCap
	}
	return limit
}

// parseRFC3339 parses an RFC3339 timestamp, returning an error Envelope on failure.
func parseRFC3339(field, s string) (time.Time, *tools.Envelope) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: fmt.Sprintf("%s must be RFC3339 (e.g. 2006-01-02T15:04:05Z): %s", field, err.Error()),
		}
	}
	return t, nil
}

// parseDuration parses a Go duration string (e.g. "30s", "1m"), returning an
// error Envelope on failure. Callers are responsible for not passing an empty
// string (all call sites guard with `if s != ""`).
func parseDuration(field, s string) (time.Duration, *tools.Envelope) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: fmt.Sprintf("%s must be a valid Go duration (e.g. 30s, 1m, 5m): %s", field, err.Error()),
		}
	}
	return d, nil
}

// lookbackWindow is the time range sent to discovery endpoints when no explicit
// window is provided by the caller. 1 hour covers recent scrapes without being
// so wide that it returns stale series from decommissioned services.
const lookbackWindow = time.Hour

var metricNameRegex = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)

// sensitiveKeySubstrings lists label-name substrings that signal the associated
// value should be fully redacted regardless of its format. For example a label
// whose key is "token" or "db_password" is sensitive even if its raw value does
// not match a key=value pattern that ScrubRedact normally looks for.
var sensitiveKeySubstrings = []string{
	"secret", "password", "passwd", "credential",
	"token", "apikey", "api_key",
}

// scrubWarnings returns a copy of warnings with every entry passed through
// tools.ScrubRedact. Warnings from Prometheus are server-supplied strings that
// can echo query text or label matchers containing sensitive values.
func scrubWarnings(warnings []string) []string {
	out := make([]string, len(warnings))
	for i, w := range warnings {
		out[i] = tools.ScrubRedact(w)
	}
	return out
}

// scrubLabelValue returns a redacted placeholder when labelKey indicates the
// value is intrinsically sensitive; otherwise it delegates to tools.ScrubRedact
// for pattern-based detection (e.g. key=value, Bearer tokens, JWTs).
func scrubLabelValue(labelKey, value string) string {
	lower := strings.ToLower(labelKey)
	for _, s := range sensitiveKeySubstrings {
		if strings.Contains(lower, s) {
			return "[REDACTED]"
		}
	}
	return tools.ScrubRedact(value)
}

// validateMetricName checks that a metric name is non-empty, within length
// limits, and matches the standard Prometheus metric-name regex.
func validateMetricName(metric string) *tools.Envelope {
	if metric == "" {
		return nil
	}
	if len(metric) > 256 {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "metric exceeds 256 chars",
		}
	}
	if !metricNameRegex.MatchString(metric) {
		return &tools.Envelope{
			Outcome: tools.OutcomeInvalidArgs,
			Summary: "metric name must be a valid Prometheus metric name matching ^[a-zA-Z_:][a-zA-Z0-9_:]*$",
		}
	}
	return nil
}
