package clitools

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A small TOML 1.0 reader and writer. The tools edit config files line by line
// so the user's comments survive; this checks that the result is still valid,
// and rewrites the file in plain tables when the edit does not fit its style
// (inline tables, dotted keys). See tomlEdit.

// tomlLit is a number or date, kept as written.
type tomlLit string

type tomlKind int

const (
	tomlImplicit tomlKind = iota // only named inside a longer header
	tomlHeadered                 // has its own [header]
	tomlDotted                   // made by a dotted key
	tomlClosed                   // inline table or array: nothing may be added
)

type tomlParser struct {
	s      string
	i      int
	kind   map[*object]tomlKind
	tables map[*object]map[string]bool // keys that are [[arrays of tables]]
}

type tomlError string

func (e tomlError) Error() string { return "invalid TOML: " + string(e) }

func (p *tomlParser) fail(msg string) {
	panic(tomlError(fmt.Sprintf("%s at line %d", msg, 1+strings.Count(p.s[:min(p.i, len(p.s))], "\n"))))
}

func parseTOML(b []byte) (root *object, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(tomlError)
			if !ok {
				panic(r)
			}
			root, err = nil, e
		}
	}()
	p := &tomlParser{s: strings.ReplaceAll(string(b), "\r\n", "\n"), kind: map[*object]tomlKind{}, tables: map[*object]map[string]bool{}}
	if !utf8.ValidString(p.s) {
		return nil, tomlError("not UTF-8 text")
	}
	root = newObject()
	p.kind[root] = tomlHeadered
	cur := root
	for {
		p.blank(true)
		if p.i >= len(p.s) {
			return root, nil
		}
		if p.s[p.i] == '[' {
			cur = p.header(root)
		} else {
			p.pair(cur)
		}
		p.blank(false)
		if p.i < len(p.s) && p.s[p.i] != '\n' {
			p.fail("unexpected text after a value")
		}
	}
}

func (p *tomlParser) peek() byte {
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	return 0
}

func (p *tomlParser) take(lit string) bool {
	if strings.HasPrefix(p.s[p.i:], lit) {
		p.i += len(lit)
		return true
	}
	return false
}

// blank skips spaces and comments, and line ends too when lines is set.
func (p *tomlParser) blank(lines bool) {
	for p.i < len(p.s) {
		switch c := p.s[p.i]; {
		case c == ' ' || c == '\t' || c == '\n' && lines:
			p.i++
		case c == '#':
			for p.i < len(p.s) && p.s[p.i] != '\n' {
				p.control(p.s[p.i])
				p.i++
			}
		default:
			return
		}
	}
}

func (p *tomlParser) control(c byte) {
	if c < 0x20 && c != '\t' || c == 0x7f {
		p.fail("control character")
	}
}

func tomlBare(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

func (p *tomlParser) key() (parts []string) {
	for {
		p.blank0()
		switch c := p.peek(); {
		case c == '"' || c == '\'':
			if p.take(`"""`) || p.take("'''") {
				p.fail("multi-line key")
			}
			parts = append(parts, p.str())
		case tomlBare(c):
			from := p.i
			for tomlBare(p.peek()) {
				p.i++
			}
			parts = append(parts, p.s[from:p.i])
		default:
			p.fail("expected a key")
		}
		p.blank0()
		if !p.take(".") {
			return parts
		}
	}
}

func (p *tomlParser) blank0() {
	for p.peek() == ' ' || p.peek() == '\t' {
		p.i++
	}
}

func (p *tomlParser) header(root *object) *object {
	p.i++
	list := p.take("[")
	parts := p.key()
	if !p.take("]") || list && !p.take("]") {
		p.fail("unclosed table name")
	}
	o := root
	for _, k := range parts[:len(parts)-1] {
		v, ok := o.get(k)
		if !ok {
			next := newObject()
			o.set(k, next)
			o = next
			continue
		}
		if p.tables[o][k] {
			arr := v.([]any)
			o = arr[len(arr)-1].(*object)
			continue
		}
		next, ok := v.(*object)
		if !ok || p.kind[next] == tomlClosed {
			p.fail("table " + k + " cannot be extended")
		}
		o = next
	}
	last := parts[len(parts)-1]
	v, exists := o.get(last)
	if list {
		if exists && !p.tables[o][last] {
			p.fail(last + " is defined twice")
		}
		t := newObject()
		p.kind[t] = tomlHeadered
		arr, _ := v.([]any)
		o.set(last, append(arr, t))
		if p.tables[o] == nil {
			p.tables[o] = map[string]bool{}
		}
		p.tables[o][last] = true
		return t
	}
	if !exists {
		t := newObject()
		p.kind[t] = tomlHeadered
		o.set(last, t)
		return t
	}
	t, ok := v.(*object)
	if !ok || p.kind[t] != tomlImplicit {
		p.fail("table " + last + " is defined twice")
	}
	p.kind[t] = tomlHeadered
	return t
}

func (p *tomlParser) pair(o *object) {
	parts := p.key()
	if !p.take("=") {
		p.fail("expected =")
	}
	p.blank0()
	v := p.value()
	for _, k := range parts[:len(parts)-1] {
		cur, ok := o.get(k)
		if !ok {
			next := newObject()
			p.kind[next] = tomlDotted
			o.set(k, next)
			o = next
			continue
		}
		next, ok := cur.(*object)
		if !ok || p.kind[next] != tomlDotted {
			p.fail("table " + k + " cannot be extended")
		}
		o = next
	}
	last := parts[len(parts)-1]
	if _, dup := o.get(last); dup {
		p.fail(last + " is defined twice")
	}
	o.set(last, v)
}

var tomlLiteral = regexp.MustCompile(`^(?:` +
	`\d{4}-\d\d-\d\d(?:[Tt ]\d\d:\d\d:\d\d(?:\.\d+)?(?:[Zz]|[+-]\d\d:\d\d)?)?|\d\d:\d\d:\d\d(?:\.\d+)?|` +
	`0x[0-9A-Fa-f](?:_?[0-9A-Fa-f])*|0o[0-7](?:_?[0-7])*|0b[01](?:_?[01])*|[+-]?(?:inf|nan)|` +
	`[+-]?(?:0|[1-9](?:_?\d)*)(?:\.\d(?:_?\d)*)?(?:[eE][+-]?\d(?:_?\d)*)?)`)

func (p *tomlParser) value() any {
	switch c := p.peek(); {
	case c == '"' || c == '\'':
		return p.str()
	case c == '[':
		p.i++
		arr := []any{}
		for {
			p.blank(true)
			if p.take("]") {
				return arr
			}
			arr = append(arr, p.value())
			p.blank(true)
			if !p.take(",") && p.peek() != ']' {
				p.fail("expected , or ]")
			}
		}
	case c == '{':
		p.i++
		o := newObject()
		p.kind[o] = tomlDotted
		p.blank0()
		for first := true; !p.take("}"); first = false {
			if !first && !p.take(",") {
				p.fail("expected , or }")
			}
			p.pair(o)
			p.blank0()
		}
		p.close(o)
		return o
	case p.take("true"):
		return true
	case p.take("false"):
		return false
	}
	lit := tomlLiteral.FindString(p.s[p.i:])
	p.i += len(lit)
	if c := p.peek(); lit == "" || tomlBare(c) || c == '+' || c == '.' || c == ':' {
		p.fail("invalid value")
	}
	return tomlLit(lit)
}

func (p *tomlParser) close(o *object) {
	p.kind[o] = tomlClosed
	for _, v := range o.vals {
		if c, ok := v.(*object); ok {
			p.close(c)
		}
	}
}

func (p *tomlParser) str() string {
	q := p.s[p.i : p.i+1]
	multi := p.take(q + q + q)
	if multi {
		p.take("\n")
	} else {
		p.i++
	}
	var b strings.Builder
	for {
		if p.i >= len(p.s) {
			p.fail("unclosed string")
		}
		c := p.s[p.i]
		switch {
		case multi && strings.HasPrefix(p.s[p.i:], q+q+q):
			p.i += 3
			for n := 0; n < 2 && p.take(q); n++ { // quotes right before the end
				b.WriteString(q)
			}
			return b.String()
		case !multi && c == q[0]:
			p.i++
			return b.String()
		case c == '\n':
			if !multi {
				p.fail("unclosed string")
			}
			b.WriteByte(c)
			p.i++
		case c == '\\' && q == `"`:
			p.i++
			p.escape(&b, multi)
		default:
			p.control(c)
			b.WriteByte(c)
			p.i++
		}
	}
}

func (p *tomlParser) escape(b *strings.Builder, multi bool) {
	c := p.peek()
	p.i++
	if i := strings.IndexByte(`btnfr"\`, c); i >= 0 && c != 0 {
		b.WriteByte("\b\t\n\f\r\"\\"[i])
		return
	}
	if n := map[byte]int{'u': 4, 'U': 8}[c]; n > 0 && p.i+n <= len(p.s) {
		r, err := strconv.ParseUint(p.s[p.i:p.i+n], 16, 32)
		if err == nil && r <= utf8.MaxRune && utf8.ValidRune(rune(r)) {
			b.WriteRune(rune(r))
			p.i += n
			return
		}
	}
	if multi && (c == ' ' || c == '\t' || c == '\n') { // line continuation
		p.i--
		p.blank0()
		if p.peek() == '\n' {
			for c := p.peek(); c == ' ' || c == '\t' || c == '\n'; c = p.peek() {
				p.i++
			}
			return
		}
	}
	p.fail("invalid escape")
}

var tomlBareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func tomlKey(k string) string {
	if tomlBareKey.MatchString(k) {
		return k
	}
	return tomlString(k)
}

func tomlInline(v any) string {
	switch v := v.(type) {
	case string:
		return tomlString(v)
	case bool:
		return strconv.FormatBool(v)
	case []any:
		parts := make([]string, len(v))
		for i, e := range v {
			parts[i] = tomlInline(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *object:
		parts := make([]string, len(v.keys))
		for i, k := range v.keys {
			parts[i] = tomlKey(k) + " = " + tomlInline(v.vals[k])
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return fmt.Sprint(v)
}

// encodeTOML writes every table with a header of its own.
func encodeTOML(root *object) []byte {
	var b strings.Builder
	var write func(o *object, path string)
	write = func(o *object, path string) {
		type child struct {
			head string
			o    *object
		}
		var children []child
		for _, k := range o.keys {
			full := strings.TrimPrefix(path+"."+tomlKey(k), ".")
			switch v := o.vals[k].(type) {
			case *object:
				children = append(children, child{"[" + full + "]", v})
				continue
			case []any:
				all := len(v) > 0
				for _, e := range v {
					_, ok := e.(*object)
					all = all && ok
				}
				if all {
					for _, e := range v {
						children = append(children, child{"[[" + full + "]]", e.(*object)})
					}
					continue
				}
			}
			b.WriteString(tomlKey(k) + " = " + tomlInline(o.vals[k]) + "\n")
		}
		for _, c := range children {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(c.head + "\n")
			write(c.o, strings.Trim(c.head, "[]"))
		}
	}
	write(root, "")
	return []byte(b.String())
}

// tomlEdit runs a line-wise edit and makes sure valid TOML comes out. When the
// edit does not fit how the file is written, it runs on the file rewritten in
// plain tables. A file that is no TOML at all cannot be read by its tool
// either: like the original, applying starts over (the store keeps a backup).
func tomlEdit(b []byte, edit func([]byte) ([]byte, error)) ([]byte, error) {
	out, err := edit(b)
	if err != nil {
		return nil, err
	}
	if _, err := parseTOML(out); err == nil {
		return out, nil
	}
	root, err := parseTOML(b)
	if err != nil {
		root = newObject()
	}
	return edit(encodeTOML(root))
}

// tomlTool wraps a tool whose config is TOML with tomlEdit.
func tomlTool(t tool) tool {
	apply, reset := t.apply, t.reset
	t.apply = func(b []byte, p Params) ([]byte, error) {
		return tomlEdit(b, func(b []byte) ([]byte, error) { return apply(b, p) })
	}
	t.reset = func(b []byte) ([]byte, error) {
		if _, err := parseTOML(b); err != nil {
			return nil, err // nothing here is ours for certain: leave it
		}
		return tomlEdit(b, reset)
	}
	return t
}
