package upstream

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// JSON-shape helpers shared by the thinking-signature replay port. These were
// lost in a mid-file edit that truncated the source; definitions are the
// standard type coercions used throughout claude_thinking.go / thought_signature.go.

func tsString(v any) string {
	if v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return s
	case json.Number:
		return s.String()
	case float64:
		if s == float64(int64(s)) {
			return strconv.FormatInt(int64(s), 10)
		}
		return strconv.FormatFloat(s, 'f', -1, 64)
	default:
		return fmt.Sprintf("%v", v)
	}
}

func tsBool(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return b == "true" || b == "1"
	case float64:
		return b != 0
	case json.Number:
		return b.String() != "0" && b.String() != ""
	}
	return false
}

func tsIntOK(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if n == float64(int(n)) {
			return int(n), true
		}
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
	}
	return 0, false
}

func tsMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	m, _ := v.(map[string]any)
	return m
}

func tsSlice(v any) []any {
	if v == nil {
		return nil
	}
	s, _ := v.([]any)
	return s
}

func tsNumberGreater(v any, n int) bool {
	switch i := v.(type) {
	case int:
		return i > n
	case int64:
		return i > int64(n)
	case float64:
		return i > float64(n)
	case json.Number:
		if f, err := i.Float64(); err == nil {
			return f > float64(n)
		}
	}
	return false
}

func tsCopy(v any) map[string]any {
	if v == nil {
		return nil
	}
	if m, ok := v.(map[string]any); ok {
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[k] = deepCopyV(val)
		}
		return out
	}
	return nil
}

func deepCopyV(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = deepCopyV(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = deepCopyV(val)
		}
		return out
	default:
		return v
	}
}
