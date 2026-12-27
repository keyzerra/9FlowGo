package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	httpadapter "github.com/keyzerra/9FlowGo/internal/adapter/inbound/http"
	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/clock"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/configfs"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/headroom"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/logbuffer"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/mcpbridge"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/oauth"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/oidc"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/pxrender"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/relaydeploy"
	samlsp "github.com/keyzerra/9FlowGo/internal/adapter/outbound/saml"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/sqlite"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/terminal"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/application/arena"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
	"github.com/keyzerra/9FlowGo/internal/application/dashauth"
	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	"github.com/keyzerra/9FlowGo/internal/application/injection"
	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/application/oauthflow"
	"github.com/keyzerra/9FlowGo/internal/application/tokensaver"
	"github.com/keyzerra/9FlowGo/internal/application/tunnel"
	appversion "github.com/keyzerra/9FlowGo/internal/application/version"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/auth"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
)

const admin = "admin-test-token"

// fakeOpenAI is an OpenAI-compatible upstream. Key "bad" is rate limited,
// key "ctx" rejects with a request-scoped 400, anything else succeeds.
func fakeOpenAI(t *testing.T, calls *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.Header.Get("Authorization") {
		case "Bearer bad":
			w.WriteHeader(429)
			io.WriteString(w, `{"error":{"message":"Rate limit reached"}}`)
			return
		case "Bearer ctx":
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"maximum context length exceeded"}}`)
			return
		}
		if body["stream"] == true {
			if so, _ := body["stream_options"].(map[string]any); so["include_usage"] != true {
				t.Errorf("gateway must request include_usage")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			for _, c := range []string{
				`{"choices":[{"index":0,"delta":{"role":"assistant","content":"Hel"}}]}`,
				`{"choices":[{"index":0,"delta":{"content":"lo"},"finish_reason":"stop"}]}`,
				`{"choices":[],"usage":{"prompt_tokens":9,"completion_tokens":2}}`,
				`[DONE]`,
			} {
				io.WriteString(w, "data: "+c+"\n\n")
				w.(http.Flusher).Flush()
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-1", "object": "chat.completion", "model": body["model"],
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "pong:" + body["model"].(string)}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 1},
		})
	}))
}

type harness struct {
	t      *testing.T
	srv    *httptest.Server
	format access.KeyFormat
	app    *httpadapter.Server
	conns  *sqlite.ConnectionRepo
	quota  *fakeQuota
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	cat, err := catalogadapter.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	return newHarnessWith(t, cat)
}

func newHarnessWith(t *testing.T, cat *catalogadapter.Static) *harness {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	conns, combos, aliases := &sqlite.ConnectionRepo{DB: db}, &sqlite.ComboRepo{DB: db}, &sqlite.AliasRepo{DB: db}
	keys, nodes, st := &sqlite.APIKeyRepo{DB: db}, &sqlite.NodeRepo{DB: db}, &sqlite.SettingsRepo{DB: db}
	usageRepo, pricing := &sqlite.UsageRepo{DB: db}, &sqlite.PricingRepo{DB: db}
	pools := &sqlite.ProxyPoolRepo{DB: db}
	clk := clock.System{}
	kf := access.KeyFormat{Secret: []byte("test-secret")}
	planner := routing.NewComboPlanner()
	logs := logbuffer.New(50)
	log := slog.New(logs.Handler(slog.NewTextHandler(io.Discard, nil)))
	prefs := &sqlite.ModelPrefsRepo{DB: db}
	resolver := &gateway.Resolver{Catalog: cat, Nodes: nodes, Aliases: aliases, Combos: combos, Prefs: prefs, Injections: &sqlite.InjectionRepo{DB: db}}
	injections := &injection.Service{Repo: resolver.Injections, Combos: combos, Aliases: aliases, ModelRef: resolver.ModelRef, Clock: clk, NewID: management.NewID}
	oauthClient := oauth.New()
	quota := &fakeQuota{}
	chat := gateway.NewChatService(gateway.Deps{
		Quota:    quota,
		Resolver: resolver, Connections: conns, Keys: keys, Settings: st, Usage: usageRepo, Pricing: pricing,
		Translator: translator.New(), Executor: upstream.NewHTTPExecutor(10 * time.Second), Clock: clk,
		KeyFormat: kf, Logger: log, Refresher: oauthClient, ProxyPools: pools,
		Saver: &tokensaver.Saver{Headroom: headroom.Client{}, Imager: pxrender.Renderer{}, Logger: log},
	}, planner)
	s := &httpadapter.Server{
		Chat: chat, Models: &gateway.ModelsService{Resolver: resolver, Connections: conns},
		Connections: &management.ConnectionService{Repo: conns, Resolver: resolver, Clock: clk, ProxyPools: pools},
		Tunnel:      &tunnel.Service{Drivers: []tunnel.Driver{&fakeTunnel{}, &fakeTunnel{name: "cloudflare"}, &fakeTunnel{name: "tailscale", res: tunnel.StartResult{AuthURL: "https://login.tailscale.com/a/1"}}}, Settings: st, LocalPort: 1, Clock: clk},
		Version:     &appversion.Service{Current: "1.0.0", Clock: clk},
		Terminal:    &terminal.Manager{Shell: "sh", Dir: t.TempDir()},
		Arena:       &arena.Service{Repo: &sqlite.BattleRepo{DB: db}, Bench: &sqlite.BattleRepo{DB: db}, Clock: clk, NewID: management.NewID, Canonical: resolver.CanonicalName},
		Auth: &dashauth.Service{Repo: &sqlite.AuthConfigRepo{DB: db}, Secret: []byte("test-secret-0123456789abcdef"),
			Clock: clk, Limiter: auth.NewLimiter(), OIDC: &oidc.Client{}, SAML: &samlsp.SP{}, Keys: keys},
		CLITools: &clitools.Service{Env: clitools.Env{Home: t.TempDir()}, Files: configfs.Files{}},
		ProxyPools: &management.ProxyPoolService{Deployer: &relaydeploy.Deployer{}, Repo: pools, Connections: conns, Settings: st,
			Tester: upstream.ProxyTester{}, Clock: clk},
		Combos:     &management.ComboService{Repo: combos, Planner: planner, Sticky: chat.Sticky(), Clock: clk, NameTaken: injections.NameTaken},
		Injections: injections,
		OAuth: &oauthflow.Service{Client: oauthClient, Providers: resolver, Connections: conns, Clock: clk,
			NewID: management.NewID},
		Aliases:  &management.AliasService{Repo: aliases},
		Nodes:    &management.NodeService{Repo: nodes, Catalog: cat, Connections: conns, Prefs: prefs, Settings: st, Images: &sqlite.ProviderImageRepo{DB: db}},
		Keys:     &management.KeyService{Repo: keys, Format: kf, MachineID: "testmachine00001", Clock: clk},
		Settings: &management.SettingsService{Repo: st, Planner: planner},
		Usage: &management.UsageService{Repo: usageRepo, Pricing: pricing, Clock: clk,
			Names: management.UsageNames{Connections: conns, Keys: keys, Nodes: nodes, Catalog: cat}},
		ModelAdmin: &management.ModelService{Catalog: cat, Nodes: nodes, Prefs: prefs, Aliases: aliases, Connections: conns, Settings: st, Clock: clk},
		Logs:       logs, TranslatorDir: t.TempDir(),
		MCP:      &mcpbridge.Bridge{Plugins: []mcpbridge.Plugin{{Name: "echo", Command: "cat"}}, Logger: log},
		MCPToken: "mcp-test-token", LocalPort: 20128,
		Headroom: &headroom.Manager{Dir: t.TempDir()},
		Backup:   &sqlite.Backup{DB: db},
		Pxpipe:   pxrender.NewMonitor(t.TempDir()),
		Imports:  testImports,
		Catalog:  cat, AdminToken: admin, Logger: log,
	}
	h := &harness{t: t, srv: httptest.NewServer(s.Handler()), format: kf, app: s, conns: conns, quota: quota}
	t.Cleanup(h.srv.Close)
	return h
}

func (h *harness) do(method, path, token string, body any) (*http.Response, []byte) {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func (h *harness) mustAdmin(method, path string, body any, want int) map[string]any {
	h.t.Helper()
	resp, b := h.do(method, path, admin, body)
	if resp.StatusCode != want {
		h.t.Fatalf("%s %s: status %d (want %d): %s", method, path, resp.StatusCode, want, b)
	}
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	return v
}

func (h *harness) setup(upstreamURL string) (apiKey string) {
	h.mustAdmin("POST", "/api/provider-nodes", map[string]any{"prefix": "up", "apiType": "openai", "baseUrl": upstreamURL + "/v1"}, 201)
	h.mustAdmin("POST", "/api/provider-nodes", map[string]any{"prefix": "empty", "apiType": "openai", "baseUrl": upstreamURL + "/v1"}, 201)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "up", "name": "bad", "apiKey": "bad", "priority": 1}, 201)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "up", "name": "good", "apiKey": "good", "priority": 2}, 201)
	k := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "cli"}, 201)
	return k["key"].(string)
}

func TestManagementRequiresAdminToken(t *testing.T) {
	h := newHarness(t)
	if resp, _ := h.do("GET", "/api/settings", "", nil); resp.StatusCode != 401 {
		t.Fatalf("want 401, got %d", resp.StatusCode)
	}
	if resp, _ := h.do("GET", "/api/settings", "wrong", nil); resp.StatusCode != 401 {
		t.Fatalf("want 401, got %d", resp.StatusCode)
	}
}

func TestAccountFallbackAndCooldown(t *testing.T) {
	var calls atomic.Int32
	up := fakeOpenAI(t, &calls)
	defer up.Close()
	h := newHarness(t)
	key := h.setup(up.URL)

	resp, b := h.do("POST", "/v1/chat/completions", key, map[string]any{"model": "up/m1", "messages": []any{map[string]any{"role": "user", "content": "ping"}}})
	if resp.StatusCode != 200 || !strings.Contains(string(b), "pong:m1") {
		t.Fatalf("status %d body %s", resp.StatusCode, b)
	}
	if calls.Load() != 2 {
		t.Fatalf("want 2 upstream calls (bad→good), got %d", calls.Load())
	}

	// The "bad" connection is now locked for m1: the next request goes straight to "good".
	calls.Store(0)
	h.do("POST", "/v1/chat/completions", key, map[string]any{"model": "up/m1", "messages": []any{}})
	if calls.Load() != 1 {
		t.Fatalf("locked account must be skipped, got %d calls", calls.Load())
	}

	// The lock is per model: m2 still tries "bad" first.
	calls.Store(0)
	h.do("POST", "/v1/chat/completions", key, map[string]any{"model": "up/m2", "messages": []any{}})
	if calls.Load() != 2 {
		t.Fatalf("lock must be model-scoped, got %d calls", calls.Load())
	}

	// Backoff level is per connection (as in 9router): two failures → level 2.
	_, lb := h.do("GET", "/api/connections", admin, nil)
	var list []map[string]any
	json.Unmarshal(lb, &list)
	for _, c := range list {
		if c["name"] == "bad" {
			if c["backoffLevel"].(float64) != 2 || c["locks"].(map[string]any)["m1"] == nil || c["secret"] != "****" {
				t.Fatalf("bad connection state: %v", c)
			}
		}
	}

	// Usage recorded for successful requests.
	_, ub := h.do("GET", "/api/usage/history?since=24h", admin, nil)
	var recs []map[string]any
	json.Unmarshal(ub, &recs)
	if len(recs) != 3 || recs[0]["promptTokens"].(float64) != 5 {
		t.Fatalf("usage: %s", ub)
	}
}

func TestRequestScopedErrorDoesNotCoolDown(t *testing.T) {
	var calls atomic.Int32
	up := fakeOpenAI(t, &calls)
	defer up.Close()
	h := newHarness(t)
	h.mustAdmin("POST", "/api/provider-nodes", map[string]any{"prefix": "up", "apiType": "openai", "baseUrl": up.URL + "/v1"}, 201)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "up", "apiKey": "ctx", "priority": 1}, 201)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "up", "apiKey": "good", "priority": 2}, 201)
	h.mustAdmin("PUT", "/api/settings", map[string]any{"requireApiKey": false}, 200)

	resp, b := h.do("POST", "/v1/chat/completions", "", map[string]any{"model": "up/m", "messages": []any{}})
	if resp.StatusCode != 400 || !strings.Contains(string(b), "maximum context length") {
		t.Fatalf("request-scoped error must be returned as-is: %d %s", resp.StatusCode, b)
	}
	if calls.Load() != 1 {
		t.Fatalf("must not rotate accounts on request-scoped error, got %d calls", calls.Load())
	}
}

func TestComboFallbackAndAlias(t *testing.T) {
	var calls atomic.Int32
	up := fakeOpenAI(t, &calls)
	defer up.Close()
	h := newHarness(t)
	key := h.setup(up.URL)

	h.mustAdmin("PUT", "/api/models/alias/fast", map[string]any{"target": "up/aliased"}, 200)
	// "empty/x" has no connections → combo moves on to the alias.
	h.mustAdmin("POST", "/api/combos", map[string]any{"name": "main", "models": []string{"empty/x", "fast"}}, 201)

	resp, b := h.do("POST", "/v1/chat/completions", key, map[string]any{"model": "main", "messages": []any{}})
	if resp.StatusCode != 200 || !strings.Contains(string(b), "pong:aliased") {
		t.Fatalf("combo fallback failed: %d %s", resp.StatusCode, b)
	}
	if resp.Header.Get("X-Routed-Model") != "up/aliased" {
		t.Fatalf("routed header: %q", resp.Header.Get("X-Routed-Model"))
	}

	_, mb := h.do("GET", "/v1/models", key, nil)
	for _, want := range []string{`"id":"main"`, `"id":"fast"`} {
		if !strings.Contains(string(mb), want) {
			t.Fatalf("models missing %s: %s", want, mb)
		}
	}
}

func TestClaudeClientStreamsFromOpenAIUpstream(t *testing.T) {
	var calls atomic.Int32
	up := fakeOpenAI(t, &calls)
	defer up.Close()
	h := newHarness(t)
	key := h.setup(up.URL)

	b, _ := json.Marshal(map[string]any{"model": "up/m", "max_tokens": 50, "stream": true,
		"messages": []any{map[string]any{"role": "user", "content": "hi"}}})
	req, _ := http.NewRequest("POST", h.srv.URL+"/v1/messages", bytes.NewReader(b))
	req.Header.Set("x-api-key", key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d ct %s: %s", resp.StatusCode, resp.Header.Get("Content-Type"), out)
	}
	for _, want := range []string{"event: message_start", `"text":"Hel"`, `"text":"lo"`, `"stop_reason":"end_turn"`, `"input_tokens":9`, "event: message_stop"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %s in stream:\n%s", want, out)
		}
	}
	// Usage is written when the stream finishes (asynchronously).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, ub := h.do("GET", "/api/usage/history?since=24h", admin, nil)
		if strings.Contains(string(ub), `"promptTokens":9`) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("stream usage was not recorded")
}

func TestAuthAndKeyRestrictions(t *testing.T) {
	var calls atomic.Int32
	up := fakeOpenAI(t, &calls)
	defer up.Close()
	h := newHarness(t)
	h.setup(up.URL)

	if resp, b := h.do("POST", "/v1/chat/completions", "", map[string]any{"model": "up/m"}); resp.StatusCode != 401 {
		t.Fatalf("missing key: %d %s", resp.StatusCode, b)
	}
	if resp, _ := h.do("POST", "/v1/chat/completions", "sk-forged-key-12345678", map[string]any{"model": "up/m"}); resp.StatusCode != 401 {
		t.Fatalf("forged key: %d", resp.StatusCode)
	}
	restricted := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "r", "restricted": true, "allow": []string{"up/ok"}}, 201)["key"].(string)
	if resp, _ := h.do("POST", "/v1/chat/completions", restricted, map[string]any{"model": "up/ok", "messages": []any{}}); resp.StatusCode != 200 {
		t.Fatalf("allowed model: %d", resp.StatusCode)
	}
	resp, b := h.do("POST", "/v1/messages", restricted, map[string]any{"model": "up/other", "messages": []any{}})
	if resp.StatusCode != 403 || !strings.Contains(string(b), `"type":"error"`) {
		t.Fatalf("denied model must be 403 in Claude error shape: %d %s", resp.StatusCode, b)
	}
}

func TestAllAccountsLockedReturns503WithRetryAfter(t *testing.T) {
	var calls atomic.Int32
	up := fakeOpenAI(t, &calls)
	defer up.Close()
	h := newHarness(t)
	h.mustAdmin("POST", "/api/provider-nodes", map[string]any{"prefix": "up", "apiType": "openai", "baseUrl": up.URL + "/v1"}, 201)
	h.mustAdmin("POST", "/api/connections", map[string]any{"provider": "up", "apiKey": "bad"}, 201)
	key := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "k"}, 201)["key"].(string)

	resp, _ := h.do("POST", "/v1/chat/completions", key, map[string]any{"model": "up/m", "messages": []any{}})
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("no account left: want 503 with Retry-After, got %d", resp.StatusCode)
	}
	resp, b := h.do("POST", "/v1/chat/completions", key, map[string]any{"model": "up/m", "messages": []any{}})
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") == "" || !strings.Contains(string(b), "reset after") {
		t.Fatalf("locked: %d retry=%q %s", resp.StatusCode, resp.Header.Get("Retry-After"), b)
	}
}
