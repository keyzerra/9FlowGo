package legacy9router_test

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/legacy9router"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/sqlite"
	"github.com/keyzerra/9FlowGo/internal/application/migration"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"

	_ "modernc.org/sqlite"
)

// legacySchema is the subset of 9router's src/lib/db/schema.js the reader uses.
const legacySchema = `
CREATE TABLE settings (id INTEGER PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE providerConnections (id TEXT PRIMARY KEY, provider TEXT NOT NULL, authType TEXT NOT NULL, name TEXT,
  email TEXT, priority INTEGER, isActive INTEGER DEFAULT 1, data TEXT NOT NULL, createdAt TEXT NOT NULL, updatedAt TEXT NOT NULL);
CREATE TABLE providerNodes (id TEXT PRIMARY KEY, type TEXT, name TEXT, data TEXT NOT NULL, createdAt TEXT NOT NULL, updatedAt TEXT NOT NULL);
CREATE TABLE apiKeys (id TEXT PRIMARY KEY, key TEXT UNIQUE NOT NULL, name TEXT, machineId TEXT, isActive INTEGER DEFAULT 1,
  createdAt TEXT NOT NULL, accessRestricted INTEGER DEFAULT 0, accessAllow TEXT, note TEXT, limitType TEXT, limitValue REAL,
  limitReset TEXT, expiresAt TEXT);
CREATE TABLE combos (id TEXT PRIMARY KEY, name TEXT UNIQUE NOT NULL, kind TEXT, models TEXT NOT NULL, createdAt TEXT NOT NULL, updatedAt TEXT NOT NULL);
CREATE TABLE kv (scope TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY (scope, key));
`

const ts = "2026-01-02T03:04:05.000Z"

func TestImportFrom9router(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "data.sqlite")
	ldb, err := sql.Open("sqlite", "file:"+legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := ldb.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(legacySchema)
	exec(`INSERT INTO settings VALUES (1, ?)`, `{"requireApiKey":false,"fallbackStrategy":"round-robin","stickyRoundRobinLimit":5,
	  "comboStrategy":"fallback","comboStrategies":{"main":{"fallbackStrategy":"fusion","judgeModel":"openai/gpt-4o"},
	  "pick":{"fallbackStrategy":"smart","routerModel":"groq/llama"}},"cloudEnabled":true,"providerThinking":{"openai-compatible-chat-abc":{"mode":"none"}}}`)
	exec(`INSERT INTO providerNodes VALUES ('openai-compatible-chat-abc','openai-compatible','My Local',?,?,?)`,
		`{"prefix":"local","apiType":"chat","baseUrl":"http://127.0.0.1:8080/v1"}`, ts, ts)
	exec(`INSERT INTO providerNodes VALUES ('custom-embedding-x','custom-embedding','Emb',?,?,?)`, `{"prefix":"emb","baseUrl":"http://x"}`, ts, ts)
	exec(`INSERT INTO providerConnections VALUES ('c1','openai','apikey','main',NULL,1,1,?,?,?)`,
		`{"apiKey":"sk-real","modelLock_gpt-4o":"2099-01-01T00:00:00Z","testStatus":"active"}`, ts, ts)
	exec(`INSERT INTO providerConnections VALUES ('c2','openai-compatible-chat-abc','apikey',NULL,'me@x.y',2,0,?,?,?)`,
		`{"apiKey":"local-key"}`, ts, ts)
	exec(`INSERT INTO providerConnections VALUES ('c3','codex','oauth',NULL,NULL,1,1,?,?,?)`,
		`{"accessToken":"at","refreshToken":"rt","expiresAt":"2030-01-01T00:00:00Z","providerSpecificData":{"chatgptAccountId":"acc-9"}}`, ts, ts)
	exec(`CREATE TABLE proxyPools (id TEXT PRIMARY KEY, isActive INTEGER DEFAULT 1, testStatus TEXT, data TEXT NOT NULL, createdAt TEXT NOT NULL, updatedAt TEXT NOT NULL)`)
	exec(`INSERT INTO proxyPools VALUES ('p1',0,'error',?,?,?)`,
		`{"name":"kantor","proxyUrl":"http://u:p@h:8080/","noProxy":"localhost","type":"http","strictProxy":true,"lastError":"boom","lastTestedAt":"2026-01-02T03:04:05.000Z"}`, ts, ts)
	exec(`INSERT INTO proxyPools VALUES ('p2',1,NULL,?,?,?)`, `{"name":"relay","proxyUrl":"https://r.vercel.app","type":"vercel"}`, ts, "2026-01-02T03:04:05.120Z")
	exec(`INSERT INTO proxyPools VALUES ('p4',1,NULL,?,?,?)`, `{"name":"baru","proxyUrl":"h:1"}`, ts, "2026-01-02T03:04:05.125Z")
	exec(`INSERT INTO proxyPools VALUES ('p3',1,NULL,'{"name":"kosong"}',?,?)`, ts, ts)
	for id, pool := range map[string]string{"c4": "p1", "c5": "gone"} {
		exec(`INSERT INTO providerConnections VALUES (?,'openai','apikey',?,NULL,3,1,?,?,?)`, id, id,
			`{"apiKey":"k","providerSpecificData":{"chatgptAccountId":"","proxyPoolId":"`+pool+`"}}`, ts, ts)
	}
	exec(`INSERT INTO combos VALUES ('k1','main',NULL,'["openai/gpt-4o","local/qwen"]',?,?)`, ts, ts)
	exec(`INSERT INTO combos VALUES ('k2','pick',NULL,'["openai/gpt-4o","local/qwen"]',?,?)`, ts, ts)
	exec(`INSERT INTO kv VALUES ('modelAliases','fast','"openai-compatible-chat-abc/qwen"')`)
	exec(`INSERT INTO kv VALUES ('mitmAlias','kiro','{"z":"openai/a","auto":"openai/b"}')`)
	exec(`INSERT INTO kv VALUES ('pricing','openai','{"gpt-4o":{"input":2.5,"output":10,"cached":1.25}}')`)
	exec(`INSERT INTO kv VALUES ('customModels','openai-compatible-chat-abc|qwen|llm','{"providerAlias":"openai-compatible-chat-abc","id":"qwen","type":"llm","name":"Qwen","caps":{"vision":true}}')`)
	exec(`INSERT INTO kv VALUES ('customModels','openai|my-stt|stt','{"providerAlias":"openai","id":"my-stt","type":"stt","transport":"openai","upstreamModelId":"whisper-1"}')`)
	exec(`INSERT INTO kv VALUES ('customModels','openai-compatible-chat-gone|x|llm','{"providerAlias":"openai-compatible-chat-gone","id":"x","type":"llm"}')`)
	exec(`INSERT INTO kv VALUES ('disabledModels','openai','["gpt-4","o1"]')`)
	exec(`INSERT INTO kv VALUES ('disabledModels','openai-compatible-chat-abc','["qwen-old"]')`)
	exec(`INSERT INTO apiKeys (id,key,name,machineId,isActive,createdAt,accessRestricted,accessAllow) VALUES
	  ('a1','sk-m-k-crc','cli','m',1,?,1,'["main","openai-compatible-chat-abc/qwen"]')`, ts)
	exec(`CREATE TABLE usageHistory (id INTEGER PRIMARY KEY AUTOINCREMENT, timestamp TEXT NOT NULL, provider TEXT, model TEXT, connectionId TEXT,
	  apiKey TEXT, endpoint TEXT, promptTokens INTEGER DEFAULT 0, completionTokens INTEGER DEFAULT 0, cost REAL DEFAULT 0, status TEXT, tokens TEXT, meta TEXT)`)
	for _, key := range []any{"sk-m-k-crc", "sk-deleted", nil} {
		exec(`INSERT INTO usageHistory (timestamp,provider,model,connectionId,apiKey,endpoint,promptTokens,completionTokens,cost,status,tokens)
		  VALUES (?,'openai-compatible-chat-abc','qwen','c2',?,'/v1/chat/completions',100,20,0.5,'ok','{"cached_tokens":40,"cache_creation_input_tokens":10}')`, ts, key)
	}
	exec(`INSERT INTO usageHistory (timestamp,provider,model) VALUES ('garbage','openai','x')`)
	ldb.Close()

	db, err := sqlite.Open(ctx, filepath.Join(dir, "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conns, combos, aliases := &sqlite.ConnectionRepo{DB: db}, &sqlite.ComboRepo{DB: db}, &sqlite.AliasRepo{DB: db}
	keys, nodes, st, pricing := &sqlite.APIKeyRepo{DB: db}, &sqlite.NodeRepo{DB: db}, &sqlite.SettingsRepo{DB: db}, &sqlite.PricingRepo{DB: db}
	usageRepo, pools := &sqlite.UsageRepo{DB: db}, &sqlite.ProxyPoolRepo{DB: db}
	im := &migration.Importer{
		Usage: usageRepo,
		Source: &legacy9router.Reader{Path: legacyPath, KnownProvider: func(id string) bool { return id == "openai" },
			Options: func(provider string, custom bool, data map[string]any) (map[string]string, []string) {
				psd, _ := data["providerSpecificData"].(map[string]any)
				if psd == nil {
					return nil, nil
				}
				pool, _ := psd["proxyPoolId"].(string)
				return map[string]string{"account": psd["chatgptAccountId"].(string), "proxyPoolId": pool}, nil
			}},
		Models:   &sqlite.ModelPrefsRepo{DB: db},
		Settings: st, Nodes: nodes, ProxyPools: pools, Connections: conns, Combos: combos, Aliases: aliases, Keys: keys, Pricing: pricing,
		MITMAliases: &sqlite.MITMAliasRepo{DB: db},
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	rep, err := im.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Settings || rep.Nodes != 2 || rep.Connections != 5 || rep.ProxyPools != 3 || rep.Combos != 2 || rep.Aliases != 1 || rep.Keys != 1 || rep.Pricing != 1 || rep.Custom != 2 || rep.Disabled != 3 || rep.Usage != 3 {
		t.Fatalf("report: %+v", rep)
	}
	if len(rep.Warnings) != 5 { // codex provider, pool without URL, connection of a deleted pool, model of a deleted node, unreadable usage
		t.Fatalf("warnings: %v", rep.Warnings)
	}

	s, _ := st.Get(ctx)
	if s.RequireAPIKey || s.AccountStrategy != routing.RoundRobin || s.StickyRoundRobinLimit != 5 {
		t.Fatalf("settings: %+v", s)
	}
	c2, _ := conns.Get(ctx, "c2")
	if c2.Provider != "local" || c2.Active || c2.Name != "me@x.y" || c2.APIKey != "local-key" {
		t.Fatalf("node connection must be re-keyed by prefix: %+v", c2)
	}
	c1, _ := conns.Get(ctx, "c1")
	if len(c1.Locks) != 0 {
		t.Fatal("transient model locks must not be imported")
	}
	c3, _ := conns.Get(ctx, "c3")
	if c3.AuthType != "oauth" || c3.RefreshToken != "rt" || c3.ExpiresAt == nil {
		t.Fatalf("oauth connection: %+v", c3)
	}
	main, _ := combos.GetByName(ctx, "main")
	if main.Strategy != routing.ComboFusion || main.Config.JudgeModel != "openai/gpt-4o" {
		t.Fatalf("combo config: %+v", main)
	}
	pick, _ := combos.GetByName(ctx, "pick")
	if pick.Strategy != routing.ComboSmart || pick.Config.RouterModel != "groq/llama" {
		t.Fatalf("smart combo: %+v", pick)
	}
	if target, _ := aliases.Get(ctx, "fast"); target != "local/qwen" {
		t.Fatalf("alias must be rewritten to prefix: %q", target)
	}
	if m, _ := (&sqlite.MITMAliasRepo{DB: db}).MITMAliases(ctx); string(m["kiro"]) != `{"z":"openai/a","auto":"openai/b"}` {
		t.Fatalf("MITM aliases (key order matters): %s", m)
	}
	k, _ := keys.GetByKey(ctx, "sk-m-k-crc")
	if !k.Restricted || k.Allow[1] != "local/qwen" {
		t.Fatalf("key: %+v", k)
	}
	if p, ok, _ := pricing.Get(ctx, "openai", "gpt-4o"); !ok || p.CacheRead != 1.25 {
		t.Fatalf("pricing: %+v", p)
	}

	if s.ProviderThinking["local"].Mode != "none" {
		t.Fatalf("node settings must be re-keyed by prefix: %+v", s.ProviderThinking)
	}
	if c3.Options["account"] != "acc-9" {
		t.Fatalf("provider settings of a connection: %v", c3.Options)
	}
	if n, _ := nodes.Get(ctx, "custom-embedding-x"); !n.Embedding() || n.Prefix != "emb" {
		t.Fatalf("embedding node: %+v", n)
	}

	p1, err := pools.Get(ctx, "p1")
	if err != nil || p1.Name != "kantor" || p1.ProxyURL != "http://u:p@h:8080/" || p1.NoProxy != "localhost" || p1.Active || !p1.Strict ||
		p1.TestStatus != "error" || p1.LastError != "boom" || p1.LastTestedAt == nil || p1.UpdatedAt.Year() != 2026 {
		t.Fatalf("pool: %+v %v", p1, err)
	}
	c4, _ := conns.Get(ctx, "c4")
	c5, _ := conns.Get(ctx, "c5")
	if c4.Options["proxyPoolId"] != "p1" || c5.Options["proxyPoolId"] != "" {
		t.Fatalf("pool of a connection: %v %v", c4.Options, c5.Options)
	}
	if ps, _ := pools.List(ctx); len(ps) != 3 || ps[0].ID != "p4" || ps[1].ID != "p2" || ps[2].ID != "p1" { // newest first
		t.Fatalf("pool order: %v", ps)
	}
	p2, _ := pools.Get(ctx, "p2")
	if p2.Type != "vercel" || !p2.Active || p2.TestStatus != "unknown" {
		t.Fatalf("relay pool: %+v", p2)
	}
	p2.RelaySecret = "0123456789abcdef0123456789abcdef" // added here; must survive a second import
	if err := pools.Save(ctx, p2); err != nil {
		t.Fatal(err)
	}

	// Idempotent: a second run upserts without errors or duplicates.
	kept, err := keys.Get(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	kept.Dashboard = true
	if err := keys.Save(ctx, kept); err != nil {
		t.Fatal(err)
	}
	if rep, err = im.Run(ctx); err != nil || rep.Usage != 0 {
		t.Fatalf("second run: %v, %d usage records added again", err, rep.Usage)
	}
	if k, _ := keys.Get(ctx, "a1"); k == nil || !k.Dashboard {
		t.Fatal("importing again takes the sign-in permission away")
	}
	if p2, _ = pools.Get(ctx, "p2"); p2.RelaySecret == "" {
		t.Fatal("a second import removed the relay secret")
	}
	groups, _ := usageRepo.Totals(ctx, port.UsageFilter{})
	owners := map[string]bool{}
	for _, g := range groups {
		owners[g.APIKeyID] = true
		if g.Requests != 1 || g.Provider != "local" || g.Tokens.Input() != 100 || g.Tokens.CacheRead != 40 || g.Tokens.CacheWrite != 10 || g.Cost != 0.5 || g.LastUsed.Year() != 2026 {
			t.Fatalf("usage: %+v", g)
		}
	}
	// One known key, one deleted key (kept apart, never stored), one without.
	if len(owners) != 3 || !owners["a1"] || !owners[""] || owners["sk-deleted"] {
		t.Fatalf("usage by key: %v", owners)
	}
	all, _ := conns.List(ctx)
	if len(all) != 5 {
		t.Fatalf("duplicates after re-import: %d", len(all))
	}
	prefs := &sqlite.ModelPrefsRepo{DB: db}
	custom, _ := prefs.CustomModels(ctx)
	if len(custom) != 2 || custom[0].Provider != "local" || custom[0].ID != "qwen" || !custom[0].Caps["vision"] || custom[1].Upstream != "whisper-1" {
		t.Fatalf("custom models: %+v", custom)
	}
	disabled, _ := prefs.Disabled(ctx)
	if len(disabled["openai"]) != 2 || len(disabled["local"]) != 1 {
		t.Fatalf("disabled models: %v", disabled)
	}
}
