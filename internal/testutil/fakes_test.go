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

package testutil_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/audit"
	"github.com/devops-thiago/opsllama/internal/testutil"
)

func TestCaptureAudit_Emit(t *testing.T) {
	ca := &testutil.CaptureAudit{}

	// Valid event
	ca.Emit(&audit.Event{Action: "test_action"})
	require.Len(t, ca.Events, 1)
	assert.Equal(t, "test_action", ca.Events[0].Action)

	// Nil event must be safely ignored without panic
	require.NotPanics(t, func() {
		ca.Emit(nil)
	})
	assert.Len(t, ca.Events, 1) // should still be 1
}
