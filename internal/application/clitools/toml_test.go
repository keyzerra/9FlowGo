package clitools

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func tomlShape(v any) any {
	switch v := v.(type) {
	case *object:
		out := map[string]any{}
		for k, e := range v.vals {
			out[k] = tomlShape(e)
		}
		return out
	case []any:
		out := []any{}
		for _, e := range v {
			out = append(out, tomlShape(e))
		}
		return out
	case tomlLit:
		return nil
	}
	return v
}

// The files and their meaning come from Python's tomllib (testdata/gen_toml.py).
func TestTOMLMatchesTomllib(t *testing.T) {
	path := os.Getenv("TOML_REFERENCE")
	if path == "" {
		path = "testdata/toml.json.gz"
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text  string
		Value map[string]any
	}
	if err := json.NewDecoder(zr).Decode(&cases); err != nil {
		t.Fatal(err)
	}
	bad := 0
	for _, c := range cases {
		o, err := parseTOML([]byte(c.Text))
		if (err == nil) != (c.Value != nil) || err == nil && !reflect.DeepEqual(tomlShape(o), any(c.Value)) {
			if bad++; bad < 8 {
				t.Errorf("%q\n got %v %v\nwant %v", c.Text, tomlShape(o), err, c.Value)
			}
			continue
		}
		if err != nil {
			continue
		}
		again, err := parseTOML(encodeTOML(o))
		if err != nil || !reflect.DeepEqual(tomlShape(again), tomlShape(o)) {
			if bad++; bad < 8 {
				t.Errorf("rewriting %q gave\n%s\n%v", c.Text, encodeTOML(o), err)
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d of %d", bad, len(cases))
	}
}

// Whatever a valid config looks like, applying and resetting keep it valid
// and keep what the user has in it.
func TestTOMLToolsKeepFilesValid(t *testing.T) {
	const user = "# c\nmodel_providers = { o = { name = \"O\" } }\nagents.max_threads = 4\nproviders = { p = { base_url = \"u\" } }\nsubagents.x = 1\nmodels.y = 2\nkeep = [\n  \"a\",\n]\n"
	for tool, path := range map[string]string{"codex": ".codex/config.toml", "deepseek-tui": ".deepseek/config.toml", "jcode": ".jcode/config.toml",
		"grok-build": ".grok/config.toml", "forge": ".forge/.forge.toml", "codewhale": ".codewhale/config.toml"} {
		user := user
		if tool == "forge" { // there it is always a list
			user = strings.Replace(user, "providers = { p = { base_url = \"u\" } }", "providers = [ { id = \"p\", url = \"u\" } ]", 1)
		}
		b := newBox(t, map[string]string{path: user})
		const body = `{"baseUrl":"http://x","apiKey":"k","model":"a/b","models":["a/b"],"subagentModels":{"explore":"a/e"}}`
		check := func(step string) {
			t.Helper()
			o, err := parseTOML([]byte(b.file(path)))
			if err != nil {
				t.Fatalf("%s %s: %v\n%s", tool, step, err, b.file(path))
			}
			if tomlShape(o).(map[string]any)["keep"] == nil {
				t.Errorf("%s %s lost the user's settings:\n%s", tool, step, b.file(path))
			}
		}
		b.apply(tool, body)
		check("apply")
		b.apply(tool, body)
		check("second apply")
		b.reset(tool, "")
		check("reset")
		b.has(path, "!9flowgo")

		// A broken file: applying gives the tool one it can read.
		_ = b.s.Files.Write(filepath.Join(b.s.Env.Home, path), []byte("a = = b\n"))
		if _, err := b.s.DashboardReset(tool, ""); err == nil {
			t.Errorf("%s: resetting a broken file must say so", tool)
		}
		b.apply(tool, body)
		if _, err := parseTOML([]byte(b.file(path))); err != nil || !strings.Contains(b.file(path), "a/b") {
			t.Errorf("%s over a broken file: %v\n%s", tool, err, b.file(path))
		}
	}
}
