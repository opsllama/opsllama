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
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestQueueNameFromURL(t *testing.T) {
	cases := map[string]string{
		"https://sqs.us-east-1.amazonaws.com/123456789012/orders":  "orders",
		"https://sqs.us-east-1.amazonaws.com/123456789012/orders/": "orders",
		"orders":   "",
		"":         "",
		"https://": "",
	}
	for in, want := range cases {
		assert.Equal(t, want, queueNameFromURL(in), in)
	}
}

func TestValidatePeriod(t *testing.T) {
	p, env := validatePeriod(0)
	assert.Nil(t, env)
	assert.Equal(t, int32(defaultPeriod), p)

	_, env = validatePeriod(45)
	assert.NotNil(t, env)

	p, env = validatePeriod(600)
	assert.Nil(t, env)
	assert.Equal(t, int32(600), p)
}

func TestParseRedrivePolicy(t *testing.T) {
	assert.Nil(t, parseRedrivePolicy(""))
	assert.Nil(t, parseRedrivePolicy("not json"))
	assert.Nil(t, parseRedrivePolicy(`{"maxReceiveCount":3}`)) // no target arn

	c := parseRedrivePolicy(`{"deadLetterTargetArn":"arn:aws:sqs:us-east-1:1:dlq","maxReceiveCount":"5"}`)
	if assert.NotNil(t, c) {
		assert.Equal(t, "5", c.MaxReceiveCount)
	}

	c = parseRedrivePolicy(`{"deadLetterTargetArn":"arn:aws:sqs:us-east-1:1:dlq","maxReceiveCount":7}`)
	if assert.NotNil(t, c) {
		assert.Equal(t, "7", c.MaxReceiveCount)
	}
}

func TestMaxValue(t *testing.T) {
	assert.Equal(t, "0", maxValue(nil))
	// only an unparseable point => not found => "0"
	assert.Equal(t, "0", maxValue([]metricPoint{{Value: "bad"}}))
	// mix of valid and unparseable; largest valid wins
	got := maxValue([]metricPoint{{Value: "10"}, {Value: "bad"}, {Value: "42"}, {Value: "7"}})
	assert.Equal(t, "42", got)
}

func TestSumValues(t *testing.T) {
	assert.Equal(t, "0", sumValues(nil))
	// unparseable points are skipped
	assert.Equal(t, "12", sumValues([]metricPoint{{Value: "5"}, {Value: "bad"}, {Value: "7"}}))
}

func TestFormatSecondsLabel(t *testing.T) {
	assert.Equal(t, "0s", formatSecondsLabel(""))
	assert.Equal(t, "120s", formatSecondsLabel("120"))
}

func TestQueueNameFromURL_TrailingSlashes(t *testing.T) {
	assert.Equal(t, "q", queueNameFromURL("https://sqs.us-east-1.amazonaws.com/1/q///"))
}
