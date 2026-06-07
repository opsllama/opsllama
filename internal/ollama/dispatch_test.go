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

package ollama

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	ollamaapi "github.com/ollama/ollama/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShouldNonStreamFallback(t *testing.T) {
	assert.True(t, shouldNonStreamFallback(errors.New("not valid json")))
	assert.True(t, shouldNonStreamFallback(errors.New("unexpected end of JSON input")))
	assert.True(t, shouldNonStreamFallback(errors.New("invalid character 'x' looking for beginning of value")))
	assert.True(t, shouldNonStreamFallback(errors.New("stream ended with eof")))
	assert.True(t, shouldNonStreamFallback(io.EOF))
	assert.False(t, shouldNonStreamFallback(nil))
	assert.False(t, shouldNonStreamFallback(errors.New("model overloaded")))
	assert.False(t, shouldNonStreamFallback(errors.New("upstream stream reset")))
}

func TestAsyncToolDispatch_WaitsForHandlers(t *testing.T) {
	dispatch := newAsyncToolDispatch(context.Background(), func(_ context.Context, _ ollamaapi.ToolCall) error {
		return nil
	})
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Name: "x"}}
	tc.Function.Arguments.Set("k", "v")
	require.NoError(t, dispatch.onComplete(tc))
	require.NoError(t, dispatch.wait())
}

func TestAsyncToolDispatch_PropagatesHandlerError(t *testing.T) {
	dispatch := newAsyncToolDispatch(context.Background(), func(_ context.Context, _ ollamaapi.ToolCall) error {
		return context.Canceled
	})
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Name: "x"}}
	tc.Function.Arguments.Set("k", "v")
	require.NoError(t, dispatch.onComplete(tc))
	err := dispatch.wait()
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestAsyncToolDispatch_NilHandler(t *testing.T) {
	dispatch := newAsyncToolDispatch(context.Background(), nil)
	require.NoError(t, dispatch.onComplete(ollamaapi.ToolCall{}))
	require.NoError(t, dispatch.wait())
}

func TestAsyncToolDispatch_ShutdownClosesWorker(t *testing.T) {
	dispatch := newAsyncToolDispatch(context.Background(), func(_ context.Context, _ ollamaapi.ToolCall) error {
		return nil
	})
	require.NoError(t, dispatch.shutdown())
	require.NoError(t, dispatch.shutdown())
}

func TestAsyncToolDispatch_OnCompleteReturnsStoredErrorAfterCancel(t *testing.T) {
	handlerErr := errors.New("handler failed")
	ctx, cancel := context.WithCancel(context.Background())
	hold := make(chan struct{})
	dispatch := newAsyncToolDispatchSized(ctx, func(_ context.Context, _ ollamaapi.ToolCall) error {
		<-hold
		return handlerErr
	}, 0)
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Name: "x"}}
	tc.Function.Arguments.Set("k", "v")

	require.NoError(t, dispatch.onComplete(tc))
	cancel()
	close(hold)
	require.ErrorIs(t, dispatch.wait(), handlerErr)

	err := dispatch.onComplete(tc)
	require.ErrorIs(t, err, handlerErr)
}

func TestAsyncToolDispatch_OnCompleteAfterHandlerError(t *testing.T) {
	handlerErr := errors.New("handler failed")
	dispatch := newAsyncToolDispatch(context.Background(), func(_ context.Context, _ ollamaapi.ToolCall) error {
		return handlerErr
	})
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Name: "x"}}
	tc.Function.Arguments.Set("k", "v")
	require.NoError(t, dispatch.onComplete(tc))
	require.Error(t, dispatch.wait())

	err := dispatch.onComplete(tc)
	require.Error(t, err)
	assert.ErrorIs(t, err, handlerErr)
}

func TestAsyncToolDispatch_WorkerSkipsJobsAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	hold := make(chan struct{})
	started := make(chan struct{}, 1)
	dispatch := newAsyncToolDispatchSized(ctx, func(_ context.Context, _ ollamaapi.ToolCall) error {
		calls.Add(1)
		started <- struct{}{}
		<-hold
		return nil
	}, 1)
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Name: "x"}}
	tc.Function.Arguments.Set("k", "v")

	require.NoError(t, dispatch.onComplete(tc))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("handler must start")
	}
	require.NoError(t, dispatch.onComplete(tc))
	cancel()
	close(hold)
	require.NoError(t, dispatch.shutdown())
	assert.Equal(t, int32(1), calls.Load())
}

func TestAsyncToolDispatch_DrainsQueueAfterHandlerError(t *testing.T) {
	var calls atomic.Int32
	handlerErr := errors.New("boom")
	dispatch := newAsyncToolDispatch(context.Background(), func(_ context.Context, _ ollamaapi.ToolCall) error {
		calls.Add(1)
		return handlerErr
	})
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Name: "x"}}
	tc.Function.Arguments.Set("k", "v")
	require.NoError(t, dispatch.onComplete(tc))
	require.NoError(t, dispatch.onComplete(tc))
	require.NoError(t, dispatch.onComplete(tc))
	err := dispatch.wait()
	require.ErrorIs(t, err, handlerErr)
	assert.Equal(t, int32(1), calls.Load())
}

func TestAsyncToolDispatch_OnCompleteAfterCancelWithFullQueue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{}, 1)
	hold := make(chan struct{})
	dispatch := newAsyncToolDispatchSized(ctx, func(_ context.Context, _ ollamaapi.ToolCall) error {
		started <- struct{}{}
		<-hold
		return nil
	}, 0)
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Name: "x"}}
	tc.Function.Arguments.Set("k", "v")

	require.NoError(t, dispatch.onComplete(tc))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("handler must start")
	}

	errCh := make(chan error, 1)
	go func() { errCh <- dispatch.onComplete(tc) }()
	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("blocked enqueue must return after cancel")
	}
	close(hold)
	require.NoError(t, dispatch.shutdown())
}

func TestAsyncToolDispatch_ShutdownWaitsForWorker(t *testing.T) {
	dispatch := newAsyncToolDispatch(context.Background(), func(_ context.Context, _ ollamaapi.ToolCall) error {
		return nil
	})
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Name: "x"}}
	tc.Function.Arguments.Set("k", "v")
	require.NoError(t, dispatch.onComplete(tc))
	require.NoError(t, dispatch.shutdown())
}

func TestAsyncToolDispatch_OnCompleteDoesNotBlock(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	dispatch := newAsyncToolDispatch(context.Background(), func(_ context.Context, _ ollamaapi.ToolCall) error {
		started <- struct{}{}
		<-release
		return nil
	})
	tc := ollamaapi.ToolCall{Function: ollamaapi.ToolCallFunction{Name: "x"}}
	tc.Function.Arguments.Set("k", "v")

	require.NoError(t, dispatch.onComplete(tc))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker must start first handler")
	}
	require.NoError(t, dispatch.onComplete(tc), "enqueue must not block while handler runs")
	close(release)
	require.NoError(t, dispatch.wait())
}
