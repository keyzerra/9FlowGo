package catalog

import "testing"

// Gemini 2.5 chats and transcribes: being listed for one must not hide the other.
func TestGeminiModelsOfTwoKinds(t *testing.T) {
	c, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	p, _ := c.Lookup("gemini")
	for _, id := range []string{"gemini-2.5-pro", "gemini-2.5-flash", "gemini-2.5-flash-lite"} {
		kinds := map[string]bool{}
		for _, m := range p.Models {
			if m.ID == id {
				kinds[m.Kind] = true
			}
		}
		if m, _ := p.Model(id); !kinds[""] || !kinds["stt"] || m.Kind != "" {
			t.Errorf("%s: %v, first %q", id, kinds, m.Kind)
		}
	}
}
