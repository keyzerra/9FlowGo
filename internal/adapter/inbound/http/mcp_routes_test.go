package http_test

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMCPBridgeSSE(t *testing.T) {
	h := newHarness(t)
	// No auth → refused; a wrong token is refused too.
	r0, _ := h.do("GET", "/api/mcp/echo/sse", "", nil)
	if r0.StatusCode != 403 {
		t.Fatalf("unauthenticated: %d", r0.StatusCode)
	}
	req, _ := http.NewRequest("GET", h.srv.URL+"/api/mcp/echo/sse", nil)
	req.Header.Set("X-Router-MCP-Token", "wrong")
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != 403 {
		t.Fatalf("wrong token: %d", resp.StatusCode)
	}
	r1, _ := h.do("GET", "/api/mcp/nope/sse", admin, nil)
	if r1.StatusCode != 404 {
		t.Fatalf("unknown plugin: %d", r1.StatusCode)
	}

	req, _ = http.NewRequest("GET", h.srv.URL+"/api/mcp/echo/sse", nil)
	req.Header.Set("X-Router-MCP-Token", "mcp-test-token")
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	rd := bufio.NewReader(resp.Body)
	readEvent := func() (string, string) {
		var ev, data string
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			line = strings.TrimRight(line, "\n")
			switch {
			case strings.HasPrefix(line, "event: "):
				ev = line[7:]
			case strings.HasPrefix(line, "data: "):
				data = line[6:]
			case line == "" && ev != "":
				return ev, data
			}
		}
	}
	ev, endpoint := readEvent()
	if ev != "endpoint" || !strings.HasPrefix(endpoint, "/api/mcp/echo/message?sessionId=") {
		t.Fatalf("endpoint event = %q %q", ev, endpoint)
	}
	// A message to an unknown session is refused.
	bad, _ := http.NewRequest("POST", h.srv.URL+"/api/mcp/echo/message?sessionId=x", strings.NewReader(`{}`))
	bad.Header.Set("X-Router-MCP-Token", "mcp-test-token")
	if r, _ := http.DefaultClient.Do(bad); r.StatusCode != 404 {
		t.Fatalf("unknown session: %d", r.StatusCode)
	}
	msg, _ := http.NewRequest("POST", h.srv.URL+endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	msg.Header.Set("X-Router-MCP-Token", "mcp-test-token")
	r2, err := http.DefaultClient.Do(msg)
	if err != nil || r2.StatusCode != 202 {
		t.Fatalf("message: %v %d", err, r2.StatusCode)
	}
	ev, data := readEvent()
	if ev != "message" || !strings.Contains(data, `"method":"ping"`) {
		t.Fatalf("echo = %q %q", ev, data)
	}
	v := h.mustAdmin("GET", "/api/mcp", nil, 200)
	if len(v["plugins"].([]any)) != 1 {
		t.Fatalf("plugins = %v", v)
	}
}

func TestSkillsServed(t *testing.T) {
	h := newHarness(t)
	resp, b := h.do("GET", "/skills/9flow-go/SKILL.md", "", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "name: 9flow-go") {
		t.Fatalf("skill: %d %s", resp.StatusCode, b)
	}
	if r, _ := h.do("GET", "/skills/..%2f..%2fetc/SKILL.md", "", nil); r.StatusCode != 404 {
		t.Fatalf("traversal: %d", r.StatusCode)
	}
	v := h.mustAdmin("GET", "/api/skills", nil, 200)
	sk := v["skills"].([]any)
	if len(sk) != 9 {
		t.Fatalf("skills = %d", len(sk))
	}
	for _, s := range sk {
		raw := s.(map[string]any)["rawUrl"].(string)
		path := raw[strings.Index(raw, "/skills/"):]
		if r, _ := h.do("GET", path, "", nil); r.StatusCode != 200 {
			t.Fatalf("%s: %d", path, r.StatusCode)
		}
	}
}

func TestModelsByKind(t *testing.T) {
	h, _, key := mediaHarness(t)
	resp, b := h.do("GET", "/v1/models/web", key, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"tavily/search"`) || !strings.Contains(string(b), `"webSearch"`) {
		t.Fatalf("web models: %d %s", resp.StatusCode, b)
	}
	resp, _ = h.do("GET", "/v1/models/xai/grok-4", key, nil)
	if resp.StatusCode != 404 { // xai has no connection in this harness
		t.Fatalf("unconnected model: %d", resp.StatusCode)
	}
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "xai", "apiKey": "x"}, 201)
	resp, b = h.do("GET", "/v1/models/xai/grok-4", key, nil)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if resp.StatusCode != 200 || m["id"] != "xai/grok-4" {
		t.Fatalf("single model: %d %s", resp.StatusCode, b)
	}
}

func TestCoworkLocalPlugin(t *testing.T) {
	h := newHarness(t)
	home := t.TempDir()
	_ = home
	// Unknown local plugin is refused before anything is written.
	h.mustAdmin("POST", "/api/cli-tools/cowork", map[string]any{"baseUrl": "http://localhost:20128", "apiKey": "k",
		"models": []string{"m"}, "localPlugins": []string{"nope"}}, 400)
	// Invalid remote URL is refused.
	resp, b := h.do("POST", "/api/cli-tools/cowork", admin, map[string]any{"baseUrl": "http://localhost:20128", "apiKey": "k",
		"models": []string{"m"}, "mcpServers": []map[string]any{{"name": "x", "url": "file:///etc/passwd"}}})
	if resp.StatusCode == 200 {
		t.Fatalf("file URL accepted: %s", b)
	}
	resp, b = h.do("POST", "/api/cli-tools/cowork", admin, map[string]any{"baseUrl": "http://localhost:20128", "apiKey": "k",
		"models": []string{"m"}, "localPlugins": []string{"echo"},
		"mcpServers": []map[string]any{{"name": "remote", "url": "https://mcp.example.com/mcp", "oauth": true}}})
	if resp.StatusCode != 200 {
		t.Fatalf("apply: %d %s", resp.StatusCode, b)
	}
	var st map[string]any
	_ = json.Unmarshal(b, &st)
	path := ""
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(st["configPath"].(string))), "configLibrary", "*.json"))
	for _, m := range matches {
		if !strings.HasSuffix(m, "_meta.json") {
			path = m
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("config not written (%v): %v", st, err)
	}
	s := string(data)
	if !strings.Contains(s, `"http://localhost:20128/api/mcp/echo/sse"`) || !strings.Contains(s, "mcp-test-token") ||
		!strings.Contains(s, `"https://mcp.example.com/mcp"`) || strings.Contains(s, "toolPolicy") {
		t.Fatalf("cowork config = %s", s)
	}
	_ = io.Discard
}
