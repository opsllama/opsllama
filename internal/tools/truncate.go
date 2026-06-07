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

package tools

import (
	"encoding/json"
	"fmt"

	"github.com/devops-thiago/opsllama/internal/sanitize"
)

// TruncateForModel marshals data to JSON and caps it at maxBytes.
// Returns (rawJSON, truncated). When truncated is true the caller's
// Summary must say what was elided.
//
// The output is always valid JSON:
//   - JSON arrays: trailing items are dropped until the result fits.
//   - JSON strings: the string content is trimmed at a UTF-8 boundary.
//   - Other types: a short human-readable note string is returned; if even
//     the note exceeds maxBytes, JSON null is returned instead.
//
// maxBytes must be >= 4 (the length of "null") to guarantee the contract.
// Values 0 < maxBytes < 4 are clamped to 4 internally.
// Values <= 0 are treated as unlimited (no truncation applied).
//
// Callers that already hold serialized JSON should prefer TruncateRawForModel.
func TruncateForModel(data any, maxBytes int) (json.RawMessage, bool) {
	b, err := json.Marshal(data)
	if err != nil {
		return json.RawMessage(`null`), true // data unrepresentable; treat as truncated
	}
	return TruncateRawForModel(b, maxBytes)
}

// TruncateMarshaled caps output at maxBytes. When raw and marshalErr come from
// json.Marshal(v), the pre-serialized path is used on success; on marshal
// failure it falls back to TruncateForModel(v, maxBytes).
func TruncateMarshaled(v any, raw []byte, marshalErr error, maxBytes int) (json.RawMessage, bool) {
	if marshalErr != nil {
		return TruncateForModel(v, maxBytes)
	}
	return TruncateRawForModel(raw, maxBytes)
}

// TruncateRawForModel caps pre-serialized JSON at maxBytes without an initial
// marshal step. Behavior matches TruncateForModel for the same logical value.
// raw is typically the []byte returned by json.Marshal. Empty input is
// normalized to JSON null so Envelope.Data is always valid JSON.
func TruncateRawForModel(raw []byte, maxBytes int) (json.RawMessage, bool) {
	if maxBytes > 0 && maxBytes < 4 {
		maxBytes = 4 // minimum to fit "null"
	}
	if len(raw) == 0 {
		return json.RawMessage(`null`), false
	}
	if maxBytes <= 0 || len(raw) <= maxBytes {
		return json.RawMessage(raw), false
	}
	b := raw

	if len(b) > 0 && b[0] == '[' {
		if trimmed, ok := truncateJSONArray(b, maxBytes); ok {
			return trimmed, true
		}
	}

	if len(b) > 0 && b[0] == '"' {
		if trimmed, ok := truncateJSONString(b, maxBytes); ok {
			return trimmed, true
		}
	}

	return truncationNote(len(b), maxBytes), true
}

// truncateJSONArray drops trailing array items until the encoded form fits
// within maxBytes. Uses binary search to reach a fitting length in O(log n)
// join operations rather than O(n²). Returns (json, true) on success or
// (nil, false) if even the empty array can't fit.
func truncateJSONArray(b []byte, maxBytes int) (json.RawMessage, bool) {
	var items []json.RawMessage
	if json.Unmarshal(b, &items) != nil {
		return nil, false
	}

	// Binary-search for the largest prefix that fits: lo is always the last
	// known-good count, hi+1 is always the first known-bad count.
	lo, hi := 0, len(items)
	for lo < hi {
		mid := (lo + hi + 1) / 2 // ceiling to avoid infinite loop when lo+1 == hi
		candidate := joinJSONArray(items[:mid])
		if len(candidate) <= maxBytes {
			lo = mid
		} else {
			hi = mid - 1
		}
	}

	candidate := joinJSONArray(items[:lo])
	if len(candidate) <= maxBytes {
		return json.RawMessage(candidate), true
	}
	return nil, false
}

// joinJSONArray concatenates pre-serialized elements into a JSON array.
// An empty or nil slice yields [] (a JSON empty array), not null.
// For non-empty slices, output matches json.Marshal([]json.RawMessage(items)).
func joinJSONArray(items []json.RawMessage) []byte {
	if len(items) == 0 {
		return []byte("[]")
	}
	size := 2
	for i, item := range items {
		if i > 0 {
			size++
		}
		size += len(item)
	}
	buf := make([]byte, 0, size)
	buf = append(buf, '[')
	for i, item := range items {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = append(buf, item...)
	}
	buf = append(buf, ']')
	return buf
}

// truncateJSONString trims the inner string content of a JSON-encoded string
// at a UTF-8 boundary, appending an ellipsis, until the encoded form fits.
// If no ellipsis-prefixed form fits, falls back to an empty string "".
// Returns (json, true) on success or (nil, false) if even "" doesn't fit.
func truncateJSONString(b []byte, maxBytes int) (json.RawMessage, bool) {
	var s string
	if json.Unmarshal(b, &s) != nil {
		return nil, false
	}
	raw := []byte(s)
	n := initialStringTrimLen(len(raw), maxBytes)
	if n < 0 {
		return nil, false
	}
	n = stepBackToUTF8Boundary(raw, n)

	for n >= 0 {
		trimmed, mErr := json.Marshal(string(raw[:n]) + "…")
		if mErr == nil && len(trimmed) <= maxBytes {
			return json.RawMessage(trimmed), true
		}
		if n == 0 {
			break
		}
		n = n * 9 / 10 // reduce by ~10% on each retry
		n = stepBackToUTF8Boundary(raw, n)
	}
	// Ellipsis won't fit at any length; try an empty string as last resort.
	if empty, mErr := json.Marshal(""); mErr == nil && len(empty) <= maxBytes {
		return json.RawMessage(empty), true
	}
	return nil, false
}

// initialStringTrimLen picks a starting index inside `raw` that's small enough
// to plausibly fit `maxBytes` once JSON-encoded with quotes and an ellipsis.
// Returns -1 if no valid index exists.
func initialStringTrimLen(rawLen, maxBytes int) int {
	n := maxBytes - 20 // headroom for JSON quotes, ellipsis, and escape overhead
	if n < 0 {
		n = 0
	}
	if n >= rawLen {
		n = rawLen - 1 // ensure raw[n] is a valid index
	}
	return n
}

// stepBackToUTF8Boundary walks `n` backward until raw[n] is the start of a
// UTF-8 code point (or n is 0).
func stepBackToUTF8Boundary(raw []byte, n int) int {
	for n > 0 && raw[n]&0xC0 == 0x80 {
		n--
	}
	return n
}

// truncationNote returns a JSON string explaining truncation. Falls back to
// `null` when even the note doesn't fit within maxBytes.
func truncationNote(origSize, maxBytes int) json.RawMessage {
	note := fmt.Sprintf("(response exceeds limit: %d bytes, limit %d)", origSize, maxBytes)
	encoded, _ := json.Marshal(note)
	if len(encoded) > maxBytes {
		return json.RawMessage(`null`)
	}
	return json.RawMessage(encoded)
}

// ScrubRedact removes secrets and tokens from log text.
func ScrubRedact(text string) string {
	return sanitize.ScrubRedact(text)
}
