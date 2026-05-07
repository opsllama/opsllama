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

import "io"

// readBoundedStream reads up to maxBytes from r, consuming maxBytes+1 bytes
// internally to detect truncation in a single pass (the extra byte is never
// returned to the caller). On real read errors it returns whatever partial
// content was already read alongside the error, so callers can decide whether
// to surface that output or discard it.
func readBoundedStream(r io.Reader, maxBytes int) (content string, truncated bool, err error) {
	buf := make([]byte, maxBytes+1)
	n, readErr := io.ReadFull(r, buf)
	switch {
	case readErr == nil:
		// Exactly maxBytes+1 bytes read: stream had more data.
		return string(buf[:maxBytes]), true, nil
	case readErr == io.EOF || readErr == io.ErrUnexpectedEOF:
		// Stream ended within the limit.
		return string(buf[:n]), false, nil
	default:
		// Real error: return whatever partial content was read so callers can
		// surface it rather than losing potentially useful output.
		return string(buf[:n]), false, readErr
	}
}
