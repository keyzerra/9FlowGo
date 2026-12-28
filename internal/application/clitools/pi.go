package clitools

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
)

// Pi: ~/.pi/agent/models.json, or ~/.pi/models.json when only that one exists
// (9router pi-settings/route.js, shared/utils/piModels.js).

func piRootPath(e Env) string { return filepath.Join(e.Home, ".pi", "models.json") }

var piTool = tool{
	id: "pi", name: "Pi", binary: "pi",
	path: func(e Env) string { return filepath.Join(e.Home, ".pi", "agent", "models.json") },
	status: jsonStatus(func(o *object, st *Status) {
		st.Configured = anyProviderOn(o, "baseUrl", "20128")
		pr := o.child("providers", false)
		if pr == nil {
			return
		}
		if r := pr.child(ProviderKey, false); r != nil {
			st.BaseURL, st.KeyHint = r.str("baseUrl"), mask(r.str("apiKey"))
			st.Configured = st.Configured || st.BaseURL != ""
			arr, _ := r.vals["models"].([]any)
			for _, e := range arr {
				if m, ok := e.(*object); ok {
					st.Models = append(st.Models, m.str("id"))
				}
			}
		}
	}),
	apply: jsonApply(func(o *object, p Params) error {
		r := o.child("providers", true).child(ProviderKey, true)
		prev := map[string]*object{}
		arr, _ := r.vals["models"].([]any)
		for _, e := range arr {
			switch m := e.(type) {
			case *object:
				prev[m.str("id")] = m
			case string:
				prev[m] = piID(m)
			}
		}
		entries := p.PiModels
		if len(entries) == 0 {
			ids := models(p)
			if len(ids) == 0 {
				ids = []string{"provider/model-id"}
			}
			for _, id := range ids {
				entries = append(entries, piID(id))
			}
		}
		var list []any
		for _, m := range entries {
			if m.str("id") == "" {
				m.set("id", "provider/model-id")
			}
			list = append(list, piEntry(prev[m.str("id")], m))
		}
		r.set("baseUrl", withV1(p.BaseURL))
		if !p.KeyDefaulted || r.str("apiKey") == "" {
			r.set("apiKey", p.APIKey)
		}
		if r.str("api") == "" {
			r.set("api", "openai-completions")
		}
		r.set("models", list)
		return nil
	}),
	reset: jsonEdit(func(o *object) error {
		if pr := o.child("providers", false); pr != nil {
			if _, ours := pr.get(ProviderKey); ours {
				pr.del(ProviderKey)
				delEmpty(o, "providers")
			}
		}
		return nil
	}),
}

func piID(id string) *object {
	o := newObject()
	o.set("id", id)
	return o
}

// piLimit keeps a token limit in range, else the default.
func piLimit(v any, def, most int64) any {
	if n, ok := v.(json.Number); ok {
		if f, err := n.Float64(); err == nil && f > 0 && f <= float64(most) {
			return n
		}
	}
	return def
}

var piLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// piEntry merges the page's entry over the stored one. Values Pi's schema
// rejects are dropped: one bad entry makes Pi ignore the whole file.
func piEntry(old, m *object) *object {
	e := newObject()
	if old != nil {
		for _, k := range old.keys {
			e.set(k, old.vals[k])
		}
	}
	oldName := e.str("name")
	for _, k := range m.keys {
		e.set(k, m.vals[k])
	}
	id := e.str("id")
	// The page always sends name = id; a name set by hand stays.
	if name := m.str("name"); name == "" || name == id {
		e.set("name", firstNonEmpty(oldName, id))
	}
	e.set("contextWindow", piLimit(e.vals["contextWindow"], 200000, 2000000))
	e.set("maxTokens", piLimit(e.vals["maxTokens"], 64000, 200000))

	input, reasoning, levels := e.vals["input"], e.vals["reasoning"], e.vals["thinkingLevelMap"]
	e.del("input")
	e.del("reasoning")
	e.del("thinkingLevelMap")
	kinds := []any{}
	list, _ := input.([]any)
	for _, v := range list {
		if (v == "text" || v == "image") && !slices.Contains(kinds, v) {
			kinds = append(kinds, v)
		}
	}
	if len(kinds) > 0 {
		e.set("input", kinds)
	}
	if b, ok := reasoning.(bool); ok {
		e.set("reasoning", b)
	}
	if from, ok := levels.(*object); ok {
		to := newObject()
		for _, l := range piLevels {
			if v, ok := from.get(l); ok {
				if _, text := v.(string); text || v == nil {
					to.set(l, v)
				}
			}
		}
		if to.len() > 0 {
			e.set("thinkingLevelMap", to)
		}
	}
	return e
}

// path is where a tool's config lives on this machine.
func (s *Service) path(t tool) string {
	p := t.path(s.Env)
	if t.id == "opencode" || t.id == "kilo" {
		return s.jsoncOr(p)
	}
	if t.id == "pi" {
		if _, ok, _ := s.Files.Read(p); !ok {
			if _, ok, _ := s.Files.Read(piRootPath(s.Env)); ok {
				return piRootPath(s.Env)
			}
		}
	}
	return p
}

// readObject parses a JSON config; ok is false when missing or unreadable.
func (s *Service) readObject(path string) (*object, bool) {
	b, ok, err := s.Files.Read(path)
	if err != nil || !ok || strings.TrimSpace(string(b)) == "" {
		return nil, false
	}
	o, err := parseObject(b)
	return o, err == nil
}

func (s *Service) dirExists(dir string) bool {
	d, err := s.dirFiles()
	if err != nil {
		return false
	}
	_, dirs, err := d.List(filepath.Dir(dir))
	return err == nil && dirs[filepath.Base(dir)]
}
