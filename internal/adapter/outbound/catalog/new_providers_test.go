package catalog

import (
	"path/filepath"
	"testing"
)

func TestAdaptionProvider(t *testing.T) {
	cat, err := WithOAuthFile(filepath.Join(t.TempDir(), "none.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, ok := cat.Lookup("adaption")
	if !ok || p.BaseURL != "https://api.prod.adaptionlabs.ai/api/v1/chat/completions" || len(p.Models) != 9 || !LiveCatalogs[p.ID] {
		t.Fatalf("%v %+v", ok, p)
	}
}

func TestSystemDuoProvider(t *testing.T) {
	cat, err := WithOAuthFile(filepath.Join(t.TempDir(), "none.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, ok := cat.Lookup("system-duo")
	if !ok || p.ID != "system-duo" || p.SystemOneURL != "https://app.vllm-sr.ai/v1/systemone" || len(p.Models) != 3 {
		t.Fatalf("%v %+v", ok, p)
	}
	// Its list has decision models and other names for them, which cannot chat.
	if LiveCatalogs[p.ID] {
		t.Error("the live list must not replace the built-in one")
	}
}
