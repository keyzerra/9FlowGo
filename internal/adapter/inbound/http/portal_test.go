package http_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type portalClient struct {
	h      *harness
	cookie *http.Cookie
}

// call sends a request with the portal cookie only.
func (c *portalClient) call(method, path string, body any, headers ...string) (*http.Response, string) {
	c.h.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, c.h.srv.URL+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	cl := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Do(req)
	if err != nil {
		c.h.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, string(out)
}

func (c *portalClient) login(key string) (int, string) {
	resp, body := c.call("POST", "/api/auth/key", map[string]any{"apiKey": key})
	for _, k := range resp.Cookies() {
		if k.Name == "portal_token" {
			c.cookie = k
		}
	}
	return resp.StatusCode, body
}

// newKey makes a key and returns its id and value.
func (h *harness) newKey(body map[string]any) (id, key string) {
	k := h.mustAdmin("POST", "/api/keys", body, 201)
	return k["id"].(string), k["key"].(string)
}

func (h *harness) portalOn() {
	h.mustAdmin("PATCH", "/api/settings", map[string]any{"apiKeyLogin": true}, 200)
}

func TestKeyLoginNeedsBothSwitches(t *testing.T) {
	h := newHarness(t)
	id, key := h.newKey(map[string]any{"name": "team"})
	c := &portalClient{h: h}
	if code, body := c.login(key); code != 403 || !strings.Contains(body, "turned off") {
		t.Fatalf("off by default: %d %s", code, body)
	}
	h.portalOn()
	if v := h.mustAdmin("GET", "/api/settings", nil, 200); v["apiKeyLogin"] != true {
		t.Fatal("the setting is not reported")
	}
	if code, body := c.login(key); code != 403 || !strings.Contains(body, "may not sign in") {
		t.Fatalf("a key needs the permission: %d %s", code, body)
	}
	h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"dashboard": true}, 200)
	if code, body := c.login(key); code != 200 || c.cookie == nil || !c.cookie.HttpOnly {
		t.Fatalf("%d %s", code, body)
	}
	if strings.Contains(c.cookie.Value, key) {
		t.Fatal("the cookie holds the key")
	}
	resp, body := c.call("GET", "/api/portal/key", nil)
	if resp.StatusCode != 200 || !strings.Contains(body, `"team"`) || strings.Contains(body, key) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if _, body := c.call("GET", "/api/portal/secret", nil); !strings.Contains(body, key) {
		t.Fatalf("own key: %s", body)
	}
	if resp, _ := (&portalClient{h: h}).call("GET", "/api/portal/secret", nil); resp.StatusCode != 401 {
		t.Fatal("the key is given to anyone")
	}
	if resp, _ := c.call("GET", "/portal/", nil); resp.StatusCode == 302 {
		t.Fatal("the portal page is refused")
	}
	if resp, _ := c.call("GET", "/dashboard/", nil); resp.StatusCode != 302 || resp.Header.Get("Location") != "/portal/" {
		t.Fatalf("dashboard: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// The dashboard cookie does not take the token either.
	stolen := &portalClient{h: h, cookie: &http.Cookie{Name: "auth_token", Value: c.cookie.Value}}
	if resp, _ := stolen.call("GET", "/api/settings", nil); resp.StatusCode != 401 {
		t.Fatalf("portal token as dashboard session: %d", resp.StatusCode)
	}
	if resp, _ := c.call("GET", "/api/portal/key", nil, "Sec-Fetch-Site", "cross-site"); resp.StatusCode != 200 {
		t.Fatal("reading is safe from anywhere")
	}
	if resp, _ := c.call("POST", "/api/auth/key", map[string]any{"apiKey": key}, "Sec-Fetch-Site", "cross-site"); resp.StatusCode != 403 {
		t.Fatal("cross-site sign-in must be refused")
	}
}

// Every management route in the source refuses a portal session, so one that
// is added later is covered as well.
func TestPortalReachesNothingElse(t *testing.T) {
	h := newHarness(t)
	h.portalOn()
	_, key := h.newKey(map[string]any{"name": "k", "dashboard": true})
	c := &portalClient{h: h}
	if code, body := c.login(key); code != 200 {
		t.Fatal(code, body)
	}
	public := regexp.MustCompile(`^/api/(portal/|auth/(status|login|logout|key$|oidc/(start|login|callback)|saml/(start|login|acs|metadata))|v1|v1beta|health|init|locale|local/stop|skills|settings/require-login|mcp/|tags$)`)
	route := regexp.MustCompile(`"(GET|POST|PUT|PATCH|DELETE) (/api/[^"]*)"`)
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range route.FindAllStringSubmatch(string(src), -1) {
			path := regexp.MustCompile(`\{[^}]*\}`).ReplaceAllString(m[2], "x")
			if public.MatchString(path) {
				continue
			}
			n++
			if resp, body := c.call(m[1], path, map[string]any{}); resp.StatusCode != 401 {
				t.Errorf("%s %s: %d %.80s", m[1], path, resp.StatusCode, body)
			}
		}
	}
	if n < 150 {
		t.Fatalf("only %d routes found: the search is broken", n)
	}
	t.Logf("%d routes refused", n)
}

func TestPortalShowsOneKeyOnly(t *testing.T) {
	var calls atomic.Int32
	up := fakeOpenAI(t, &calls)
	defer up.Close()
	h := newHarness(t)
	other := h.setup(up.URL)
	h.portalOn()
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "secret-combo", "models": []string{"up/m1"}}, 201)
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "main", "models": []string{"up/m1"}}, 201)
	_, key := h.newKey(map[string]any{"name": "mine", "dashboard": true, "access": map[string]any{"restricted": true, "allow": []string{"main"}},
		"limit": map[string]any{"type": "tokens", "value": 100, "reset": "daily"}})
	chat := func(k, model string) {
		if resp, b := h.do("POST", "/v1/chat/completions", k, map[string]any{"model": model, "messages": []any{}}); resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", model, resp.StatusCode, b)
		}
	}
	chat(key, "main")
	chat(other, "up/not-mine")
	chat(other, "up/not-mine")

	c := &portalClient{h: h}
	if code, body := c.login(key); code != 200 {
		t.Fatal(code, body)
	}
	for _, period := range []string{"", "?period=all", "?period=today&keyId=x&apiKeyId=x"} {
		_, body := c.call("GET", "/api/portal/usage"+period, nil)
		var u struct {
			Requests int
			Models   []struct{ Model string }
			Recent   []any
		}
		if json.Unmarshal([]byte(body), &u) != nil || u.Requests != 1 || len(u.Models) != 1 || len(u.Recent) != 1 || strings.Contains(body, "not-mine") {
			t.Fatalf("usage%s: %s", period, body)
		}
		for _, leak := range []string{`"good"`, `"bad"`, "connection", "account"} {
			if strings.Contains(body, leak) {
				t.Fatalf("usage tells about the account (%s): %s", leak, body)
			}
		}
	}
	if resp, _ := c.call("GET", "/api/portal/usage?period=nope", nil); resp.StatusCode != 400 {
		t.Fatal(resp.StatusCode)
	}
	_, body := c.call("GET", "/api/portal/models", nil)
	if !strings.Contains(body, `"id":"main"`) || strings.Contains(body, "secret-combo") || strings.Contains(body, "not-mine") {
		t.Fatalf("models: %s", body)
	}
	if _, body = c.call("GET", "/api/portal/key", nil); !strings.Contains(body, `"used":6`) {
		t.Fatalf("limit: %s", body)
	}
}

func TestPortalSessionEndsWithTheKey(t *testing.T) {
	for name, change := range map[string]func(h *harness, id string){
		"paused": func(h *harness, id string) {
			h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"isActive": false}, 200)
		},
		"not permitted": func(h *harness, id string) {
			h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"dashboard": false}, 200)
		},
		"expired": func(h *harness, id string) {
			h.mustAdmin("PUT", "/api/keys/"+id, map[string]any{"expiresAt": time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}, 200)
		},
		"deleted": func(h *harness, id string) { h.mustAdmin("DELETE", "/api/keys/"+id, nil, 200) },
		"turned off": func(h *harness, _ string) {
			h.mustAdmin("PATCH", "/api/settings", map[string]any{"apiKeyLogin": false}, 200)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.portalOn()
			id, key := h.newKey(map[string]any{"name": "k", "dashboard": true})
			c := &portalClient{h: h}
			c.login(key)
			if resp, _ := c.call("GET", "/api/portal/key", nil); resp.StatusCode != 200 {
				t.Fatal("not signed in")
			}
			change(h, id)
			if resp, _ := c.call("GET", "/api/portal/key", nil); resp.StatusCode != 401 {
				t.Fatalf("still signed in: %d", resp.StatusCode)
			}
			if code, _ := c.login(key); code == 200 {
				t.Fatal("could sign in again")
			}
		})
	}
}

// Wrong keys lock key sign-in, not the owner; a good key does not clear the
// owner's failed passwords.
func TestKeyLoginLimiterIsApart(t *testing.T) {
	h := newHarness(t)
	h.portalOn()
	_, key := h.newKey(map[string]any{"name": "k", "dashboard": true})
	c := &portalClient{h: h}
	password := func(p string) int {
		resp, _ := c.call("POST", "/api/auth/login", map[string]any{"password": p})
		return resp.StatusCode
	}
	last := 0
	for i := 0; i < 30 && last != 429; i++ {
		password("wrong")
		if last = password("wrong"); last != 429 {
			c.login(key)
		}
	}
	if last != 429 {
		t.Fatal("a good key keeps clearing the password lockout")
	}
	if code, _ := c.login(key); code != 200 {
		t.Fatalf("the password lockout reaches the key: %d", code)
	}
	code := 0
	for i := 0; i < 30 && code != 429; i++ {
		code, _ = c.login("sk-wrong")
	}
	if code != 429 {
		t.Fatal("wrong keys are never locked out")
	}
	h2 := newHarness(t)
	h2.portalOn()
	c = &portalClient{h: h2}
	for i := 0; i < 30; i++ {
		c.login("sk-wrong")
	}
	if got := password("123456"); got != 200 {
		t.Fatalf("wrong keys lock the owner out: %d", got)
	}
}
