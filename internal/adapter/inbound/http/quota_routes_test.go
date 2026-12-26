package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// fakeQuota answers with usage once it is set and records what was asked.
type fakeQuota struct {
	mu    sync.Mutex
	usage map[string]any
	asked []port.QuotaRequest
	spent []string
}

func (f *fakeQuota) Supports(string) bool { return f.usage != nil }

func (f *fakeQuota) Fetch(_ context.Context, q port.QuotaRequest) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, q)
	return f.usage, nil
}

func (f *fakeQuota) ClaudeReset(_ context.Context, q port.QuotaRequest, grant, id string) (map[string]any, error) {
	if grant != "g1" {
		return map[string]any{"ok": false, "status": 200, "result": "denied", "reason": "cooldown", "message": nil}, nil
	}
	f.spent = append(f.spent, id)
	return map[string]any{"ok": true, "status": 200, "result": "reset"}, nil
}

func (f *fakeQuota) CodexCredits(context.Context, port.QuotaRequest) (map[string]any, error) {
	return map[string]any{"availableCount": 1, "credits": []any{}}, nil
}

func (f *fakeQuota) CodexConsume(_ context.Context, _ port.QuotaRequest, id string) (port.CodexRedeem, error) {
	f.spent = append(f.spent, id)
	if len(f.spent) > 1 {
		return port.CodexRedeem{Status: 200, Code: "no_credit", NoCredit: true}, nil
	}
	return port.CodexRedeem{Status: 200, Code: "reset", OK: true, WindowsReset: 2}, nil
}

// limited stores an account that a 429 locked for a day.
func (h *harness) limited(id, provider, model string) {
	h.t.Helper()
	now := time.Now()
	c, err := connection.NewOAuth(id, provider, id, connection.Tokens{AccessToken: "tok-" + id}, now)
	if err == nil {
		c.CoolDown(model, now.Add(24*time.Hour), 1, 429, "limit reached", now)
		err = h.conns.Save(context.Background(), c)
	}
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) locks(id string) int {
	h.t.Helper()
	c, err := h.conns.Get(context.Background(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return len(c.Locks)
}

func TestQuotaReadUnlocksAnAccount(t *testing.T) {
	h := newHarness(t)
	h.limited("c1", "claude", "claude-opus-5")
	h.limited("c2", "claude", "claude-opus-5")
	window := map[string]any{"used": 100, "total": 100}
	h.quota.usage = map[string]any{"plan": "Claude Code", "quotas": map[string]any{"session (5h)": window}}
	h.mustAdmin("GET", "/api/usage/c1", nil, 200)
	if h.locks("c1") != 1 {
		t.Fatal("a spent account must stay locked")
	}
	window["used"] = 3
	h.mustAdmin("GET", "/api/usage/c1", nil, 200)
	if h.locks("c1") != 0 || h.locks("c2") != 1 {
		t.Fatal("only the account that was read is unlocked")
	}
	if !h.quota.asked[0].Force || h.quota.asked[0].AccessToken != "tok-c1" {
		t.Fatalf("a locked account needs a fresh read: %+v", h.quota.asked[0])
	}
	h.mustAdmin("GET", "/api/usage/nope", nil, 404)
}

func TestQuotaResets(t *testing.T) {
	h := newHarness(t)
	h.quota.usage = map[string]any{}
	h.limited("cl", "claude", "m")
	h.limited("cx", "codex", "m")

	out := h.mustAdmin("POST", "/api/usage/cl/claude-reset", map[string]any{"grantId": "other"}, 409)
	if out["message"] != "Reset not applied: cooldown" || h.locks("cl") != 1 {
		t.Fatalf("refused reset: %v", out)
	}
	h.mustAdmin("POST", "/api/usage/cl/claude-reset", map[string]any{"grantId": "g1"}, 200)
	if h.locks("cl") != 0 {
		t.Fatal("a reset frees the account")
	}
	h.mustAdmin("POST", "/api/usage/cx/claude-reset", map[string]any{"grantId": "g1"}, 400)
	h.mustAdmin("GET", "/api/usage/cl/codex-reset-credits", nil, 400)
	if c := h.mustAdmin("GET", "/api/usage/cx/codex-reset-credits", nil, 200); c["availableCount"] != float64(1) {
		t.Fatalf("credits: %v", c)
	}
	h.quota.spent = nil
	out = h.mustAdmin("POST", "/api/usage/cx/codex-reset-credits", nil, 200)
	if out["reset"] != true || out["redeemRequestId"] != h.quota.spent[0] || h.locks("cx") != 0 {
		t.Fatalf("redeem: %v", out)
	}
	if out = h.mustAdmin("POST", "/api/usage/cx/codex-reset-credits", nil, 409); out["code"] != "no_credit" {
		t.Fatalf("no credit: %v", out)
	}
}

// A limit reset in the vendor's own app must not leave the account locked
// until the old deadline.
func TestChatNoticesAnEarlyReset(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"back"},"finish_reason":"stop"}]}`))
	}))
	defer up.Close()
	h := newHarnessWith(t, catalogadapter.NewStatic([]catalog.Provider{{ID: "codex", Format: shared.FormatOpenAI,
		Auth: catalog.AuthBearer, BaseURL: up.URL + "/v1/chat/completions"}}))
	key := h.mustAdmin("POST", "/api/keys", map[string]any{"name": "cli"}, 201)["key"].(string)
	h.limited("cx", "codex", "m")

	h.quota.usage = map[string]any{"limitReached": true, "quotas": map[string]any{}}
	if resp, _ := h.chat(key, "codex/m", "hi", nil); resp.StatusCode != 503 {
		t.Fatalf("still limited: %d", resp.StatusCode)
	}
	h.chat(key, "codex/m", "hi", nil)
	if n := len(h.quota.asked); n != 1 {
		t.Fatalf("asked %d times in a row, want one probe", n)
	}
	h.limited("cy", "codex", "m") // another account, not probed yet
	h.quota.usage = map[string]any{"limitReached": false, "quotas": map[string]any{}}
	if resp, b := h.chat(key, "codex/m", "hi", nil); resp.StatusCode != 200 || !strings.Contains(string(b), "back") {
		t.Fatalf("after the reset: %d %s", resp.StatusCode, b)
	}
}
