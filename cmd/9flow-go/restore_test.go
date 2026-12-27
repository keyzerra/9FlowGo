package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/sqlite"
	"github.com/keyzerra/9FlowGo/internal/domain/auth"
)

// A backup file downloaded from 9router's settings page restores here.
func TestRestore9routerBackup(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, err := openApp(ctx, config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	hash, _ := bcrypt.GenerateFromPassword([]byte("lama"), 4)
	file := `{"settings":{"requireLogin":false,"password":"` + string(hash) + `","authMode":"both","ssoType":"saml","samlEntryPoint":"https://i/s","samlCert":"C",
	  "stickyRoundRobinLimit":9,"enableObservability":true},
	 "providerConnections":[{"id":"c1","provider":"openai","authType":"apikey","name":"n","priority":1,"isActive":false,"apiKey":"sk-1","providerSpecificData":{"proxyPoolId":"p1"}}],
	 "providerNodes":[{"id":"openai-compatible-chat-x","type":"openai-compatible","name":"N","prefix":"nn","apiType":"chat","baseUrl":"http://x/v1"}],
	 "proxyPools":[{"id":"p1","isActive":true,"name":"pool","proxyUrl":"http://h:1","type":"http"}],
	 "apiKeys":[{"id":"k1","key":"sk-abc","name":"key","isActive":true,"access":{"restricted":true,"allow":["nn/m"]}}],
	 "combos":[{"id":"o1","name":"cc","models":["nn/m"]}],"modelAliases":{"al":"nn/m"},"customModels":[{"providerAlias":"openai","id":"mm","type":"llm"}],
	 "mitmAlias":{},"pricing":{"openai":{"gpt":{"input":1}}}}`
	load := func(s string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	restore := a.restore9router(dir, log)
	if rep, err := restore(ctx, load(file)); err != nil {
		t.Fatalf("%+v %v", rep, err)
	}
	check := func() {
		t.Helper()
		c, _ := (&sqlite.AuthConfigRepo{DB: a.db}).Get(ctx)
		if !auth.VerifyPassword(c.PasswordHash, "lama") || !c.LoginOff || c.Mode != auth.ModeBoth || !c.SAMLEnabled() {
			t.Fatalf("login: %+v", c)
		}
		st, _ := a.settings.Get(ctx)
		if on, _ := st.DetailLog(); st.StickyRoundRobinLimit != 9 || !on {
			t.Fatalf("settings: %+v", st)
		}
		conn, err := a.conns.Get(ctx, "c1")
		if err != nil || conn.Active || conn.APIKey != "sk-1" || conn.Options["proxyPoolId"] != "p1" {
			t.Fatalf("connection: %+v %v", conn, err)
		}
		k, err := a.keys.GetByKey(ctx, "sk-abc")
		if err != nil || !k.Restricted || len(k.Allow) != 1 {
			t.Fatalf("key: %+v %v", k, err)
		}
		if _, err := a.combos.GetByName(ctx, "cc"); err != nil {
			t.Fatal(err)
		}
	}
	check()
	// A broken file changes nothing and leaves nothing behind.
	for _, bad := range []string{`{"apiKeys":[{"id":"k","key":"x","access":{"restricted":"yes"}}]}`, `{"combos":"x"}`, `{"providerConnections":[{"id":"z"}]}`} {
		if _, err := restore(ctx, load(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
		check()
	}
	if left, _ := os.ReadDir(dir); len(left) > 4 { // the database, its WAL files and the version seen
		t.Fatalf("temporary files left: %v", left)
	}
}
