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

// JSON Schema constants for all Prometheus tools.
// additionalProperties:false on every schema prevents the model from
// inventing fields that the tool does not support.

const schemaListMetrics = `{
	"type": "object",
	"additionalProperties": false,
	"properties": {
		"filter": {
			"type": "string",
			"maxLength": 128,
			"description": "Optional substring filter applied to metric names (case-insensitive). Empty returns all metrics up to limit."
		},
		"limit": {
			"type": "integer",
			"minimum": 1,
			"maximum": 500,
			"description": "Maximum number of metric names to return. Default 200."
		}
	},
	"required": []
}`

const schemaGetLabelNames = `{
	"type": "object",
	"additionalProperties": false,
	"properties": {
		"metric": {
			"type": "string",
			"maxLength": 256,
			"description": "Optional metric name to scope the label discovery (e.g. 'http_requests_total'). Empty returns labels present across all metrics."
		}
	},
	"required": []
}`

const schemaGetLabelValues = `{
	"type": "object",
	"additionalProperties": false,
	"properties": {
		"label": {
			"type": "string",
			"maxLength": 256,
			"description": "Label name to retrieve values for (e.g. 'namespace', 'pod', 'status_code'). Must not start with '__'."
		},
		"metric": {
			"type": "string",
			"maxLength": 256,
			"description": "Optional metric name to scope the value discovery."
		},
		"limit": {
			"type": "integer",
			"minimum": 1,
			"maximum": 500,
			"description": "Maximum number of values to return. Default 200."
		}
	},
	"required": ["label"]
}`

const schemaListAlerts = `{
	"type": "object",
	"additionalProperties": false,
	"properties": {
		"severity": {
			"type": "string",
			"maxLength": 64,
			"description": "Filter by severity label value (e.g. 'critical', 'warning'). Empty returns all active alerts."
		},
		"state": {
			"type": "string",
			"enum": ["firing", "pending", ""],
			"description": "Filter by alert state. Empty returns all states."
		}
	},
	"required": []
}`

const schemaListRules = `{
	"type": "object",
	"additionalProperties": false,
	"properties": {
		"type": {
			"type": "string",
			"enum": ["alerting", "recording", ""],
			"description": "Filter to only alerting or recording rules. Empty returns all."
		},
		"name_filter": {
			"type": "string",
			"maxLength": 256,
			"description": "Optional substring filter on rule name."
		}
	},
	"required": []
}`

const schemaQuery = `{
	"type": "object",
	"additionalProperties": false,
	"properties": {
		"query": {
			"type": "string",
			"maxLength": 2000,
			"description": "PromQL instant query expression."
		},
		"timeout": {
			"type": "string",
			"maxLength": 16,
			"description": "Optional query timeout as a Go duration (e.g. '30s', '1m'). Defaults to 30s. Maximum 60s."
		}
	},
	"required": ["query"]
}`

const schemaQueryRange = `{
	"type": "object",
	"additionalProperties": false,
	"properties": {
		"query": {
			"type": "string",
			"maxLength": 2000,
			"description": "PromQL range query expression."
		},
		"start": {
			"type": "string",
			"description": "Range start as RFC3339 timestamp (e.g. '2026-05-22T10:00:00Z')."
		},
		"end": {
			"type": "string",
			"description": "Range end as RFC3339 timestamp. Must be after start. Maximum 1 hour range from start."
		},
		"step": {
			"type": "string",
			"maxLength": 16,
			"description": "Resolution step as Go duration (e.g. '1m', '5m'). Minimum 30s. Defaults to 1m."
		}
	},
	"required": ["query", "start", "end"]
}`
