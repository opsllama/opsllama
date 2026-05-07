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

package k8s

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestReadBoundedStream(t *testing.T) {
	tests := []struct {
		name          string
		input         string
		maxBytes      int
		wantContent   string
		wantTruncated bool
		wantErr       bool
	}{
		{
			name:          "empty stream",
			input:         "",
			maxBytes:      100,
			wantContent:   "",
			wantTruncated: false,
		},
		{
			name:          "stream shorter than maxBytes",
			input:         "hello",
			maxBytes:      100,
			wantContent:   "hello",
			wantTruncated: false,
		},
		{
			name:          "stream exactly maxBytes",
			input:         "hello",
			maxBytes:      5,
			wantContent:   "hello",
			wantTruncated: false,
		},
		{
			name:          "stream longer than maxBytes",
			input:         "hello world",
			maxBytes:      5,
			wantContent:   "hello",
			wantTruncated: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := strings.NewReader(tc.input)
			content, truncated, err := readBoundedStream(r, tc.maxBytes)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
			if content != tc.wantContent {
				t.Errorf("content = %q, want %q", content, tc.wantContent)
			}
			if truncated != tc.wantTruncated {
				t.Errorf("truncated = %v, want %v", truncated, tc.wantTruncated)
			}
		})
	}
}

func TestReadBoundedStream_ContextError(t *testing.T) {
	r := &errReader{err: context.Canceled}
	_, _, err := readBoundedStream(r, 100)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

// errReader is a reader that immediately returns an error.
type errReader struct{ err error }

func (e *errReader) Read(_ []byte) (int, error) { return 0, e.err }
