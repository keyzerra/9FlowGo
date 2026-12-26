package upstream

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// mimoGolden is produced by testdata/gen_mimofree.mjs, which runs the original
// open-sse/executors/mimo-free.js.
type mimoGolden struct {
	Marker        string `json:"marker"`
	BootstrapURL  string `json:"bootstrapUrl"`
	ChatURL       string `json:"chatUrl"`
	SessionPrefix string `json:"sessionPrefix"`
	SessionSample string `json:"sessionIdSample"`
	FallbackTTLMs int64  `json:"fallbackTtlMs"`
	Inject        []struct {
		Name   string         `json:"name"`
		Input  map[string]any `json:"input"`
		Output map[string]any `json:"output"`
	} `json:"inject"`
	Expiries []struct {
		JWT       string `json:"jwt"`
		ExpiresAt *int64 `json:"expiresAt"`
	} `json:"expiries"`
}

func loadMimoGolden(t *testing.T) mimoGolden {
	t.Helper()
	b, err := os.ReadFile("testdata/mimofree.json")
	if err != nil {
		t.Fatal(err)
	}
	var g mimoGolden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestMimoFreeConstants(t *testing.T) {
	g := loadMimoGolden(t)
	if g.Marker != MimoSystemMarker {
		t.Errorf("marker %q want %q", MimoSystemMarker, g.Marker)
	}
	if g.BootstrapURL != mimoBootstrapURL || g.ChatURL != MimoFreeChatURL {
		t.Errorf("urls %q %q want %q %q", mimoBootstrapURL, MimoFreeChatURL, g.BootstrapURL, g.ChatURL)
	}
	// Session ids: prefix plus 24 lowercase alphanumerics, as the sample shows.
	re := regexp.MustCompile(`^ses_[a-z0-9]{24}$`)
	if !re.MatchString(g.SessionSample) {
		t.Fatalf("golden sample %q is not a session id", g.SessionSample)
	}
	for i := 0; i < 20; i++ {
		if id := MimoSessionID(); !re.MatchString(id) {
			t.Fatalf("MimoSessionID() = %q", id)
		}
	}
	if MimoSessionID() == MimoSessionID() {
		t.Error("session ids repeat")
	}
	// The fingerprint is a stable sha256 of the machine seed.
	fp := MimoFingerprint()
	if len(fp) != 64 || fp != MimoFingerprint() {
		t.Errorf("fingerprint %q", fp)
	}
}

func TestMimoInjectSystemMarker(t *testing.T) {
	g := loadMimoGolden(t)
	if len(g.Inject) == 0 {
		t.Fatal("golden holds no cases")
	}
	for _, c := range g.Inject {
		in, err := json.Marshal(c.Input)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(MimoInjectSystemMarker(in), &got); err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		if !reflect.DeepEqual(got, c.Output) {
			gj, _ := json.Marshal(got)
			wj, _ := json.Marshal(c.Output)
			t.Errorf("%s:\n got %s\nwant %s", c.Name, gj, wj)
		}
	}
	if out := string(MimoInjectSystemMarker([]byte("not json"))); out != "not json" {
		t.Errorf("invalid body: %q", out)
	}
}

func TestMimoParseJWTExpiry(t *testing.T) {
	g := loadMimoGolden(t)
	now := time.UnixMilli(1_700_000_000_000)
	for _, c := range g.Expiries {
		got := MimoParseJWTExpiry(c.JWT, now)
		if c.ExpiresAt == nil {
			if want := now.Add(time.Duration(g.FallbackTTLMs) * time.Millisecond); !got.Equal(want) {
				t.Errorf("%q: got %v want fallback %v", c.JWT, got, want)
			}
			continue
		}
		if got.UnixMilli() != *c.ExpiresAt {
			t.Errorf("%q: got %d want %d", c.JWT, got.UnixMilli(), *c.ExpiresAt)
		}
	}
}

// End to end: bootstrap, marker injection, headers, and the single retry after
// a 403.
func TestMimoFreeExecutor(t *testing.T) {
	ResetMimoJWT()
	defer ResetMimoJWT()
	var bootstraps int
	var chatAuth []string
	var chatHeader http.Header
	var chatBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/api/free-ai/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		bootstraps++
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		if fp, _ := in["client"].(string); len(fp) != 64 {
			t.Errorf("bootstrap client %q", fp)
		}
		if !strings.Contains(r.Header.Get("User-Agent"), "Chrome/131.0.0.0") {
			t.Errorf("bootstrap user agent %q", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"jwt":"h.`+jwtExpPayload(t, 4_000_000_000)+`.s"}`)
	})
	mux.HandleFunc("/api/free-ai/openai/chat", func(w http.ResponseWriter, r *http.Request) {
		chatAuth = append(chatAuth, r.Header.Get("Authorization"))
		chatHeader = r.Header.Clone()
		chatBody = nil
		json.NewDecoder(r.Body).Decode(&chatBody)
		if len(chatAuth) == 1 {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":"Illegal access"}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: [DONE]\n\n")
	})
	up := httptest.NewServer(mux)
	defer up.Close()

	e := NewHTTPExecutorWithClient(up.Client())
	e.Client = &http.Client{Transport: rewriteHost{up.URL, up.Client().Transport}}
	body, _ := json.Marshal(map[string]any{"model": "mimo-auto", "messages": []any{
		map[string]any{"role": "user", "content": "hi"},
	}})
	resp, err := e.Execute(t.Context(), port.UpstreamCall{
		Provider: catalog.Provider{ID: "mimo-free", Executor: catalog.ExecutorMimoFree,
			Format: shared.FormatOpenAI, NoAuth: true, BaseURL: MimoFreeChatURL},
		Model: "mimo-auto", Body: body, Stream: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 200 {
		t.Fatalf("status %d", resp.Status)
	}
	resp.Body.Close()
	// A 403 drops the cached JWT, so the second attempt bootstraps again.
	if bootstraps != 2 || len(chatAuth) != 2 {
		t.Fatalf("bootstraps=%d chat attempts=%d", bootstraps, len(chatAuth))
	}
	for _, a := range chatAuth {
		if !strings.HasPrefix(a, "Bearer h.") {
			t.Fatalf("authorization %q", a)
		}
	}
	if chatHeader.Get("X-Mimo-Source") != "mimocode-cli-free" ||
		!strings.HasPrefix(chatHeader.Get("x-session-affinity"), "ses_") ||
		chatHeader.Get("Accept") != "text/event-stream" ||
		!strings.Contains(chatHeader.Get("User-Agent"), "Chrome/131.0.0.0") {
		t.Fatalf("headers %v", chatHeader)
	}
	msgs, _ := chatBody["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages %v", chatBody["messages"])
	}
	first, _ := msgs[0].(map[string]any)
	if first["role"] != "system" || first["content"] != MimoSystemMarker {
		t.Fatalf("marker not injected: %v", first)
	}
}

func jwtExpPayload(t *testing.T, exp int64) string {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"exp": exp})
	return base64.StdEncoding.WithPadding(base64.NoPadding).EncodeToString(b)
}
