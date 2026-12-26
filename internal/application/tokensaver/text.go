package tokensaver

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The original measures and trims JavaScript strings. These helpers do the
// same, so accented or CJK text meets the same limits.

// jsLen is the length in UTF-16 units.
func jsLen(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}

// jsHead returns at most n UTF-16 units of s, never half a character.
func jsHead(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for i, r := range s {
		if n--; r > 0xffff {
			n--
		}
		if n < 0 {
			return s[:i]
		}
	}
	return s
}

// jsSpaceClass is JavaScript's \s, for use inside a character class.
const jsSpaceClass = `\s\v\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

func jsSpace(r rune) bool {
	if r < utf8.RuneSelf {
		return r == ' ' || r >= '\t' && r <= '\r'
	}
	return r != 0x85 && unicode.IsSpace(r) || r == 0xfeff
}

func jsTrim(s string) string      { return strings.TrimFunc(s, jsSpace) }
func jsTrimRight(s string) string { return strings.TrimRightFunc(s, jsSpace) }

// lineBreaks lets (?m)^ and $ also match around the other line terminators
// JavaScript knows (\r, U+2028, U+2029).
var lineBreaks = strings.NewReplacer("\r", "\n", "\u2028", "\n", "\u2029", "\n")

// marshal writes JSON like JSON.stringify: no HTML escaping.
func marshal(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return nil
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}
