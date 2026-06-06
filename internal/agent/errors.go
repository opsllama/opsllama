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

package agent

import "errors"

// Sentinel errors for programmatic inspection via errors.Is.
var (
	ErrSummarizationFailed = errors.New("summarisation failed")
	ErrSummarizationEmpty  = errors.New("summarisation returned empty text")
)

// sentinelWrap preserves the wrapped error's message while exposing sentinel via errors.Is.
type sentinelWrap struct {
	sentinel error
	err      error
}

func (e *sentinelWrap) Error() string { return e.err.Error() }
func (e *sentinelWrap) Unwrap() error { return e.err }
func (e *sentinelWrap) Is(target error) bool {
	return errors.Is(e.sentinel, target)
}

func wrapSentinel(sentinel, err error) error {
	if err == nil {
		return sentinel
	}
	return &sentinelWrap{sentinel: sentinel, err: err}
}
