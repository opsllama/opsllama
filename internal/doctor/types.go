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

// Package doctor verifies that Ollama, Kubernetes, AWS, and enabled
// integrations are reachable and properly configured without calling the model.
package doctor

// Status represents the outcome of a single diagnostic check.
type Status string

// Supported check statuses.
const (
	StatusPass Status = "pass"
	StatusWarn Status = "warn"
	StatusFail Status = "fail"
	StatusSkip Status = "skip"
)

// Check holds the result of one environment check.
type Check struct {
	Group    string `json:"group"`
	Name     string `json:"name"`
	Status   Status `json:"status"`
	Required bool   `json:"required"`
	Detail   string `json:"detail,omitempty"`
	Hint     string `json:"hint,omitempty"`
}

// Summary counts checks by status.
type Summary struct {
	Pass int `json:"pass"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
	Skip int `json:"skip"`
}

// Report is the full result returned by Run.
type Report struct {
	Checks  []Check `json:"checks"`
	Summary Summary `json:"summary"`
	OK      bool    `json:"ok"`
}

func (r *Report) add(c Check) {
	r.Checks = append(r.Checks, c)
}

func (r *Report) finalize() {
	r.Summary = Summary{}
	r.OK = true
	for _, c := range r.Checks {
		switch c.Status {
		case StatusPass:
			r.Summary.Pass++
		case StatusWarn:
			r.Summary.Warn++
		case StatusFail:
			r.Summary.Fail++
			if c.Required {
				r.OK = false
			}
		case StatusSkip:
			r.Summary.Skip++
		}
	}
}

// HasFailure reports whether any required check failed.
func (r Report) HasFailure() bool {
	return !r.OK
}
