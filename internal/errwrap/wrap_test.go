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

package errwrap_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devops-thiago/opsllama/internal/errwrap"
)

func TestWithSentinel_PreservesMessage(t *testing.T) {
	sentinel := errors.New("sentinel")
	cause := errors.New("underlying")
	wrapped := errwrap.WithSentinel(sentinel, fmt.Errorf("outer: %w", cause))

	require.ErrorIs(t, wrapped, sentinel)
	require.Equal(t, "outer: underlying", wrapped.Error())
}

func TestWithSentinel_NilErrIsNoOp(t *testing.T) {
	sentinel := errors.New("sentinel")
	require.NoError(t, errwrap.WithSentinel(sentinel, nil))
}

func TestWithSentinel_NilSentinelIsNoOp(t *testing.T) {
	cause := errors.New("underlying")
	require.Equal(t, cause, errwrap.WithSentinel(nil, cause))
}

func TestWithSentinel_UnwrapsUnderlying(t *testing.T) {
	sentinel := errors.New("sentinel")
	cause := errors.New("underlying")
	inner := fmt.Errorf("outer: %w", cause)
	wrapped := errwrap.WithSentinel(sentinel, inner)

	require.ErrorIs(t, wrapped, sentinel)
	require.ErrorIs(t, wrapped, cause)
	require.NotErrorIs(t, wrapped, errors.New("unrelated"))
	require.Equal(t, inner, errors.Unwrap(wrapped))
}
