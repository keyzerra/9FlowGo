package upstream

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// testdata/minimaxcode.json was produced by 9router's own code.
func TestMiniMaxCodeMatchesJS(t *testing.T) {
	raw, err := os.ReadFile("testdata/minimaxcode.json")
	if err != nil {
		t.Fatal(err)
	}
	var g struct {
		Thinking []struct {
			Format       shared.Format
			Model        string
			Body         map[string]any
			Thinking     any
			OutputConfig any `json:"output_config"`
		}
		Quota []struct {
			Status     int
			Body       string
			WantStatus int
			Want       string
		}
		Models []struct {
			Raw  any
			Want []any
		}
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	tr := translator.New()
	for _, c := range g.Thinking {
		client := deepCopyV(c.Body).(map[string]any)
		body, err := tr.TranslateRequest(c.Format, shared.FormatClaude, c.Model, c.Body, true)
		if err != nil {
			t.Fatal(err)
		}
		miniMaxCodeThinking(c.Model, client, body)
		if !reflect.DeepEqual(jsonRound(t, body["thinking"]), c.Thinking) || !reflect.DeepEqual(jsonRound(t, body["output_config"]), c.OutputConfig) {
			delete(client, "messages")
			t.Errorf("%s %s %v\n got %v %v\nwant %v %v", c.Format, c.Model, client, body["thinking"], body["output_config"], c.Thinking, c.OutputConfig)
		}
	}
	for _, c := range g.Quota {
		r := miniMaxQuotaResponse(&port.UpstreamResponse{Status: c.Status, Body: io.NopCloser(strings.NewReader(c.Body))})
		b, _ := io.ReadAll(r.Body)
		if r.Status != c.WantStatus || !reflect.DeepEqual(sseFrames(string(b)), sseFrames(c.Want)) {
			t.Errorf("quota %d %s: %d %s want %d %s", c.Status, c.Body, r.Status, b, c.WantStatus, c.Want)
		}
	}
	for i, c := range g.Models {
		got := parseMiniMaxCodeModels(c.Raw)
		if len(got) != len(c.Want) || len(got) > 0 && !reflect.DeepEqual(jsonRound(t, got), any(c.Want)) {
			t.Errorf("models %d: %v want %v", i, got, c.Want)
		}
	}
}

// fakeBroker is a desktop auth broker on a unix socket under dir.
func fakeBroker(t *testing.T, dir string, answer func(req map[string]any) any) {
	t.Helper()
	run := filepath.Join(dir, "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, "mcode-auth-lease-v1.cap"), []byte(strings.Repeat("c", 43)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(run, "mcode-auth-lease-v1.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var n uint32
			_ = binary.Read(c, binary.BigEndian, &n)
			b := make([]byte, n)
			_, _ = io.ReadFull(c, b)
			var req map[string]any
			_ = json.Unmarshal(b, &req)
			if v := answer(req); v != nil {
				out, _ := json.Marshal(v)
				_ = binary.Write(c, binary.BigEndian, uint32(len(out)))
				_, _ = c.Write(out)
			}
			c.Close()
		}
	}()
}

func TestMiniMaxCodeLease(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in broker listens on a unix socket, not a named pipe")
	}
	dir, err := os.MkdirTemp("", "mm") // short path: unix sockets cap it
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	var leases atomic.Int32
	fakeBroker(t, dir, func(req map[string]any) any {
		if req["capability"] != strings.Repeat("c", 43) || req["version"] != 1.0 {
			return map[string]any{"ok": false, "error": map[string]any{"code": "CAPABILITY_REJECTED"}}
		}
		if req["method"] == "status" {
			return map[string]any{"ok": true, "result": map[string]any{"status": "ready", "generation": 1}}
		}
		if req["minValidityMs"] != 300000.0 {
			t.Errorf("request %v", req)
		}
		tok := "old"
		if leases.Add(1) > 1 {
			tok = "new"
		}
		return map[string]any{"ok": true, "result": map[string]any{"accessToken": tok, "expiresAtMs": time.Now().Add(time.Hour).UnixMilli()}}
	})
	if st, err := MiniMaxLeaseStatus(context.Background(), dir); err != nil || st["status"] != "ready" {
		t.Fatalf("%v %v", st, err)
	}
	var le *LeaseError
	if err := CheckMiniMaxLease(context.Background(), t.TempDir()); !errors.As(err, &le) || le.Code != "BROKER_UNAVAILABLE" {
		t.Fatalf("no broker: %v", err)
	}
	if err := CheckMiniMaxLease(context.Background(), "relative"); LeaseErrorCode(err) != "INVALID_REQUEST" {
		t.Fatalf("relative dir: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mavis/api/v1/models" {
			if r.Header.Get("Authorization") != "" || r.URL.RawQuery != "region=cn&buildEnv=prod" {
				t.Errorf("models request %s %v", r.URL, r.Header)
			}
			io.WriteString(w, `{"providers":[{"providerId":"minimax","config":{"models":{"M":{"limit":{"context":7}}}}}]}`)
			return
		}
		if r.Header.Get("x-api-key") != "sk-xxx" || r.Header.Get("X-Mavis-Session-Id") == "" || r.Header.Get("X-Mavis-Timezone-Offset") == "" ||
			r.Header.Get("User-Agent") != "MiniMaxAgent" || r.Header.Get("anthropic-version") == "" {
			t.Errorf("headers %v", r.Header)
		}
		if r.Header.Get("Authorization") != "Bearer new" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Write(b)
	}))
	defer srv.Close()
	p := codeBuddyTestProvider(t, "minimax-code")
	p.BaseURL = srv.URL + "/mavis/api/v1/llm/v1/messages"
	e := NewHTTPExecutor(time.Second)
	psd, _ := json.Marshal(map[string]any{"mcodeDataDir": dir})
	call := port.UpstreamCall{Provider: p, Model: "MiniMax-M4", Lease: true, Body: []byte(`{"model":"MiniMax-M4(low)"}`),
		Options: map[string]string{connection.OAuthPSDOptionsKey: string(psd)}}
	for range 2 {
		if r, out := agDo(t, e, call); r.Status != 200 || !strings.Contains(out, `"model":"MiniMax-M4"`) {
			t.Fatalf("%d %s", r.Status, out)
		}
	}
	if leases.Load() != 2 { // one rejected, one cached for both calls
		t.Fatalf("%d leases", leases.Load())
	}
	call.Action = port.ActionListModels
	if _, out := agDo(t, e, call); out != `{"data":[{"contextLength":7,"id":"M","name":"M"}]}` {
		t.Fatalf("models %s", out)
	}
}
