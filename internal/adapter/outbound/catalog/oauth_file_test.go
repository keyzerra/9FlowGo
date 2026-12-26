package catalog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOAuthFile(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "o.json")
		os.WriteFile(p, []byte(s), 0o600)
		return p
	}
	// Missing file is fine.
	if _, err := WithOAuthFile(filepath.Join(dir, "none.json")); err != nil {
		t.Fatal(err)
	}
	c, err := WithOAuthFile(write(`{
	  "xai": {"oauth": {"clientId":"c","tokenUrl":"https://auth.x.ai/token","authorizeUrl":"https://auth.x.ai/authorize","usePkce":true}},
	  "corp": {"format":"openai","baseUrl":"https://llm.corp.example/v1/chat/completions","models":["m"],
	           "oauth": {"clientId":"c","tokenUrl":"https://sso.corp.example/token","deviceCodeUrl":"https://sso.corp.example/device"}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := c.Lookup("xai"); !ok || p.OAuth == nil || !p.OAuth.UsePKCE {
		t.Fatalf("xai: %+v", p)
	}
	if p, ok := c.Lookup("corp"); !ok || !p.OAuth.SupportsDevice() || len(p.Models) != 1 {
		t.Fatalf("corp: %+v", p)
	}
	for _, bad := range []string{
		`{"xai": {"oauth": {"clientId":"c","tokenUrl":"http://evil.example/token","authorizeUrl":"https://a"}}}`,
		`{"xai": {"oauth": {"clientId":"c","tokenUrl":"https://t"}}}`,
		`{"newp": {"oauth": {"clientId":"c","tokenUrl":"https://t","deviceCodeUrl":"https://d"}}}`,
	} {
		if _, err := WithOAuthFile(write(bad)); err == nil {
			t.Errorf("must reject %s", bad)
		}
	}
	// Loopback http is allowed for local testing.
	if _, err := WithOAuthFile(write(`{"xai": {"oauth": {"clientId":"c","tokenUrl":"http://127.0.0.1:9/t","deviceCodeUrl":"http://localhost:9/d"}}}`)); err != nil {
		t.Fatal(err)
	}
}
