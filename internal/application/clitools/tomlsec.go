package clitools

import (
	"regexp"
	"strings"
)

// Generic line-wise TOML editing for tools that own whole tables (Forge,
// CodeWhale, DeepSeek TUI, jcode, Grok Build). Lines outside the edited
// table or key are kept byte for byte.

var tomlHeaderName = regexp.MustCompile(`^\s*\[\s*([^\[\]]+?)\s*\]\s*(#.*)?$`)

// normSection turns `model_providers."9router"` into `model_providers.9router`.
func normSection(raw string) string {
	parts := strings.Split(raw, ".")
	for i, p := range parts {
		parts[i] = strings.Trim(strings.TrimSpace(p), `"'`)
	}
	return strings.Join(parts, ".")
}

type tomlBlock struct {
	name  string // "" for the top level
	lines []string
}

func tomlBlocks(b []byte) []tomlBlock {
	d := parseTOMLLines(b)
	blocks := []tomlBlock{{}}
	for _, l := range d.lines {
		if m := tomlHeaderName.FindStringSubmatch(l); m != nil && !strings.HasPrefix(strings.TrimSpace(l), "[[") {
			blocks = append(blocks, tomlBlock{name: normSection(m[1])})
		}
		blocks[len(blocks)-1].lines = append(blocks[len(blocks)-1].lines, l)
	}
	return blocks
}

func joinBlocks(bs []tomlBlock) []byte {
	parts := make([][]string, 0, len(bs))
	for _, b := range bs {
		parts = append(parts, b.lines)
	}
	return joinTOML(parts...)
}

// tomlTable returns the simple key = value pairs of a table ("" = top level).
func tomlTable(b []byte, name string) (map[string]string, bool) {
	for _, bl := range tomlBlocks(b) {
		if bl.name != name || (name == "" && len(bl.lines) == 0) {
			continue
		}
		kv := map[string]string{}
		for _, l := range bl.lines {
			if m := tomlKV.FindStringSubmatch(l); m != nil {
				kv[m[1]] = tomlValue(m[2])
			}
		}
		return kv, true
	}
	return nil, false
}

// tomlPutTable replaces (or appends) the table `name` with the given lines.
// pairs are written as key = "value" in order; nil-valued keys are skipped.
func tomlPutTable(b []byte, name string, pairs [][2]string, extra ...string) []byte {
	lines := []string{"[" + name + "]"}
	for _, p := range pairs {
		lines = append(lines, p[0]+" = "+tomlString(p[1]))
	}
	lines = append(lines, extra...)
	bs := tomlBlocks(b)
	for i, bl := range bs {
		if bl.name == name && i > 0 {
			bs[i].lines = lines
			return joinBlocks(bs)
		}
	}
	return joinBlocks(append(bs, tomlBlock{name: name, lines: lines}))
}

// tomlDropTable removes the table `name` (and its sub-tables when deep).
func tomlDropTable(b []byte, name string, deep bool) []byte {
	var out []tomlBlock
	for i, bl := range tomlBlocks(b) {
		if i > 0 && (bl.name == name || (deep && strings.HasPrefix(bl.name, name+"."))) {
			continue
		}
		out = append(out, bl)
	}
	return joinBlocks(out)
}

// tomlSetKey sets key = "value" inside table `name` ("" = top level),
// creating the table when missing.
func tomlSetKey(b []byte, name, key, value string) []byte {
	line := key + " = " + tomlString(value)
	bs := tomlBlocks(b)
	for i, bl := range bs {
		if bl.name != name {
			continue
		}
		for j, l := range bl.lines {
			if m := tomlKV.FindStringSubmatch(l); m != nil && m[1] == key {
				bs[i].lines[j] = line
				return joinBlocks(bs)
			}
		}
		if name == "" {
			bs[i].lines = append([]string{line}, bl.lines...)
		} else {
			bs[i].lines = append([]string{bl.lines[0], line}, bl.lines[1:]...)
		}
		return joinBlocks(bs)
	}
	return joinBlocks(append(bs, tomlBlock{name: name, lines: []string{"[" + name + "]", line}}))
}

// tomlDelKey removes key from table `name`; an emptied table is dropped.
func tomlDelKey(b []byte, name, key string) []byte {
	bs := tomlBlocks(b)
	var out []tomlBlock
	for i, bl := range bs {
		if bl.name == name {
			var kept []string
			for _, l := range bl.lines {
				if m := tomlKV.FindStringSubmatch(l); m != nil && m[1] == key {
					continue
				}
				kept = append(kept, l)
			}
			bl.lines = kept
			if i > 0 && strings.TrimSpace(strings.Join(kept[1:], "")) == "" {
				continue
			}
		}
		out = append(out, bl)
	}
	return joinBlocks(out)
}

// tomlComment returns the value of a `# key = "value"` marker comment.
func tomlComment(b []byte, key string) (string, bool) {
	re := regexp.MustCompile(`(?m)^# ` + regexp.QuoteMeta(key) + ` = (".*")\s*$`)
	if m := re.FindSubmatch(b); m != nil {
		return tomlValue(string(m[1])), true
	}
	return "", false
}

func tomlDropComment(b []byte, key string) []byte {
	re := regexp.MustCompile(`(?m)^# ` + regexp.QuoteMeta(key) + ` = .*\n?`)
	return re.ReplaceAll(b, nil)
}

func tomlAddComment(b []byte, key, value string) []byte {
	return append([]byte("# "+key+" = "+tomlString(value)+"\n"), b...)
}
