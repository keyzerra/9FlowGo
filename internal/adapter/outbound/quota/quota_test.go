package quota

import (
	"context"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func fetcher(t *testing.T, h http.HandlerFunc) *Fetcher {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	urls := map[string]string{}
	for k := range defaultURLs {
		urls[k] = srv.URL + "/" + k
	}
	return &Fetcher{Client: srv.Client(), URLs: urls, Now: func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }}
}

func TestGLM(t *testing.T) {
	f := fetcher(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k1" {
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, `{"data":{"level":"PRO","limits":[{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":40,"nextResetTime":1767225600000},{"type":"OTHER"}]}}`)
	})
	out, _ := f.Fetch(context.Background(), port.QuotaRequest{Provider: "glm", APIKey: "k1"})
	q := out["quotas"].(map[string]any)["Session (5h)"].(map[string]any)
	if out["plan"] != "Pro" || q["remainingPercentage"] != 60.0 {
		t.Fatalf("%v", out)
	}
	out, _ = f.Fetch(context.Background(), port.QuotaRequest{Provider: "glm", APIKey: "bad"})
	if !strings.Contains(out["message"].(string), "invalid") {
		t.Fatalf("%v", out)
	}
}

func TestMiniMaxFallsBackAndCountsRemaining(t *testing.T) {
	f := fetcher(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".1") {
			w.WriteHeader(404)
			return
		}
		io.WriteString(w, `{"base_resp":{"status_code":0},"model_remains":[{"model_name":"MiniMax-M*","current_interval_total_count":100,"current_interval_usage_count":30,"remains_time":60000}]}`)
	})
	f.URLs["minimax.2"] += "/coding_plan/remains"
	out, _ := f.Fetch(context.Background(), port.QuotaRequest{Provider: "minimax", APIKey: "k"})
	q, ok := out["quotas"].(map[string]any)["M-series (5h)"].(map[string]any)
	if !ok || q["used"] != 70.0 || q["remainingPercentage"] != 30.0 {
		t.Fatalf("%v", out)
	}
}

func TestGroqHeaders(t *testing.T) {
	f := fetcher(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-ratelimit-limit-requests", "1000")
		w.Header().Set("x-ratelimit-remaining-requests", "990")
		w.Header().Set("x-ratelimit-reset-requests", "1m30s")
		io.WriteString(w, `{}`)
	})
	out, _ := f.Fetch(context.Background(), port.QuotaRequest{Provider: "groq", APIKey: "k"})
	q := out["quotas"].(map[string]any)["Requests"].(map[string]any)
	if q["used"] != 10.0 || q["resetAt"] != "2026-01-01T00:01:30Z" {
		t.Fatalf("%v", out)
	}
}

func TestErrorMessageRedactsKey(t *testing.T) {
	f := fetcher(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		io.WriteString(w, "bad key sk-secret-123")
	})
	out, _ := f.Fetch(context.Background(), port.QuotaRequest{Provider: "deepseek", APIKey: "sk-secret-123"})
	if m := out["message"].(string); strings.Contains(m, "sk-secret-123") || !strings.Contains(m, "500") {
		t.Fatalf("%q", m)
	}
	if !f.Supports("claude") || !f.Supports("openrouter") {
		t.Fatal("supports")
	}
}

func TestKimiUsesXAPIKey(t *testing.T) {
	f := fetcher(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "km" || r.Header.Get("Authorization") != "" {
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, `{"usage":{"limit":100,"used":25},"user":{"membership":{"level":"LEVEL_ADVANCED"}}}`)
	})
	out, _ := f.Fetch(context.Background(), port.QuotaRequest{Provider: "kimi", APIKey: "km"})
	if out["plan"] != "Allegro" || out["quotas"].(map[string]any)["Weekly"].(map[string]any)["remainingPercentage"] != 75.0 {
		t.Fatalf("%v", out)
	}
}

func TestOpenCodeGoZen(t *testing.T) {
	f := fetcher(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer ok":
			io.WriteString(w, `{"usage":{"rolling":{"percent":25,"resetsAt":1767225600},"weekly":{"percent":"150"},"monthly":{"percent":"x"}}}`)
		case "Bearer nosub":
			w.WriteHeader(403)
			io.WriteString(w, `{"error":{"type":"EntitlementError"}}`)
		default:
			w.WriteHeader(401)
		}
	})
	out, _ := f.Fetch(context.Background(), port.QuotaRequest{Provider: "opencode-go", APIKey: "ok"})
	q := out["quotas"].(map[string]any)
	if out["plan"] != "OpenCode Go" || q["Rolling"].(map[string]any)["remainingPercentage"] != 75.0 ||
		q["Weekly"].(map[string]any)["used"] != 100.0 || q["Monthly"] != nil {
		t.Fatalf("%v", out)
	}
	out, _ = f.Fetch(context.Background(), port.QuotaRequest{Provider: "opencode-zen", APIKey: "nosub"})
	if out["message"] != "OpenCode Zen billing required for this API key." {
		t.Fatalf("%v", out)
	}
	out, _ = f.Fetch(context.Background(), port.QuotaRequest{Provider: "opencode-go", APIKey: "bad"})
	if out["message"] != "OpenCode Go authentication failed. Check the API key." {
		t.Fatalf("%v", out)
	}
}

func TestOpenDesign(t *testing.T) {
	f := fetcher(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer vela_ctrl_x" {
			w.WriteHeader(401)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/workspaces"):
			io.WriteString(w, `{"items":[{"workspaceId":"ws1"}]}`)
		case strings.HasSuffix(r.URL.Path, "/billing/preflight"):
			if r.Header.Get("x-vela-workspace-id") != "ws1" {
				w.WriteHeader(400)
				return
			}
			io.WriteString(w, `{"workspaceId":"ws1","codingPlan":{"windows":[{"durationSeconds":18000,"usedCredits":"250","limitCredits":"1000","resetsAt":"2026-01-01T05:00:00Z"},{"durationSeconds":604800,"usedCredits":2000,"limitCredits":1000}]}}`)
		case strings.HasSuffix(r.URL.Path, "/wallet/balance"):
			io.WriteString(w, `{"workspaceId":"ws1","balanceUsd":"12.345"}`)
		}
	})
	if !f.Supports("opendesign-go") {
		t.Fatal("opendesign-go must be supported")
	}
	out, _ := f.Fetch(context.Background(), port.QuotaRequest{Provider: "opendesign-go", APIKey: "sk-amr-runtime", Options: nil})
	if !strings.Contains(out["message"].(string), "control key not configured") {
		t.Fatalf("%v", out)
	}
	out, _ = f.Fetch(context.Background(), port.QuotaRequest{Provider: "opendesign-go", APIKey: "", Options: map[string]string{"opendesignControlKey": "vela_ctrl_x"}})
	q, _ := out["quotas"].(map[string]any)
	if q == nil {
		t.Fatalf("%v", out)
	}
	s, w, b := q["Session (5h)"].(map[string]any), q["Weekly (7d)"].(map[string]any), q["Balance ($)"].(map[string]any)
	if s["remainingPercentage"] != 75.0 || w["remainingPercentage"] != 0.0 || b["total"] != 12.35 || b["unit"] != "USD" {
		t.Fatalf("%v", out)
	}
}
