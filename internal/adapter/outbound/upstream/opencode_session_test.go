package upstream

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"
	"time"
)

// openCodeGolden is produced by testdata/gen_opencode_systemone.mjs, which runs
// the original handlers/systemoneCore.js and executors/opencode-zen.js.
type openCodeGolden struct {
	SessionRE string  `json:"sessionRE"`
	Sessions  [][]any `json:"sessions"`
	Registry  map[string]struct {
		SystemOneURL     string            `json:"systemoneUrl"`
		SystemOneHeaders map[string]string `json:"systemoneHeaders"`
		SystemOneModels  []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"systemoneModels"`
		Alias  string `json:"alias"`
		Name   string `json:"name"`
		NoAuth bool   `json:"noAuth"`
	} `json:"registry"`
	Calls []struct {
		Provider string            `json:"provider"`
		Model    string            `json:"model"`
		Headers  map[string]string `json:"headers"`
		Body     map[string]any    `json:"body"`
		Usage    struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
		Response map[string]any `json:"response"`
	} `json:"calls"`
}

// The catalog and HTTP tests read the same file through a relative path.
func loadOpenCodeGolden(t *testing.T, dir string) openCodeGolden {
	t.Helper()
	b, err := os.ReadFile(dir + "/opencode_systemone.json")
	if err != nil {
		t.Fatal(err)
	}
	var g openCodeGolden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

// The session prefix is what upstream decodes, so it must match the original
// byte for byte for a given timestamp; only the 14-char suffix is random.
func TestOpenCodeSessionID(t *testing.T) {
	g := loadOpenCodeGolden(t, "testdata")
	if g.SessionRE != OpenCodeSessionRE.String() {
		t.Fatalf("session regexp: %s want %s", OpenCodeSessionRE, g.SessionRE)
	}
	re := regexp.MustCompile(g.SessionRE)
	for _, pair := range g.Sessions {
		ms := int64(pair[0].(float64))
		want := pair[1].(string)
		id := GenerateOpenCodeSessionID(time.UnixMilli(ms))
		if !re.MatchString(id) {
			t.Fatalf("ms=%d: %q does not match %s", ms, id, g.SessionRE)
		}
		if got := id[4:16]; got != want {
			t.Fatalf("ms=%d: prefix %s want %s", ms, got, want)
		}
	}
	// The suffix comes from crypto/rand, so two ids of the same millisecond differ.
	now := time.Now()
	if a, b := GenerateOpenCodeSessionID(now), GenerateOpenCodeSessionID(now); a == b {
		t.Fatalf("session id repeated: %s", a)
	}
}

func TestIsOpenCodeProvider(t *testing.T) {
	for id, want := range map[string]bool{
		"opencode": true, "opencode-zen": true,
		"opencode-go": false, "ollama": false, "": false,
	} {
		if got := isOpenCodeProvider(id); got != want {
			t.Fatalf("isOpenCodeProvider(%q) = %v", id, got)
		}
	}
}
