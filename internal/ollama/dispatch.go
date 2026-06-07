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
	"strings"
	"sync"

	ollamaapi "github.com/ollama/ollama/api"
)

const toolDispatchQueueSize = 64

// ToolCallHandler is invoked for each complete tool call detected during a
// streaming chat response. Chat waits for all handlers before returning.
type ToolCallHandler func(ctx context.Context, tc ollamaapi.ToolCall) error

// StreamChunkHook is invoked before each substantive streaming chunk (content,
// tool calls, or non-terminal frames). Empty terminal done markers are skipped.
type StreamChunkHook func() error

// ChatOptions configures optional behaviour for ChatWithOptions.
type ChatOptions struct {
	// OnToolCall, when set, is called as soon as each tool call is fully
	// decoded from the stream. Handlers run serially to match the agent loop's
	// sequential tool-state contract; Chat blocks until every handler returns.
	OnToolCall ToolCallHandler
	// OnStreamChunk, when set, is called before each stream chunk is ingested.
	OnStreamChunk StreamChunkHook
}

type asyncToolDispatch struct {
	ctx       context.Context
	cancel    context.CancelFunc
	handler   ToolCallHandler
	jobs      chan ollamaapi.ToolCall
	done      chan struct{}
	closeOnce sync.Once
	mu        sync.Mutex
	err       error
}

func newAsyncToolDispatch(parent context.Context, handler ToolCallHandler) *asyncToolDispatch {
	return newAsyncToolDispatchSized(parent, handler, toolDispatchQueueSize)
}

func newAsyncToolDispatchSized(parent context.Context, handler ToolCallHandler, queueSize int) *asyncToolDispatch {
	if handler == nil {
		return &asyncToolDispatch{handler: nil}
	}
	ctx, cancel := context.WithCancel(parent)
	d := &asyncToolDispatch{
		ctx:     ctx,
		cancel:  cancel,
		handler: handler,
		jobs:    make(chan ollamaapi.ToolCall, queueSize),
		done:    make(chan struct{}),
	}
	go d.worker()
	return d
}

func (d *asyncToolDispatch) worker() {
	defer close(d.done)
	for tc := range d.jobs {
		d.mu.Lock()
		stopped := d.err != nil
		d.mu.Unlock()
		if stopped || d.ctx.Err() != nil {
			continue
		}
		if err := d.handler(d.ctx, tc); err != nil {
			d.mu.Lock()
			if d.err == nil {
				d.err = err
			}
			d.cancel()
			d.mu.Unlock()
		}
	}
}

func (d *asyncToolDispatch) onComplete(tc ollamaapi.ToolCall) error {
	if d.handler == nil {
		return nil
	}
	d.mu.Lock()
	if d.err != nil {
		err := d.err
		d.mu.Unlock()
		return err
	}
	d.mu.Unlock()

	select {
	case d.jobs <- tc:
		return nil
	case <-d.ctx.Done():
		d.mu.Lock()
		err := d.err
		if err == nil {
			err = d.ctx.Err()
		}
		d.mu.Unlock()
		return err
	}
}

func (d *asyncToolDispatch) wait() error {
	if d.handler == nil || d.jobs == nil {
		return nil
	}
	d.closeOnce.Do(func() { close(d.jobs) })
	<-d.done
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.err
}

func (d *asyncToolDispatch) shutdown() error {
	if d.handler == nil {
		return nil
	}
	d.abort()
	return d.wait()
}

func (d *asyncToolDispatch) abort() {
	if d.cancel != nil {
		d.cancel()
	}
}

func shouldNonStreamFallback(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unexpected end of json") ||
		strings.Contains(msg, "invalid character") ||
		strings.Contains(msg, "not valid json") ||
		strings.Contains(msg, "eof")
}
