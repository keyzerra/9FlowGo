package upstream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

type freepiFake struct {
	mu         sync.Mutex
	paths      []string
	last       http.Header
	lastAd     http.Header
	body       map[string]any
	chat       []func(w http.ResponseWriter)
	meta       string
	chatBodies []string
}

func (f *freepiFake) count(path string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.paths {
		if p == path {
			n++
		}
	}
	return n
}

func (f *freepiFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, r.URL.Path)
	switch r.URL.Path {
	case "/client-version":
		if f.meta != "" {
			io.WriteString(w, f.meta)
			return
		}
		io.WriteString(w, `{"min":"0.6.28","latest":"0.7.1","models":[{"id":"particle","display_name":"Particle-1","access":"free_unlimited"},{"id":"glm-5.4","name":"GLM 5.4","access":"premium_only"}]}`)
	case "/v1/chat/completions":
		f.last = r.Header.Clone()
		f.chatBodies = append(f.chatBodies, string(b))
		next := f.chat[0]
		if len(f.chat) > 1 {
			f.chat = f.chat[1:]
		}
		next(w)
	case "/session/reset":
		io.WriteString(w, `{}`)
	case "/ads/next":
		f.lastAd = r.Header.Clone()
		io.WriteString(w, `{"ad_id":"A1","click_token":"CT","click_url":"javascript:alert(1)","source":"gravity","imp_url":"http://`+r.Host+`/pixel","creative":{"headline":"Hi","body":"B","cta":"Go"}}`)
	case "/pixel":
		w.WriteHeader(http.StatusNoContent)
	case "/ads/impression":
		f.body = nil
		_ = json.Unmarshal(b, &f.body)
		io.WriteString(w, `{"ok":true}`)
	default:
		http.NotFound(w, r)
	}
}

func freepiReply(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func newFreepi(t *testing.T, chat ...func(http.ResponseWriter)) (*freepiFake, *HTTPExecutor, port.UpstreamCall) {
	t.Helper()
	f := &freepiFake{chat: chat}
	srv := httptest.NewServer(f)
	freepi.mu.Lock()
	freepi.version = ""
	delete(freepi.adAt, t.Name())
	delete(freepi.adTryAt, t.Name())
	freepi.mu.Unlock()
	wait, delay := freepiQueueWait, freepiRetryDelay
	freepiQueueWait, freepiRetryDelay = 50*time.Millisecond, time.Millisecond
	t.Cleanup(func() { srv.Close(); freepiQueueWait, freepiRetryDelay = wait, delay })
	return f, NewHTTPExecutorWithClient(srv.Client()), port.UpstreamCall{
		Provider: catalog.Provider{ID: "freepi", Format: shared.FormatOpenAI, Auth: catalog.AuthBearer, BaseURL: srv.URL + "/v1/chat/completions"},
		Model:    "particle", Secret: "eyJ.T", Bearer: true, ConnectionID: t.Name(), Body: []byte(`{"model":"particle","messages":[]}`),
	}
}

func readBody(t *testing.T, r *port.UpstreamResponse) string {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	return string(b)
}

func TestFreepiChatHeadersAndOneAtATime(t *testing.T) {
	f, e, call := newFreepi(t, freepiReply(200, `{"ok":1}`))
	first, err := e.Execute(context.Background(), call)
	if err != nil || first.Status != 200 {
		t.Fatalf("first: %+v %v", first, err)
	}
	if f.last.Get("Authorization") != "Bearer eyJ.T" || f.last.Get("x-client-version") != "0.7.1" ||
		f.last.Get("x-session-id") == "" || f.last.Get("x-turn-id") == "" {
		t.Fatalf("headers: %v", f.last)
	}
	// The account is busy until the first answer is closed.
	second, err := e.Execute(context.Background(), call)
	if err != nil || second.Status != 429 || second.ResetsAt.IsZero() || f.count("/v1/chat/completions") != 1 {
		t.Fatalf("second: %+v %v", second, err)
	}
	readBody(t, first)
	third, err := e.Execute(context.Background(), call)
	if err != nil || third.Status != 200 {
		t.Fatalf("third: %+v %v", third, err)
	}
	readBody(t, third)
}

// Like freepi-bridge, a 403 ads_required reports an ad (with the last
// messages as context), fires its pixel, then retries the request once.
func TestFreepiAdsRequiredReportedAndRetried(t *testing.T) {
	f, e, call := newFreepi(t,
		freepiReply(403, `{"code":"ads_required","message":"ads"}`),
		freepiReply(200, `{"ok":1}`))
	call.Body = []byte(`{"model":"particle","messages":[{"role":"user","content":"hello bridge"}]}`)
	r, err := e.Execute(context.Background(), call)
	if err != nil || r.Status != 200 || f.count("/v1/chat/completions") != 2 {
		t.Fatalf("%+v %v %v", r, err, f.paths)
	}
	readBody(t, r)
	if f.count("/ads/next") != 1 || f.count("/pixel") != 1 || f.count("/ads/impression") != 1 {
		t.Fatalf("ad calls: %v", f.paths)
	}
	if f.body["ad_id"] != "A1" || f.body["click_token"] != "CT" || f.body["imp_fired"] != true {
		t.Fatalf("impression: %v", f.body)
	}
	if f.lastAd.Get("x-ad-trigger") != "user_message" || f.lastAd.Get("x-client-locale") != "en-US" ||
		f.lastAd.Get("x-client-timezone") == "" || f.lastAd.Get("x-ad-layout") != "2" {
		t.Fatalf("ad headers: %v", f.lastAd)
	}
	ctx, err := base64.RawURLEncoding.DecodeString(f.lastAd.Get("x-ad-context"))
	if err != nil || !strings.Contains(string(ctx), `"user":"hello bridge"`) {
		t.Fatalf("ad context: %q %v", ctx, err)
	}
}

// A second request within the gap reuses the recent report instead of asking
// for another ad.
func TestFreepiAdReportIsThrottled(t *testing.T) {
	f, e, call := newFreepi(t, freepiReply(403, `{"code":"ads_required"}`))
	for i := 0; i < 2; i++ {
		r, err := e.Execute(context.Background(), call)
		if err != nil || r.Status != 403 {
			t.Fatalf("%d: %+v %v", i, r, err)
		}
		readBody(t, r)
	}
	if f.count("/v1/chat/completions") != 4 || f.count("/ads/next") != 1 {
		t.Fatalf("paths: %v", f.paths)
	}
}

func TestFreepiRetries(t *testing.T) {
	for name, tc := range map[string]struct {
		first        func(http.ResponseWriter)
		status, sent int
	}{
		"stale session": {freepiReply(409, `{"code":"concurrent_session"}`), 200, 2},
		"overloaded":    {freepiReply(503, `{"code":"upstream_error"}`), 200, 2},
		"full model":    {freepiReply(409, `{"code":"model_at_capacity"}`), 200, 2},
		"bad token":     {freepiReply(401, `{"code":"unauthorized"}`), 401, 1},
	} {
		t.Run(name, func(t *testing.T) {
			f, e, call := newFreepi(t, tc.first, freepiReply(200, `{}`))
			r, err := e.Execute(context.Background(), call)
			if err != nil || r.Status != tc.status || f.count("/v1/chat/completions") != tc.sent {
				t.Fatalf("%+v %v %v", r, err, f.paths)
			}
			readBody(t, r)
		})
	}
}

// A full model is retried once for its ad, then fails without silently
// switching to another model.
func TestFreepiModelAtCapacityReturnsErrorWithoutSwitchingModel(t *testing.T) {
	f, e, call := newFreepi(t,
		freepiReply(409, `{"code":"model_at_capacity"}`),
		freepiReply(409, `{"code":"model_at_capacity"}`))
	r, err := e.Execute(context.Background(), call)
	if err != nil || r.Status != http.StatusConflict {
		t.Fatalf("%+v %v", r, err)
	}
	if got := readBody(t, r); !strings.Contains(got, "model sedang penuh") {
		t.Fatalf("error body: %s", got)
	}
	if f.count("/v1/chat/completions") != 2 || len(f.chatBodies) != 2 {
		t.Fatalf("requests: %v", f.paths)
	}
	for i, body := range f.chatBodies {
		if !strings.Contains(body, `"model":"particle"`) {
			t.Fatalf("request %d changed model: %s", i, body)
		}
	}
}

func TestFreepiAdIsReportedOnceAfterBeingSeen(t *testing.T) {
	f, e, call := newFreepi(t, freepiReply(200, `{}`))
	ad, err := e.FreepiAd(context.Background(), call)
	if err != nil || ad == nil || ad.Headline != "Hi" || ad.URL != "" {
		t.Fatalf("ad: %+v %v", ad, err)
	}
	if f.lastAd.Get("x-ad-context") != "none" || f.lastAd.Get("x-client-locale") != "en-US" ||
		f.lastAd.Get("x-client-timezone") == "" || f.count("/ads/impression") != 0 {
		t.Fatalf("fetching must not report: %v %v", f.lastAd, f.paths)
	}
	other := call
	other.ConnectionID = "someone else"
	if e.FreepiAdSeen(context.Background(), other, ad.ID) == nil {
		t.Fatal("another account reported the ad")
	}
	if err := e.FreepiAdSeen(context.Background(), call, ad.ID); err != nil {
		t.Fatal(err)
	}
	if f.body["ad_id"] != "A1" || f.body["click_token"] != "CT" || f.body["imp_fired"] != true || f.count("/pixel") != 1 {
		t.Fatalf("impression: %v %v", f.body, f.paths)
	}
	if e.FreepiAdSeen(context.Background(), call, ad.ID) == nil || f.count("/ads/impression") != 1 {
		t.Fatal("the same ad was reported twice")
	}
}

func TestFreepiListModels(t *testing.T) {
	_, e, call := newFreepi(t, freepiReply(200, `{}`))
	call.Action = ActionListModels
	r, err := e.Execute(context.Background(), call)
	if err != nil {
		t.Fatal(err)
	}
	if b := readBody(t, r); !strings.Contains(b, `"Particle-1"`) || !strings.Contains(b, `"GLM 5.4 (credits)"`) ||
		strings.Count(b, `"freeTier"`) != 1 || !strings.Contains(b, `"freeTier":"unlimited"`) {
		t.Fatal(b)
	}
}
