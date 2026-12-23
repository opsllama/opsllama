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

package openaicompat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/opsllama/opsllama/internal/llm"
)

func TestStream_TextContentAndUsage(t *testing.T) {
	t.Parallel()

	sse := strings.Join([]string{
		": keepalive",
		"",
		"event: message",
		"id: 1",
		"retry: 1000",
		`data: {"choices":[{"delta":{"role":"assistant","content":"Hello "}}]}`,
		"",
		`data: {"choices":[{"delta":{"content":"world!"}}]}`,
		"",
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		"",
		`data: {"choices":[],"usage":{"prompt_tokens":42,"completion_tokens":7}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")

	var chunks int
	res, err := consumeSSEStream(context.Background(), strings.NewReader(sse), false, llm.ChatOptions{
		OnStreamChunk: func() error {
			chunks++
			return nil
		},
	})
	require.NoError(t, err)
	require.Equal(t, "assistant", res.Message.Role)
	require.Equal(t, "Hello world!", res.Message.Content)
	require.Equal(t, 42, res.Usage.PromptEvalCount)
	require.Equal(t, 7, res.Usage.EvalCount)
	// Two content chunks are substantive; terminal finish/usage-only frames are skipped.
	require.Equal(t, 2, chunks)
}

func TestStream_FragmentedToolCallsAndMidStreamDispatch(t *testing.T) {
	t.Parallel()

	pr, pw := io.Pipe()
	firstDispatched := make(chan struct{})
	var (
		mu         sync.Mutex
		dispatched []llm.ToolCall
	)

	errCh := make(chan error, 1)
	resCh := make(chan llm.TurnResult, 1)
	go func() {
		res, err := consumeSSEStream(context.Background(), pr, false, llm.ChatOptions{
			OnToolCall: func(_ context.Context, tc llm.ToolCall) error {
				mu.Lock()
				dispatched = append(dispatched, tc)
				if tc.Index == 0 {
					close(firstDispatched)
				}
				mu.Unlock()
				return nil
			},
		})
		resCh <- res
		errCh <- err
	}()

	writeLine := func(s string) {
		_, werr := fmt.Fprintf(pw, "%s\n", s)
		require.NoError(t, werr)
	}

	// Tool call 0 across 3 fragments.
	writeLine(`data: {"choices":[{"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"tc_a","type":"function","function":{"name":"list_pods","arguments":""}}]}}]}`)
	writeLine(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"name"}}]}}` + "]}")
	writeLine(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"space\":\"prod\"}"}}]}}]}`)

	// Start tool call 1 — must trigger mid-stream dispatch of tool call 0 before tool call 1 finishes.
	writeLine(`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"tc_b","type":"function","function":{"name":"get_logs","arguments":"{\"pod\":"}}]}}]}`)

	select {
	case <-firstDispatched:
	case <-time.After(2 * time.Second):
		t.Fatal("expected tool call 0 to be dispatched mid-stream when index 1 started")
	}

	writeLine(`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\"api-1\"}"}}]}}]}`)
	writeLine(`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
	writeLine("data: [DONE]")
	require.NoError(t, pw.Close())

	require.NoError(t, <-errCh)
	res := <-resCh
	require.Len(t, res.Message.ToolCalls, 2)
	require.Equal(t, "tc_a", res.Message.ToolCalls[0].ID)
	require.Equal(t, "list_pods", res.Message.ToolCalls[0].Name)
	require.JSONEq(t, `{"namespace":"prod"}`, string(res.Message.ToolCalls[0].Arguments))
	require.Equal(t, "tc_b", res.Message.ToolCalls[1].ID)
	require.Equal(t, "get_logs", res.Message.ToolCalls[1].Name)
	require.JSONEq(t, `{"pod":"api-1"}`, string(res.Message.ToolCalls[1].Arguments))

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, dispatched, 2)
	require.Equal(t, 0, dispatched[0].Index)
	require.Equal(t, 1, dispatched[1].Index)
}

func TestStream_FinalReportNeverDispatchedMidStream(t *testing.T) {
	t.Parallel()

	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc_0","function":{"name":"final_report","arguments":"{\"summary\":\"ok\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"tc_1","function":{"name":"list_pods","arguments":"{}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		"data: [DONE]",
	}, "\n")

	var dispatched []string
	res, err := consumeSSEStream(context.Background(), strings.NewReader(sse), false, llm.ChatOptions{
		OnToolCall: func(_ context.Context, tc llm.ToolCall) error {
			dispatched = append(dispatched, tc.Name)
			return nil
		},
	})
	require.NoError(t, err)
	require.Empty(t, dispatched)
	require.Len(t, res.Message.ToolCalls, 2)
	require.Equal(t, "final_report", res.Message.ToolCalls[0].Name)
}

func TestStream_EmptyArgumentsNormalizedAndMissingIDSynthesized(t *testing.T) {
	t.Parallel()

	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"","function":{"name":"list_namespaces","arguments":""}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		"data: [DONE]",
	}, "\n")

	res, err := consumeSSEStream(context.Background(), strings.NewReader(sse), false, llm.ChatOptions{})
	require.NoError(t, err)
	require.Len(t, res.Message.ToolCalls, 1)
	require.Equal(t, "call_0", res.Message.ToolCalls[0].ID)
	require.JSONEq(t, "{}", string(res.Message.ToolCalls[0].Arguments))
}

func TestStream_InvalidTruncatedJSONReturnsError(t *testing.T) {
	t.Parallel()

	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc_bad","function":{"name":"describe_pod","arguments":"{\"pod\": \"abc"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		"data: [DONE]",
	}, "\n")

	_, err := consumeSSEStream(context.Background(), strings.NewReader(sse), false, llm.ChatOptions{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "describe_pod")
	require.Contains(t, err.Error(), "invalid JSON")
}

func TestStream_StripsThinkingAndReasoningWhenDisabled(t *testing.T) {
	t.Parallel()

	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"hidden reasoning 1"}}]}`,
		`data: {"choices":[{"delta":{"reasoning":"hidden reasoning 2"}}]}`,
		`data: {"choices":[{"delta":{"content":"<think>secret</think>answer"}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		"data: [DONE]",
	}, "\n")

	res, err := consumeSSEStream(context.Background(), strings.NewReader(sse), false, llm.ChatOptions{})
	require.NoError(t, err)
	require.Equal(t, "answer", res.Message.Content)
}

func TestStream_PreservesThinkTagsWhenEnabled(t *testing.T) {
	t.Parallel()

	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"<think>plan</think>answer"}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		"data: [DONE]",
	}, "\n")

	res, err := consumeSSEStream(context.Background(), strings.NewReader(sse), true, llm.ChatOptions{})
	require.NoError(t, err)
	require.Equal(t, "<think>plan</think>answer", res.Message.Content)
}

func TestStream_HandlerErrorCancelsAndNoGoroutineLeak(t *testing.T) {
	defer goleak.VerifyNone(t)

	sentinel := errors.New("tool handler boom")
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc_0","function":{"name":"list_pods","arguments":"{}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"tc_1","function":{"name":"get_logs","arguments":"{}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		"data: [DONE]",
	}, "\n")

	_, err := consumeSSEStream(context.Background(), strings.NewReader(sse), false, llm.ChatOptions{
		OnToolCall: func(_ context.Context, _ llm.ToolCall) error {
			return sentinel
		},
	})
	require.ErrorIs(t, err, sentinel)
}

func TestStream_LargeSSELineUpTo4MiB(t *testing.T) {
	t.Parallel()

	big := strings.Repeat("A", 512*1024)
	sse := fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\ndata: [DONE]\n", big)

	res, err := consumeSSEStream(context.Background(), strings.NewReader(sse), false, llm.ChatOptions{})
	require.NoError(t, err)
	require.Equal(t, big, res.Message.Content)
}

func TestStream_EdgeCasesAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("missing function name with args errors", func(t *testing.T) {
		t.Parallel()
		sse := "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"id1\",\"function\":{\"arguments\":\"{}\"}}]}}]}\ndata: [DONE]\n"
		_, err := consumeSSEStream(context.Background(), strings.NewReader(sse), false, llm.ChatOptions{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "missing function name")
	})

	t.Run("malformed chunk JSON errors", func(t *testing.T) {
		t.Parallel()
		_, err := consumeSSEStream(context.Background(), strings.NewReader("data: {bad\n"), false, llm.ChatOptions{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "decode SSE chunk")
	})

	t.Run("stream chunk hook error aborts", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("hook failed")
		sse := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\ndata: [DONE]\n"
		_, err := consumeSSEStream(context.Background(), strings.NewReader(sse), false, llm.ChatOptions{
			OnStreamChunk: func() error { return sentinel },
		})
		require.ErrorIs(t, err, sentinel)
	})

	t.Run("nil and out-of-range tool indices append within cap then error", func(t *testing.T) {
		t.Parallel()
		a := newToolCallStreamAssembler(nil)
		huge := maxToolCallStreamIndex + 10
		idx, err := a.resolveSlotIndex(nil)
		require.NoError(t, err)
		require.Equal(t, 0, idx)
		idx, err = a.resolveSlotIndex(&huge)
		require.NoError(t, err)
		require.Equal(t, 0, idx)

		for i := 0; i <= maxToolCallStreamIndex; i++ {
			require.NoError(t, a.ingest([]streamToolCallDelta{
				{Index: nil, ID: "id", Function: streamToolCallFuncDelta{Name: "t", Arguments: "{}"}},
			}))
		}
		err = a.ingest([]streamToolCallDelta{
			{Index: &huge, ID: "overflow", Function: streamToolCallFuncDelta{Name: "t", Arguments: "{}"}},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeded maximum")
	})

	t.Run("dispatchPriorSlots and finalize propagate handler errors and skip empty slots", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("dispatch fail")
		idx0, idx1 := 0, 1
		a := newToolCallStreamAssembler(func(_ llm.ToolCall) error {
			return sentinel
		})
		err := a.ingest([]streamToolCallDelta{
			{Index: &idx0, ID: "c0", Function: streamToolCallFuncDelta{Name: "t0", Arguments: "{}"}},
			{Index: &idx1, ID: "c1", Function: streamToolCallFuncDelta{Name: "t1", Arguments: "{}"}},
		})
		require.ErrorIs(t, err, sentinel)

		aFinal := newToolCallStreamAssembler(func(_ llm.ToolCall) error {
			return sentinel
		})
		require.NoError(t, aFinal.ingest([]streamToolCallDelta{
			{Index: &idx0, ID: "c0", Function: streamToolCallFuncDelta{Name: "t0", Arguments: "{}"}},
		}))
		_, err = aFinal.finalize()
		require.ErrorIs(t, err, sentinel)

		// Empty/unnamed slot before a valid slot is skipped cleanly during dispatch.
		var dispatched []string
		aSkip := newToolCallStreamAssembler(func(tc llm.ToolCall) error {
			dispatched = append(dispatched, tc.Name)
			return nil
		})
		idx2 := 2
		require.NoError(t, aSkip.ingest([]streamToolCallDelta{
			{Index: &idx1, ID: "c1", Function: streamToolCallFuncDelta{Name: "t1", Arguments: "{}"}},
			{Index: &idx2, ID: "c2", Function: streamToolCallFuncDelta{Name: "t2", Arguments: "{}"}},
		}))
		// Re-ingesting a higher index skips already-dispatched slot 1.
		idx3 := 3
		require.NoError(t, aSkip.ingest([]streamToolCallDelta{
			{Index: &idx3, ID: "c3", Function: streamToolCallFuncDelta{Name: "t3", Arguments: "{}"}},
		}))
		require.Equal(t, []string{"t1", "t2"}, dispatched)
	})

	t.Run("shouldNonStreamFallback", func(t *testing.T) {
		t.Parallel()
		require.False(t, shouldNonStreamFallback(nil))
		require.True(t, shouldNonStreamFallback(io.EOF))
		require.True(t, shouldNonStreamFallback(&httpStatusError{statusCode: 400, body: "unknown field stream_options"}))
		require.True(t, shouldNonStreamFallback(errors.New("invalid character 'x'")))
		require.True(t, shouldNonStreamFallback(errors.New("unexpected end of JSON")))
		require.False(t, shouldNonStreamFallback(&httpStatusError{statusCode: 500, body: "server error"}))
	})

	t.Run("scanner read error returns wrapped error", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("read failed")
		_, err := consumeSSEStream(context.Background(), errReader{err: sentinel}, false, llm.ChatOptions{})
		require.ErrorIs(t, err, sentinel)
	})

	t.Run("asyncToolDispatch returns stored error and handles canceled context", func(t *testing.T) {
		t.Parallel()
		noop := newAsyncToolDispatch(context.Background(), nil)
		require.NoError(t, noop.onComplete(llm.ToolCall{}))

		sentinel := errors.New("dispatch boom")
		d := newAsyncToolDispatch(context.Background(), func(_ context.Context, _ llm.ToolCall) error {
			return sentinel
		})
		require.NoError(t, d.onComplete(llm.ToolCall{Name: "t1"}))
		require.ErrorIs(t, d.wait(), sentinel)
		require.ErrorIs(t, d.onComplete(llm.ToolCall{Name: "t2"}), sentinel)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		d2 := newAsyncToolDispatch(ctx, func(_ context.Context, _ llm.ToolCall) error { return nil })
		defer d2.shutdown()
		// Wait until context cancellation path is observed when queue is full.
		for range toolDispatchQueueCap + 2 {
			if err := d2.onComplete(llm.ToolCall{Name: "t"}); err != nil {
				require.ErrorIs(t, err, context.Canceled)
				break
			}
		}
	})

	t.Run("prior slot with incomplete JSON not dispatched early and empty slot skipped", func(t *testing.T) {
		t.Parallel()
		a := newToolCallStreamAssembler(func(_ llm.ToolCall) error {
			t.Fatal("should not dispatch incomplete JSON slot")
			return nil
		})
		idx0, idx1 := 0, 1
		require.NoError(t, a.ingest([]streamToolCallDelta{
			{Index: &idx0, ID: "c0", Function: streamToolCallFuncDelta{Name: "t0", Arguments: `{"a":`}},
			{Index: &idx1, ID: "c1", Function: streamToolCallFuncDelta{Name: "t1", Arguments: `{}`}},
		}))
		// Empty slot between 0 and 2 is skipped by finalize.
		idx2 := 2
		a2 := newToolCallStreamAssembler(nil)
		require.NoError(t, a2.ingest([]streamToolCallDelta{
			{Index: &idx2, ID: "c2", Function: streamToolCallFuncDelta{Name: "t2", Arguments: `{}`}},
		}))
		calls, err := a2.finalize()
		require.NoError(t, err)
		require.Len(t, calls, 1)
		require.Equal(t, "t2", calls[0].Name)
	})

	t.Run("prior slot with no argument fragments yet not dispatched early", func(t *testing.T) {
		t.Parallel()
		var dispatched []llm.ToolCall
		a := newToolCallStreamAssembler(func(tc llm.ToolCall) error {
			dispatched = append(dispatched, tc)
			return nil
		})
		idx0, idx1 := 0, 1
		require.NoError(t, a.ingest([]streamToolCallDelta{
			{Index: &idx0, ID: "a", Function: streamToolCallFuncDelta{Name: "get_weather", Arguments: ""}},
			{Index: &idx1, ID: "b", Function: streamToolCallFuncDelta{Name: "list_pods", Arguments: `{}`}},
		}))
		require.Empty(t, dispatched)

		require.NoError(t, a.ingest([]streamToolCallDelta{
			{Index: &idx0, Function: streamToolCallFuncDelta{Arguments: `{"city":"SF"}`}},
		}))
		calls, err := a.finalize()
		require.NoError(t, err)
		require.Len(t, calls, 2)
		require.JSONEq(t, `{"city":"SF"}`, string(calls[0].Arguments))
		require.Len(t, dispatched, 2)
		require.JSONEq(t, `{"city":"SF"}`, string(dispatched[0].Arguments))
	})
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
