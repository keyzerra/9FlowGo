package clitools

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Codex keeps its config in TOML. There is no TOML package in the standard
// library, so the file is edited line-wise: the router owns the top-level
// `model` / `model_provider` keys (only while model_provider is ours) and the
// [model_providers.9flowgo] table; every other line is kept byte for byte.

var (
	tomlHeader   = regexp.MustCompile(`^\s*\[`)
	tomlOwnTable = regexp.MustCompile(`^\s*\[\s*model_providers\s*\.\s*("9flowgo"|'9flowgo'|9flowgo)\s*(\.|\])`)
	tomlTopKey   = regexp.MustCompile(`^\s*(model|model_provider)\s*=\s*(.*)$`)
	tomlKV       = regexp.MustCompile(`^\s*([A-Za-z0-9_]+)\s*=\s*(.*)$`)
)

// tomlString renders a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// tomlValue extracts a simple quoted string value (comments stripped).
func tomlValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && raw[0] == '\'' {
		if end := strings.IndexByte(raw[1:], '\''); end >= 0 {
			return raw[1 : end+1]
		}
	}
	if len(raw) >= 2 && raw[0] == '"' {
		var b strings.Builder
		for i := 1; i < len(raw); i++ {
			c := raw[i]
			if c == '"' {
				return b.String()
			}
			if c == '\\' && i+1 < len(raw) {
				i++
				switch raw[i] {
				case 'n':
					c = '\n'
				case 't':
					c = '\t'
				default:
					c = raw[i]
				}
			}
			b.WriteByte(c)
		}
		return b.String()
	}
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw)
}

type tomlDoc struct {
	lines []string
}

func parseTOMLLines(b []byte) tomlDoc {
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return tomlDoc{}
	}
	return tomlDoc{lines: strings.Split(s, "\n")}
}

// split returns top-level lines, our table's lines, and the other sections.
func (d tomlDoc) split() (top, own, rest []string) {
	section := 0 // 0 top, 1 own, 2 other
	for _, l := range d.lines {
		if tomlHeader.MatchString(l) {
			if tomlOwnTable.MatchString(l) {
				section = 1
			} else {
				section = 2
			}
		}
		switch section {
		case 0:
			top = append(top, l)
		case 1:
			own = append(own, l)
		default:
			rest = append(rest, l)
		}
	}
	return
}

func topValue(top []string, key string) string {
	for _, l := range top {
		if m := tomlTopKey.FindStringSubmatch(l); m != nil && m[1] == key {
			return tomlValue(m[2])
		}
	}
	return ""
}

func withoutTopKeys(top []string) []string {
	out := top[:0:0]
	for _, l := range top {
		if !tomlTopKey.MatchString(l) {
			out = append(out, l)
		}
	}
	return out
}

func joinTOML(parts ...[]string) []byte {
	var all []string
	for _, p := range parts {
		// Trim blank lines at the seams so repeated apply/reset is stable.
		for len(p) > 0 && strings.TrimSpace(p[len(p)-1]) == "" {
			p = p[:len(p)-1]
		}
		for len(p) > 0 && strings.TrimSpace(p[0]) == "" {
			p = p[1:]
		}
		if len(p) == 0 {
			continue
		}
		if len(all) > 0 {
			all = append(all, "")
		}
		all = append(all, p...)
	}
	if len(all) == 0 {
		return []byte{}
	}
	return []byte(strings.Join(all, "\n") + "\n")
}

var codexTool = tool{
	id: "codex", name: "OpenAI Codex CLI", binary: "codex",
	path: func(e Env) string { return filepath.Join(e.Home, ".codex", "config.toml") },
	status: func(b []byte, st *Status) error {
		top, own, _ := parseTOMLLines(b).split()
		st.Configured = topValue(top, "model_provider") == ProviderKey || len(own) > 0
		if st.Configured {
			st.Model = topValue(top, "model")
		}
		for _, l := range own {
			if m := tomlKV.FindStringSubmatch(l); m != nil && m[1] == "base_url" {
				st.BaseURL = tomlValue(m[2])
			}
			if strings.Contains(l, "Authorization") {
				if i := strings.Index(l, "Bearer "); i >= 0 {
					st.KeyHint = mask(tomlValue(`"` + l[i+7:]))
				}
			}
		}
		return nil
	},
	apply: func(b []byte, p Params) ([]byte, error) {
		ms := models(p)
		if len(ms) == 0 {
			return nil, fmt.Errorf("model is required")
		}
		top, _, rest := parseTOMLLines(b).split()
		head := []string{"model = " + tomlString(ms[0]), "model_provider = " + tomlString(ProviderKey)}
		table := []string{
			"[model_providers." + ProviderKey + "]",
			"name = " + tomlString(DisplayName),
			"base_url = " + tomlString(withV1(p.BaseURL)),
			`wire_api = "responses"`,
		}
		if p.APIKey != "" {
			// A table of its own: the dashboard reads the key back from there.
			table = append(table, "", "[model_providers."+ProviderKey+".http_headers]", "Authorization = "+tomlString("Bearer "+p.APIKey))
		}
		// A scalar under [agents] picks the subagent model; [agents.subagent]
		// is how older versions wrote it, and names a custom role by now.
		others := tomlDropTable(joinTOML(rest), "agents.subagent", true)
		others = tomlSetKey(others, "agents", "default_subagent_model", firstNonEmpty(p.SubagentModel, ms[0]))
		return joinTOML(head, withoutTopKeys(top), parseTOMLLines(others).lines, table), nil
	},
	reset: func(b []byte) ([]byte, error) {
		top, _, rest := parseTOMLLines(b).split()
		if topValue(top, "model_provider") == ProviderKey {
			top = withoutTopKeys(top)
		}
		out := tomlDropTable(joinTOML(top, rest), "agents.subagent", true)
		return tomlDelKey(out, "agents", "default_subagent_model"), nil
	},
}

// cleanCodexAuth takes the router's key out of ~/.codex/auth.json, where older
// versions put it instead of the config. The original removes any
// OPENAI_API_KEY; a key that is not the router's belongs to the user and
// stays, so Codex works with it again after a reset.
func (s *Service) cleanCodexAuth(ctx context.Context, config []byte) error {
	path := filepath.Join(s.codexDir(), "auth.json")
	o, ok := s.readObject(path)
	if !ok {
		return nil
	}
	key := o.str("OPENAI_API_KEY")
	top, own, _ := parseTOMLLines(config).split()
	table := strings.Join(own, "\n")
	oldLayout := (topValue(top, "model_provider") == ProviderKey || len(own) > 0) && !strings.Contains(table, "Bearer ")
	ours := isPlaceholder(key) || key != "" && (oldLayout || strings.Contains(table, "Bearer "+key))
	if !ours && key != "" && s.DefaultKey != nil {
		ours = key == s.DefaultKey(ctx)
	}
	if !ours {
		return nil
	}
	o.del("OPENAI_API_KEY")
	o.del("auth_mode")
	if o.len() == 0 {
		if d, err := s.dirFiles(); err == nil {
			return d.Remove(path)
		}
	}
	return s.Files.Write(path, encode(o))
}
