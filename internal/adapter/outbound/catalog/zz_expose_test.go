package catalog

import "testing"

func TestItem1NewProvidersExposed(t *testing.T) {
	want := map[string]bool{
		"qoder": true, "qoder-cn": true, "opendesign": true, "kiro": true,
		"antigravity": true, "google-ai-plan": true, "trae": true,
		"codebuddy-cn": true, "codebuddy-intl": true,
	}
	for id := range want {
		oc, ok := BuiltinOAuth(id)
		if !ok {
			t.Fatalf("provider %q not exposed at catalog", id)
		}
		dev, code := oc.DeviceCodeURL != "", oc.AuthorizeURL != ""
		switch id {
		case "qoder", "qoder-cn", "opendesign", "kiro", "codebuddy-cn", "codebuddy-intl":
			if !dev {
				t.Fatalf("provider %q should expose device flow", id)
			}
		case "antigravity", "google-ai-plan", "trae":
			if !code {
				t.Fatalf("provider %q should expose code flow", id)
			}
		}
	}
}
