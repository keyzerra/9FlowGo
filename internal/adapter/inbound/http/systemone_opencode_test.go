package http_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"testing"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Wave 5: System One over OpenCode's lanes. The expected request is the one the
// original handlers/systemoneCore.js actually sent, recorded by
// ../../outbound/upstream/testdata/gen_opencode_systemone.mjs.
type opencodeCallsGolden struct {
	SessionRE string `json:"sessionRE"`
	Calls     []struct {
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

func TestSystemOneOpenCode(t *testing.T) {
	b, err := os.ReadFile("../../outbound/upstream/testdata/opencode_systemone.json")
	if err != nil {
		t.Fatal(err)
	}
	var g opencodeCallsGolden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Calls) == 0 {
		t.Fatal("golden holds no calls")
	}
	sessionRE := regexp.MustCompile(g.SessionRE)

	var gotHeader http.Header
	var gotBody map[string]any
	var gotPath string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader, gotPath = r.Header.Clone(), r.URL.Path
		gotBody = nil
		json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"answers":{"q1":{"choice":"yes"}},"usage":{"input_tokens":7,"output_tokens":2}}`)
	}))
	defer up.Close()

	// The real built-in providers, with only the endpoint host redirected.
	builtin, err := catalogadapter.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	var ps []catalog.Provider
	for _, p := range builtin.List() {
		if p.ID == "opencode" || p.ID == "opencode-zen" {
			p.SystemOneURL = up.URL + "/zen/v1/systemone"
			p.OAuth = nil // an API key is enough for this test
			ps = append(ps, p)
		}
	}
	if len(ps) != 2 {
		t.Fatalf("expected both OpenCode lanes in the catalog, got %d", len(ps))
	}
	h := newHarnessWith(t, catalogadapter.NewStatic(ps))
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "opencode-zen", "apiKey": "oc_sk_test"}, 201)
	key := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "cli"}, 201)["key"].(string)

	for _, want := range g.Calls {
		body, _ := json.Marshal(map[string]any{
			"model": want.Provider + "/" + want.Model, "state": map[string]any{"x": 1},
			"questions": map[string]any{"q1": "?"},
		})
		req, _ := http.NewRequest("POST", h.srv.URL+"/v1/systemone", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		name := want.Provider + "/" + want.Model
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", name, resp.StatusCode, out)
		}
		var gotResp map[string]any
		if err := json.Unmarshal(out, &gotResp); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if a, b := jsonOf(t, gotResp), jsonOf(t, want.Response); a != b {
			t.Errorf("%s response = %s want %s", name, a, b)
		}
		if gotPath != "/zen/v1/systemone" {
			t.Errorf("%s path = %s", name, gotPath)
		}
		if a, b := jsonOf(t, gotBody), jsonOf(t, want.Body); a != b {
			t.Errorf("%s upstream body = %s want %s", name, a, b)
		}
		// Headers the original handler sets itself; the rest of the golden's
		// headers are its HTTP client's defaults (see the doc note).
		for _, k := range []string{"Content-Type", "Authorization", "X-Opencode-Client", "User-Agent"} {
			if got, w := gotHeader.Get(k), want.Headers[lowerKey(k)]; got != w {
				t.Errorf("%s header %s = %q want %q", name, k, got, w)
			}
		}
		if s := gotHeader.Get("X-Opencode-Session"); !sessionRE.MatchString(s) {
			t.Errorf("%s session %q does not match %s", name, s, g.SessionRE)
		}
	}

	// Usage is recorded from the answer's input/output token counts.
	_, ub := h.do("GET", "/api/usage/history?since=24h", admin, nil)
	var recs []map[string]any
	if err := json.Unmarshal(ub, &recs); err != nil {
		t.Fatal(err)
	}
	if len(recs) != len(g.Calls) {
		t.Fatalf("usage rows = %d want %d: %s", len(recs), len(g.Calls), ub)
	}
	for _, m := range recs {
		if m["promptTokens"] != float64(g.Calls[0].Usage.PromptTokens) ||
			m["completionTokens"] != float64(g.Calls[0].Usage.CompletionTokens) {
			t.Fatalf("usage row = %v", m)
		}
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func lowerKey(k string) string {
	out := []byte(k)
	for i, c := range out {
		if c >= 'A' && c <= 'Z' {
			out[i] = c + 32
		}
	}
	return string(out)
}
