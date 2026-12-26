package catalog

import "testing"

// Item 1: first-party client IDs are embedded and attached as OAuth config to
// built-in providers so they can sign in without operator configuration.
func TestBuiltinOAuthEmbed(t *testing.T) {
	// Lookup is deterministic by ID; the map must carry the official client ID.
	if oc, ok := BuiltinOAuth("claude"); !ok || oc.ClientID != "9d1c250a-e61b-44d9-88ed-5944d1962f5e" {
		t.Fatalf("claude BuiltinOAuth: %+v ok=%v", oc, ok)
	}
	if oc, ok := BuiltinOAuth("github"); !ok || oc.DeviceCodeURL == "" || !oc.SupportsDevice() {
		t.Fatalf("github BuiltinOAuth: %+v ok=%v", oc, ok)
	}
	// Authorization-code providers enable PKCE; device providers expose device URL.
	if oc, ok := BuiltinOAuth("codex"); !ok || !oc.UsePKCE || !oc.SupportsCode() {
		t.Fatalf("codex BuiltinOAuth: %+v ok=%v", oc, ok)
	}
	if _, ok := BuiltinOAuth("does-not-exist"); ok {
		t.Fatal("unexpected match for unknown provider")
	}

	// builtinProviders attaches OAuth to any built-in provider with an embedded
	// config, whichever source it came from (providers.json or moreProviders).
	ps, err := builtinProviders()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, p := range ps {
		found[p.ID] = p.OAuth != nil
	}
	for _, id := range []string{"kimi", "muse", "nous", "opencode-go", "opencode-zen", "cline", "clinepass", "chatgpt"} {
		if !found[id] {
			t.Errorf("built-in provider %q missing embedded OAuth config", id)
		}
	}
}
