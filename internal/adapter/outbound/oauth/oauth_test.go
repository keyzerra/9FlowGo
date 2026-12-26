package oauth

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClassifyOAuthRefreshError(t *testing.T) {
	code, desc, permanent := classifyOAuthRefreshError(`{"error":"invalid_grant","error_description":"refresh token expired"}`, 400)
	if code != "invalid_grant" || desc == "" || !permanent {
		t.Fatalf("invalid_grant: code=%q desc=%q permanent=%v", code, desc, permanent)
	}
	_, _, permanent = classifyOAuthRefreshError(`{"error":"temporarily_unavailable"}`, 503)
	if permanent {
		t.Fatal("temporary error marked permanent")
	}
}

func TestBuildKimiHeaders(t *testing.T) {
	h := buildKimiHeaders("  device 123  ")
	if h["X-Msh-Device-Id"] != "device 123" {
		t.Fatalf("device id not edge-trimmed: %q", h["X-Msh-Device-Id"])
	}
	if h["X-Msh-Version"] == "" || h["X-Msh-Platform"] != "9router" {
		t.Fatalf("bad kimi headers: %#v", h)
	}
	if id, _ := buildKimiHeaders("")["X-Msh-Device-Id"]; !strings.HasPrefix(id, "kimi-") {
		t.Fatalf("blank device id not synthesized: %q", id)
	}
}

func TestResultFromTokenMap(t *testing.T) {
	res := resultFromTokenMap(map[string]any{"access_token": "at", "refresh_token": "rt", "expires_in": float64(3600), "id_token": "idt"}, "old")
	if res == nil || res.Creds.AccessToken != "at" || res.Creds.RefreshToken != "rt" || res.Creds.IDToken != "idt" {
		t.Fatalf("bad result: %#v", res)
	}
	if !res.Creds.HasExpiresAt || res.Creds.ExpiresIn != 3600 {
		t.Fatalf("expiry not parsed: %#v", res.Creds)
	}
	// Old refresh token preserved when the response omits a new one.
	if res2 := resultFromTokenMap(map[string]any{"access_token": "at2"}, "oldrt"); res2.Creds.RefreshToken != "oldrt" {
		t.Fatalf("old refresh not preserved: %#v", res2.Creds)
	}
}

func TestDedupSingleFlight(t *testing.T) {
	c := newDedupCache()
	now := time.Now()
	var calls atomic.Int32
	key := "xai:tok"
	done := make(chan *RefreshResult, 2)
	run := func() {
		done <- c.Do(key, func() *RefreshResult {
			calls.Add(1)
			time.Sleep(20 * time.Millisecond)
			return &RefreshResult{Creds: CredentialOps{AccessToken: "at"}}
		}, func() time.Time { return now })
	}
	go run()
	go run()
	r1 := <-done
	r2 := <-done
	if calls.Load() != 1 {
		t.Fatalf("expected 1 in-flight call, got %d", calls.Load())
	}
	if r1.Creds.AccessToken != "at" || r2.Creds.AccessToken != "at" {
		t.Fatalf("results not shared: %#v %#v", r1, r2)
	}
	// Within TTL, a later call reuses the settled result without re-executing.
	c.Do(key, func() *RefreshResult { calls.Add(1); return nil }, func() time.Time { return now })
	if calls.Load() != 1 {
		t.Fatalf("TTL cache not honored: calls=%d", calls.Load())
	}
}

func TestMergeRefreshedCredentials(t *testing.T) {
	now := time.Now()
	cur := CredentialOps{AccessToken: "old", RefreshToken: "rt", HasExpiresAt: true, ExpiresAt: now.Add(time.Minute)}
	res := CredentialOps{AccessToken: "new", ExpiresIn: 300}
	merged := mergeRefreshedCredentials("claude", cur, res, now)
	if merged.AccessToken != "new" || merged.RefreshToken != "rt" {
		t.Fatalf("merge wrong: %#v", merged)
	}
	if !merged.HasExpiresAt || merged.ExpiresAt != now.Add(300*time.Second) {
		t.Fatalf("expiry not recomputed: %#v", merged)
	}
	if !merged.HasLastRefreshAt {
		t.Fatal("lastRefreshAt not stamped")
	}
}
