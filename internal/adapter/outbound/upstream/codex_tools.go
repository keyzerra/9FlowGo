package upstream

import "regexp"

// Port of 9router open-sse/utils/codexToolSchema.js. Codex's schema validator
// answers 400 on Unicode property escapes and lookaround in `pattern`, and on
// `uniqueItems`; every account fails alike, so only those are removed.

var unicodePropertyEscape = regexp.MustCompile(`(^|[^\\])(\\\\)*\\[pP]\{`)

func hasUnicodePropertyEscape(v any) bool {
	s, ok := v.(string)
	return ok && unicodePropertyEscape.MatchString(s)
}

func hasLookaround(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	inClass := false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case inClass:
			inClass = c != ']'
		case c == '[':
			inClass = true
		case c == '(' && i+2 < len(s) && s[i+1] == '?':
			j := i + 2
			if s[j] == '<' {
				j++
			}
			if j < len(s) && (s[j] == '=' || s[j] == '!') {
				return true
			}
		}
	}
	return false
}

// StripCodexUnsupportedPatterns returns the schema without the constraints
// Codex rejects. `properties`, `$defs` and `definitions` are maps of names,
// not keywords; `default` and `enum` are literal data. The input is not
// modified.
func StripCodexUnsupportedPatterns(node any) any {
	switch n := node.(type) {
	case []any:
		out := make([]any, len(n))
		for i, v := range n {
			out[i] = StripCodexUnsupportedPatterns(v)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(n))
		for k, v := range n {
			switch k {
			case "uniqueItems":
				continue
			case "pattern":
				if hasUnicodePropertyEscape(v) || hasLookaround(v) {
					continue
				}
			case "default", "enum":
				out[k] = v
				continue
			case "properties", "$defs", "definitions":
				if m, ok := v.(map[string]any); ok {
					mapped := make(map[string]any, len(m))
					for name, schema := range m {
						mapped[name] = StripCodexUnsupportedPatterns(schema)
					}
					out[k] = mapped
					continue
				}
			}
			out[k] = StripCodexUnsupportedPatterns(v)
		}
		return out
	}
	return node
}
