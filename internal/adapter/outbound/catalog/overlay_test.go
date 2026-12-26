package catalog

import (
	"encoding/json"
	"testing"
)

func TestOverlayAppliesToKnownProvidersOnly(t *testing.T) {
	var all map[string]overlayEntry
	if err := json.Unmarshal(overlayJSON, &all); err != nil {
		t.Fatal(err)
	}
	reg, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	seen, owner := map[string]bool{}, map[string]string{}
	for _, p := range reg.List() {
		seen[p.ID] = true
		for _, name := range p.Lookups() {
			if o := owner[name]; o != "" && o != p.ID && name != "mmf" && name != "tr" { // 9router repeats these two itself
				t.Errorf("%q names both %s and %s", name, o, p.ID)
			}
			owner[name] = p.ID
		}
		ids := map[string]bool{}
		for _, m := range p.Models {
			if ids[m.Kind+"/"+m.ID] {
				t.Errorf("%s lists %s twice", p.ID, m.ID)
			}
			ids[m.Kind+"/"+m.ID] = true
		}
	}
	if p, _ := reg.Lookup("mmf"); p.ID != "mimo-free" {
		t.Errorf("mmf is %s", p.ID)
	}
	if p, _ := reg.Lookup("tr"); p.ID != "tokenrouter" {
		t.Errorf("tr is %s", p.ID)
	}
	for id := range all {
		if !seen[id] {
			t.Errorf("registry_overlay.json names unknown provider %q", id)
		}
	}
	if owner["ollama"] != "ollama" || owner["ollama-cloud"] != "ollama" || owner["ollama-local"] != "ollama-local" {
		t.Errorf("ollama ids: %q %q %q", owner["ollama"], owner["ollama-cloud"], owner["ollama-local"])
	}
}

func TestSystemOneKeepsUpstreamIDs(t *testing.T) {
	reg, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	p, _ := reg.Lookup("cloudflare-ai")
	if m, _ := p.Model("@cf/cloudflare/clairic"); m.Upstream != "clairic" || m.PayloadShape != "fields" {
		t.Errorf("clairic: %+v", m)
	}
	for _, id := range []string{"ollama-local", "openrouter", "opencode-go", "opencode", "opencode-zen", "ollama", "nace", "v1m"} {
		if p, ok := reg.Lookup(id); !ok || p.SystemOneURL == "" {
			t.Errorf("%s has no System One endpoint", id)
		}
	}
}
