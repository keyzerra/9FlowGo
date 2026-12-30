package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/inbound/cli"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/configfs"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
	"github.com/keyzerra/9FlowGo/internal/application/doctor"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

func doctorService(home string) *clitools.Service {
	return &clitools.Service{Env: clitools.Env{Home: home, XDGConfigHome: filepath.Join(home, ".config"), GOOS: "linux"}, Files: configfs.Files{}}
}

func report(t *testing.T, cfg config, svc *clitools.Service) string {
	t.Helper()
	var out bytes.Buffer
	if err := cli.PrintFindings(&out, doctor.Examine(gatherFacts(cfg, svc, false)), false, false); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestDoctorLooksOnly(t *testing.T) {
	ctx, home := context.Background(), t.TempDir()
	cfg := config{Addr: "127.0.0.1:0", DataDir: filepath.Join(home, "my data")}
	svc := doctorService(home)

	if got := report(t, cfg, svc); !strings.Contains(got, "has not been started here") {
		t.Errorf("new computer:\n%s", got)
	}
	if _, err := os.Stat(cfg.DataDir); !os.IsNotExist(err) {
		t.Fatal("it created the data folder")
	}

	a, err := openApp(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	c, _ := connection.New("c1", "groq", "Mine", connection.AuthAPIKey, 1, "gsk", now)
	cb, _ := combo.New("k1", "mixed", []string{"groq/x", "deepseek/y", "oc/z"}, "", now)
	for _, err := range []error{a.conns.Save(ctx, c), a.combos.Save(ctx, cb),
		a.keys.Save(ctx, &access.APIKey{ID: "1", Key: "sk-0123456789abcdef", Name: "k", Active: true, CreatedAt: now})} {
		if err != nil {
			t.Fatal(err)
		}
	}
	a.db.Close()

	path := filepath.Join(cfg.DataDir, "router.db")
	before, _ := os.ReadFile(path)
	files, _ := os.ReadDir(cfg.DataDir)
	got := report(t, cfg, svc)
	for _, want := range []string{"is sound", "1 account of 1 provider ready", "mixed skips deepseek/y: no account for it"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	after, _ := os.ReadFile(path)
	if left, _ := os.ReadDir(cfg.DataDir); sha256.Sum256(before) != sha256.Sum256(after) || len(left) != len(files) {
		t.Error("it changed the data folder")
	}

	if err := os.WriteFile(path, append([]byte("no database"), before[11:]...), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := report(t, cfg, svc); !strings.Contains(got, "problem  The database cannot be read") {
		t.Errorf("damaged database:\n%s", got)
	}
}

func TestDoctorFindsTheGateway(t *testing.T) {
	home := t.TempDir()
	ours := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"app":"9flow-go"}`))
		case "/api/auth/status":
			_, _ = w.Write([]byte(`{"usingDefaultPassword":true}`))
		}
	}))
	defer ours.Close()
	addr := strings.TrimPrefix(ours.URL, "http://")
	svc := doctorService(home)
	var out bytes.Buffer
	if err := cli.Connect([]string{"http://127.0.0.1:1", "--api-key", "sk-abcdefghijkl", "--tools", "codex", "--model", "groq/x"}, svc, &out); err != nil {
		t.Fatal(err)
	}
	got := report(t, config{Addr: addr, DataDir: home}, svc)
	for _, want := range []string{"It runs at " + ours.URL, "still has its first password", "looks for 9FlowGo at http://127.0.0.1:1, but it runs at " + ours.URL} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}

	// The gateway of this folder may run on another port than the usual one.
	r, _ := newRunFile(addr)
	if err := r.write(home); err != nil {
		t.Fatal(err)
	}
	if got := report(t, config{Addr: "127.0.0.1:2", DataDir: home}, svc); !strings.Contains(got, "It runs at "+ours.URL) {
		t.Errorf("run file:\n%s", got)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { // a program that answers something else
		_ = http.Serve(ln, http.NotFoundHandler())
	}()
	if got := report(t, config{Addr: ln.Addr().String(), DataDir: t.TempDir()}, svc); !strings.Contains(got, "problem  Another program uses the address") {
		t.Errorf("port taken:\n%s", got)
	}
}
