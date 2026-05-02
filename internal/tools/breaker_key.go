package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
)

// EquivalentCallKey returns a stable hash representing a tool call so the
// repeated-action breaker can detect semantically equivalent calls regardless
// of key ordering or formatting differences.
//
// errClass should be a short classifier such as "blocked", "not_found",
// "error", or "" for a successful call that returned no new information.
func EquivalentCallKey(toolName string, raw json.RawMessage, scope Target, errClass string) string {
	var canonical []byte
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		// Unmarshal failed — hash raw bytes directly so distinct invalid
		// payloads produce distinct keys rather than all colliding on "null".
		canonical = raw
	} else {
		v = normalizeValue(v)
		v = normalizeScope(v, scope.Cluster, scope.Namespace)
		canonical, _ = marshalCanonical(v)
		if canonical == nil {
			canonical = raw
		}
	}
	sum := sha256.Sum256([]byte(toolName + "\x00" + string(canonical) + "\x00" + errClass))
	return hex.EncodeToString(sum[:])
}

// normalizeValue recursively sorts map keys and normalizes number/bool types.
func normalizeValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = normalizeValue(val)
		}
		return out
	case []any:
		for i, val := range t {
			t[i] = normalizeValue(val)
		}
		return t
	default:
		return v
	}
}

// normalizeScope replaces explicit cluster/namespace values with a sentinel so
// two calls that differ only in how the scope was expressed hash the same.
func normalizeScope(v any, cluster, namespace string) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := make(map[string]any, len(m))
	for k, val := range m {
		s, isStr := val.(string)
		if isStr && cluster != "" && s == cluster {
			out[k] = "__cluster__"
		} else if isStr && namespace != "" && s == namespace {
			out[k] = "__namespace__"
		} else {
			out[k] = val
		}
	}
	return out
}

// marshalCanonical produces deterministic JSON with sorted keys.
func marshalCanonical(v any) ([]byte, error) {
	if m, ok := v.(map[string]any); ok {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		type kv struct {
			k string
			v any
		}
		ordered := make([]kv, len(keys))
		for i, k := range keys {
			ordered[i] = kv{k, m[k]}
		}
		buf := []byte{'{'}
		for i, pair := range ordered {
			kb, _ := json.Marshal(pair.k)
			vb, _ := marshalCanonical(pair.v)
			buf = append(buf, kb...)
			buf = append(buf, ':')
			buf = append(buf, vb...)
			if i < len(ordered)-1 {
				buf = append(buf, ',')
			}
		}
		buf = append(buf, '}')
		return buf, nil
	}
	return json.Marshal(v)
}
