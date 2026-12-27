package clitools

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Configs written by the original 9Router, or by 9FlowGo before it used its
// own name, call the provider "9router". They are translated to the current
// names whenever they are read, so the rest of this package knows one name
// only. The file itself changes on the next Apply or Reset.
//
// A file that has a 9FlowGo entry already keeps its 9router one: that belongs
// to a 9Router the user runs next to this app.

const (
	legacyKey         = "9router"
	legacyName        = "9Router"
	legacyPlaceholder = "sk_9router"
)

// isPlaceholder: the key the page sends when there is none.
func isPlaceholder(key string) bool { return key == PlaceholderKey || key == legacyPlaceholder }

// load reads a file of tool id, with the current names.
func (s *Service) load(id, path string) ([]byte, bool, error) {
	b, ok, err := s.Files.Read(path)
	if err != nil || !ok {
		return b, ok, err
	}
	return modernize(id, b), true, nil
}

func modernize(id string, b []byte) []byte {
	switch id {
	case "claude":
		return modernJSON(b, func(o *object) bool {
			return !has(o, compactRestore) && renameKey(o, legacyCompactRestore, compactRestore)
		})
	case "opencode":
		return modernJSON(b, func(o *object) bool { return !has(o.child("provider", false), ProviderKey) && renameRefs(o, "") })
	case "openclaw":
		return modernJSON(b, func(o *object) bool {
			ms := o.child("models", false)
			if ms != nil && has(ms.child("providers", false), ProviderKey) {
				return false
			}
			return renameRefs(o, "")
		})
	case "crush", "pi":
		return modernJSON(b, func(o *object) bool { return !has(o.child("providers", false), ProviderKey) && renameRefs(o, "") })
	case "kilo":
		return modernJSON(b, func(o *object) bool { return !has(o, ProviderKey) && renameKey(o, legacyKey, ProviderKey) })
	case "smelt":
		return modernJSON(b, func(o *object) bool {
			if o.str("_managedBy") != legacyKey {
				return false
			}
			o.set("_managedBy", ProviderKey)
			return true
		})
	case "droid":
		if strings.Contains(string(b), `"`+droidIDPrefix) {
			return b
		}
		return []byte(strings.ReplaceAll(string(b), `"custom:`+legacyName+`-`, `"`+droidIDPrefix+`-`))
	case "copilot":
		return modernCopilot(b)
	case "codex":
		return modernTOML(b, "model_providers", "model_provider")
	case "jcode":
		return modernTOML(b, "providers", "default_provider|provider")
	case "grok-build":
		out := modernTOML(b, "model", `default|"?(?:general-purpose|explore|plan)"?`)
		if string(out) != string(b) {
			s := strings.ReplaceAll(string(out), "\n# "+legacyKey+"-prev-", "\n# "+ProviderKey+"-prev-")
			if rest, ok := strings.CutPrefix(s, "# "+legacyKey+"-prev-"); ok {
				s = "# " + ProviderKey + "-prev-" + rest
			}
			out = []byte(strings.ReplaceAll(s, `"__`+legacyKey+`_unset__"`, `"`+grokUnset+`"`))
		}
		return out
	case "forge", "codewhale":
		return []byte(strings.Replace(string(b), "config — managed by "+legacyName, "config — managed by "+DisplayName, 1))
	case "omp":
		return modernOMP(b)
	}
	return b
}

// modernJSON applies fn, and re-encodes only when it changed something.
func modernJSON(b []byte, fn func(o *object) bool) []byte {
	if !strings.Contains(string(b), legacyKey) && !strings.Contains(string(b), legacyCompactRestore) {
		return b
	}
	o, err := parseObject(b)
	if err != nil || !fn(o) {
		return b
	}
	return encode(o)
}

func has(o *object, k string) bool {
	if o == nil {
		return false
	}
	_, ok := o.get(k)
	return ok
}

// renameKey renames a key in place, keeping its position.
func renameKey(o *object, from, to string) bool {
	v, ok := o.vals[from]
	if !ok || has(o, to) {
		return false
	}
	for i, k := range o.keys {
		if k == from {
			o.keys[i] = to
		}
	}
	delete(o.vals, from)
	o.vals[to] = v
	return true
}

// renameRefs renames the provider and every reference to it: the entry under
// provider(s), "9router/model" where a model is named, and the provider name
// in fields and lists that hold one. Other text is left alone.
func renameRefs(v any, parent string) bool {
	changed := false
	ref := func(s string) (string, bool) {
		switch parent {
		case "provider", "enabled_providers", "disabled_providers":
			if s == legacyKey {
				return ProviderKey, true
			}
		case "model", "small_model", "primary", "fallbacks":
			if m, ok := strings.CutPrefix(s, legacyKey+"/"); ok {
				return ProviderKey + "/" + m, true
			}
		}
		return s, false
	}
	switch t := v.(type) {
	case *object:
		for _, k := range append([]string{}, t.keys...) {
			to := k
			if (parent == "provider" || parent == "providers") && k == legacyKey {
				to = ProviderKey
			} else if m, ok := strings.CutPrefix(k, legacyKey+"/"); ok && parent == "models" {
				to = ProviderKey + "/" + m
			}
			if to != k && renameKey(t, k, to) {
				changed, k = true, to
			}
			if s, ok := t.vals[k].(string); ok {
				outer := parent
				parent = k
				if n, ok := ref(s); ok {
					t.vals[k], changed = n, true
				}
				parent = outer
				continue
			}
			changed = renameRefs(t.vals[k], k) || changed
		}
	case []any:
		for i, e := range t {
			if s, ok := e.(string); ok {
				if n, ok := ref(s); ok {
					t[i], changed = n, true
				}
				continue
			}
			changed = renameRefs(e, "") || changed
		}
	}
	return changed
}

func modernCopilot(b []byte) []byte {
	arr, err := copilotList(b)
	if err != nil {
		return b
	}
	var old *object
	for _, e := range arr {
		if o, ok := e.(*object); ok {
			switch o.str("name") {
			case copilotEntry:
				return b
			case legacyName:
				old = o
			}
		}
	}
	if old == nil {
		return b
	}
	old.set("name", copilotEntry)
	return encode(arr)
}

// modernTOML renames [parent.9router…] tables and the keys (a regexp) whose
// value names the provider. "9router-explore" and the like are Grok's slots.
func modernTOML(b []byte, parent, keys string) []byte {
	table := func(name string) *regexp.Regexp {
		return regexp.MustCompile(`(?m)^([ \t]*\[\[?[ \t]*` + parent + `[ \t]*\.[ \t]*)["']?` + name + `(-[a-z-]+)?["']?([ \t]*[.\]])`)
	}
	if table(ProviderKey).Match(b) {
		return b
	}
	b = table(legacyKey).ReplaceAll(b, []byte("${1}"+ProviderKey+"${2}${3}"))
	return tomlValueRe(keys).ReplaceAll(b, []byte(`${1}"`+ProviderKey+`${2}"`))
}

func tomlValueRe(keys string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^([ \t]*(?:` + keys + `)[ \t]*=[ \t]*)["']` + legacyKey + `(-[a-z-]+)?["']`)
}

// modernOMP renames the `  9router:` block under the top-level providers key.
func modernOMP(b []byte) []byte {
	lines, at, inProviders := strings.SplitAfter(string(b), "\n"), -1, false
	for i, l := range lines {
		trim := strings.TrimSpace(l)
		if trim != "" && indentOf(l) == 0 {
			inProviders = strings.HasPrefix(trim, "providers:")
		}
		if !inProviders || indentOf(l) != 2 {
			continue
		}
		switch strings.TrimSpace(strings.SplitN(trim, "#", 2)[0]) {
		case ProviderKey + ":":
			return b
		case legacyKey + ":":
			at = i
		}
	}
	if at < 0 {
		return b
	}
	lines[at] = strings.Replace(lines[at], legacyKey, ProviderKey, 1)
	return []byte(strings.Join(lines, ""))
}

var (
	yamlLegacyModel  = regexp.MustCompile(`(?m)^([ \t]+[A-Za-z0-9_-]+:[ \t]*["']?)` + legacyKey + `/`)
	codexLegacyValue = tomlValueRe("model_provider")
)

// followRename updates the tool's other files that name the provider, once
// its main config (raw, as it was) has moved to the new name. They would point
// at a provider that is gone. Best effort: the main config is written already.
func (s *Service) followRename(id string, written []byte) {
	if string(modernize(id, written)) != string(written) {
		return
	}
	edit := func(path string, fn func(b []byte) []byte) {
		if b, ok, err := s.Files.Read(path); err == nil && ok {
			if out := fn(b); string(out) != string(b) {
				_ = s.Files.Write(path, out)
			}
		}
	}
	switch id {
	case "codex":
		if hasLegacyCodex(written) {
			return
		}
		ps, _ := s.CodexProfiles()
		for _, p := range ps {
			edit(filepath.Join(s.codexDir(), p.Name+".config.toml"), func(b []byte) []byte {
				return codexLegacyValue.ReplaceAll(b, []byte(`${1}"`+ProviderKey+`"`))
			})
		}
	case "pi":
		if o, err := parseObject(written); err != nil || has(o.child("providers", false), legacyKey) {
			return
		}
		edit(filepath.Join(s.Env.Home, ".pi", "agent", "settings.json"), func(b []byte) []byte {
			return modernJSON(b, func(o *object) bool {
				if o.str("defaultProvider") != legacyKey {
					return false
				}
				o.set("defaultProvider", ProviderKey)
				return true
			})
		})
	case "omp":
		if strings.Contains(string(written), "\n  "+legacyKey+":") {
			return
		}
		edit(filepath.Join(s.Env.Home, ".omp", "agent", "config.yml"), func(b []byte) []byte {
			return yamlLegacyModel.ReplaceAll(b, []byte("${1}"+ProviderKey+"/"))
		})
	}
}

var codexLegacyTable = regexp.MustCompile(`(?m)^[ \t]*\[[ \t]*model_providers[ \t]*\.[ \t]*["']?` + legacyKey + `["']?[ \t]*[.\]]`)

func hasLegacyCodex(b []byte) bool { return codexLegacyTable.Match(b) }

// codexKey is the provider name a new Codex profile must use: the old one as
// long as config.toml has no other.
func (s *Service) codexKey() string {
	b, _, _ := s.Files.Read(filepath.Join(s.codexDir(), "config.toml"))
	if hasLegacyCodex(b) && string(modernize("codex", b)) != string(b) {
		return legacyKey
	}
	return ProviderKey
}
