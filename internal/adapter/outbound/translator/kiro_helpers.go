package translator

import (
	"crypto/rand"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
)

// Helpers the Kiro translators share with the Kiro executor.

// firstSet is JS `a ?? b ?? c`: the first value that is not nil.
func firstSet(vs ...any) any { return firstPresent(vs...) }

// deepCopyAny is structuredClone for JSON-shaped values.
func deepCopyAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = deepCopyAny(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = deepCopyAny(val)
		}
		return out
	}
	return v
}

// shallowCopyAny copies one level, as the JS spread does.
func shallowCopyAny(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// utf16Units and utf16String let Go count and cut strings the way JS does.
func utf16Units(s string) []uint16  { return utf16.Encode([]rune(s)) }
func utf16String(u []uint16) string { return string(utf16.Decode(u)) }

// parseDataURI splits "data:<mime>;base64,<payload>" (translator/concerns/image.js).
func parseDataURI(url string) (mime, data string, ok bool) {
	rest, found := strings.CutPrefix(url, "data:")
	if !found {
		return "", "", false
	}
	mime, data, ok = strings.Cut(rest, ";base64,")
	if !ok || mime == "" || data == "" || strings.Contains(mime, ";") {
		return "", "", false
	}
	return mime, data, true
}

// kiroUUID is crypto.randomUUID for generated tool-call ids.
func kiroUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("call_%d", time.Now().UnixNano())
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
