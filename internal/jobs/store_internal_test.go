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

// Package-internal tests for unexported helpers.
package jobs

import (
	"errors"
	"testing"
)

func TestFirstErr(t *testing.T) {
	a := errors.New("error a")
	b := errors.New("error b")

	if got := firstErr(a, b); !errors.Is(got, a) {
		t.Errorf("firstErr(a, b): expected a, got %v", got)
	}
	if got := firstErr(nil, b); !errors.Is(got, b) {
		t.Errorf("firstErr(nil, b): expected b, got %v", got)
	}
}
