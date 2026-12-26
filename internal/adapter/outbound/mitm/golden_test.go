package mitm

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// golden.json holds the outputs of the original JavaScript for the same
// inputs (testdata/gen_golden.cjs).
type golden struct {
	Tools []struct {
		Host, URL, Target, Tool string
		Chat                    bool
	}
	Extract []struct{ URL, Body, Model string }
	Map     []struct {
		Tool    string
		Aliases json.RawMessage
		Models  []struct {
			Model  string
			NoMap  bool
			Mapped string
		}
	}
	IDE       []struct{ URL, UA, Body, OutUA, OutBody string }
	Intercept []struct {
		Tool, URL, Body string
		Reply           struct {
			Status     int
			Type, Body string
		}
		Sent *struct{ URL, Auth, Type, Kept, Body string }

		Status           int
		Type, Accel, Out string
	}
}

func loadGolden(t *testing.T) golden {
	t.Helper()
	b, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var g golden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestGoldenRouting(t *testing.T) {
	g := loadGolden(t)
	for _, c := range g.Tools {
		if tool := toolForHost(c.Host); tool != c.Tool || (tool != "" && isChatRequest(tool, c.URL, c.Target) != c.Chat) {
			t.Errorf("%q %q %q: tool %q, want %q chat=%v", c.Host, c.URL, c.Target, tool, c.Tool, c.Chat)
		}
	}
	for _, c := range g.Extract {
		if m := extractModel(c.URL, []byte(c.Body)); m != c.Model {
			t.Errorf("extractModel(%q, %q) = %q, want %q", c.URL, c.Body, m, c.Model)
		}
	}
	for _, c := range g.Map {
		v, _ := parseJSON(c.Aliases)
		o, _ := v.(*object)
		for _, x := range c.Models {
			if m := mapModel(c.Tool, x.Model, o); m != x.Mapped || neverMapped(c.Tool, x.Model) != x.NoMap {
				t.Errorf("mapModel(%s, %s, %s) = %q, want %q (noMap %v)", c.Tool, x.Model, c.Aliases, m, x.Mapped, x.NoMap)
			}
		}
	}
	for _, c := range g.IDE {
		h := http.Header{"User-Agent": {c.UA}}
		if b := overrideIDEVersion([]byte(c.Body), h, c.URL); string(b) != c.OutBody || h.Get("User-Agent") != c.OutUA {
			t.Errorf("IDE override %s: %s %s, want %s %s", c.URL, h.Get("User-Agent"), b, c.OutUA, c.OutBody)
		}
	}
}

func TestGoldenIntercept(t *testing.T) {
	g := loadGolden(t)
	for i, c := range g.Intercept {
		sent := false
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sent = true
			body := new(strings.Builder)
			_, _ = io.Copy(body, r.Body)
			if c.Sent == nil {
				t.Errorf("case %d %s: unexpected request %s", i, c.Tool, body)
				return
			}
			if r.RequestURI != c.Sent.URL || body.String() != c.Sent.Body || r.Header.Get("Authorization") != c.Sent.Auth ||
				r.Header.Get("Content-Type") != c.Sent.Type || r.Header.Get("X-Keep") != c.Sent.Kept {
				t.Errorf("case %d %s request:\n got %s %s %v\nwant %+v", i, c.Tool, r.RequestURI, body, r.Header, *c.Sent)
			}
			w.Header()["Content-Type"] = nil
			if c.Reply.Type != "" {
				w.Header().Set("Content-Type", c.Reply.Type)
			}
			w.WriteHeader(c.Reply.Status)
			_, _ = w.Write([]byte(c.Reply.Body))
		}))
		s := &server{router: newRouter(up.URL+"/", "sk-test")}
		r := httptest.NewRequest("POST", c.URL, nil)
		r.Header = http.Header{"Authorization": {"Bearer ide"}, "X-Keep": {"1"}, "Content-Type": {"a/b"}}
		rec := httptest.NewRecorder()
		w := &writer{ResponseWriter: rec}
		switch c.Tool {
		case "antigravity":
			s.interceptAntigravity(w, r, []byte(c.Body), "mapped/model")
		case "copilot":
			s.interceptCopilot(w, r, []byte(c.Body), "mapped/model")
		case "kiro":
			s.interceptKiro(w, r, []byte(c.Body), "mapped/model")
		case "cursor":
			interceptCursor(w)
		}
		up.Close()
		want, _ := base64.StdEncoding.DecodeString(c.Out)
		got := rec.Body.String()
		if c.Body == "throw" { // only the parser's wording differs
			got, want = got[:min(len(got), 20)], want[:min(len(want), 20)]
		}
		if sent != (c.Sent != nil) || rec.Code != c.Status || rec.Header().Get("Content-Type") != c.Type ||
			rec.Header().Get("X-Accel-Buffering") != c.Accel || got != string(want) {
			t.Errorf("case %d %s response:\n got %d %q %q\nwant %d %q %q", i, c.Tool, rec.Code, rec.Header().Get("Content-Type"), got, c.Status, c.Type, want)
		}
	}
}
