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

// readBoundedStream reads up to maxBytes from r.
// It returns the content as a string and truncated=true when the stream contained more data.
func readBoundedStream(r io.Reader, maxBytes int) (content string, truncated bool, err error) {
	buf := make([]byte, maxBytes+1)
	n, readErr := io.ReadFull(r, buf)
	if readErr != nil && readErr != io.ErrUnexpectedEOF && readErr != io.EOF {
		return "", false, readErr
	}
	if n > maxBytes {
		return string(buf[:maxBytes]), true, nil
	}
	return string(buf[:n]), false, nil
}
