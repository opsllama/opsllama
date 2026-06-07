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
	"strings"
	"sync"

	ollamaapi "github.com/ollama/ollama/api"
	"golang.org/x/sync/errgroup"
)

// ToolCallHandler is invoked for each complete tool call detected during a
// streaming chat response. Chat waits for all handlers before returning.
type ToolCallHandler func(ctx context.Context, tc ollamaapi.ToolCall) error

// ChatOptions configures optional behaviour for ChatWithOptions.
type ChatOptions struct {
	// OnToolCall, when set, is called as soon as each tool call is fully
	// decoded from the stream. Handlers run concurrently; Chat blocks until
	// every dispatched handler returns.
	OnToolCall ToolCallHandler
}

type asyncToolDispatch struct {
	ctx     context.Context
	cancel  context.CancelFunc
	g       *errgroup.Group
	handler ToolCallHandler
	mu      sync.Mutex
	err     error
}

func newAsyncToolDispatch(parent context.Context, handler ToolCallHandler) *asyncToolDispatch {
	ctx, cancel := context.WithCancel(parent)
	g, gctx := errgroup.WithContext(ctx)
	return &asyncToolDispatch{
		ctx:     gctx,
		cancel:  cancel,
		g:       g,
		handler: handler,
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

	d.g.Go(func() error {
		err := d.handler(d.ctx, tc)
		if err != nil {
			d.mu.Lock()
			if d.err == nil {
				d.err = err
				d.cancel()
			}
			d.mu.Unlock()
		}
		return err
	})
	return nil
}

func (d *asyncToolDispatch) wait() error {
	err := d.g.Wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.err = err
	}
	return err
}

func (d *asyncToolDispatch) abort() {
	d.cancel()
}

func shouldNonStreamFallback(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unexpected end of json") ||
		strings.Contains(msg, "invalid character") ||
		strings.Contains(msg, "not valid json") ||
		strings.Contains(msg, "eof") ||
		strings.Contains(msg, "stream")
}
