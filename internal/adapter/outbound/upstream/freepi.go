package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// FreePi (freepi.ai). Its API follows OpenAI, with three rules of its own:
//   - requests name the client version and a session;
//   - one completion per account at a time;
//   - free completions pause (403 ads_required) until an ad impression is reported.
//
// The flow follows freepi-bridge: on 403 ads_required or 409 model_at_capacity
// the bridge fetches an ad, fires its pixel and reports the impression itself
// (at most once per 10 s), then retries. The dashboard ad panel can still fetch
// and report an ad manually.

const (
	freepiFallbackVersion = "0.6.45"
	// freepiMetaTTL is how long /client-version's version is trusted
	// (freepi-bridge META_TTL).
	freepiMetaTTL         = 60 * time.Second
	freepiAdTTL           = 10 * time.Minute
	freepiMaxBody         = 16 << 20
	freepiAdContextChars  = 1000
	freepiAdContextBytes  = 4096
	freepiPixelUserAgent  = "Mozilla/5.0 (compatible; freepi-bridge)"
	freepiAdTriggerUser   = "user_message"
	freepiAdClientLocale  = "en-US"
	freepiAdLayout        = "2"
	freepiJSONContentType = "application/json"
)

// Variables, so tests need not wait.
var (
	freepiQueueWait  = 30 * time.Second
	freepiRetryDelay = 2 * time.Second
	freepiAdGap      = 10 * time.Second
)

func init() { providerHooks["freepi"] = (*HTTPExecutor).executeFreepi }

// FreepiAd is an ad to show for one account.
type FreepiAd = port.FreepiAd

type freepiPendingAd struct {
	conn, clickToken, impURL string
	at                       time.Time
}

type freepiState struct {
	mu        sync.Mutex
	version   string
	versionAt time.Time
	sessions  map[string]string
	slots     map[string]chan struct{}
	ads       map[string]freepiPendingAd
	adAt      map[string]time.Time // last successful automatic ad report per account
	adTryAt   map[string]time.Time // last automatic ad report attempt per account
}

var freepi = freepiState{sessions: map[string]string{}, slots: map[string]chan struct{}{}, ads: map[string]freepiPendingAd{},
	adAt: map[string]time.Time{}, adTryAt: map[string]time.Time{}}

// FreepiWaiting lists the accounts whose requests wait for an ad. Ads are
// reported automatically now, so no request waits; the dashboard endpoint
// stays for the existing panel.
func (e *HTTPExecutor) FreepiWaiting() []string {
	return []string{}
}

// freepiTimezone is sent with ad requests (TZ, default UTC).
func freepiTimezone() string {
	if tz := os.Getenv("TZ"); tz != "" {
		return tz
	}
	return "UTC"
}

// freepiClip keeps at most max characters of s.
func freepiClip(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		return string(r[:max])
	}
	return s
}

// freepiContentText extracts text from an OpenAI message content string or
// list of content parts.
func freepiContentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	texts := make([]string, 0, len(parts))
	for _, p := range parts {
		if p.Type == "text" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// freepiAdContext is the base64url JSON of the last user and assistant text
// sent as x-ad-context, as freepi-bridge builds it.
func freepiAdContext(body []byte) string {
	var in struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &in) != nil {
		return ""
	}
	user, assistant := "", ""
	for i := len(in.Messages) - 1; i >= 0; i-- {
		m := in.Messages[i]
		text := freepiClip(strings.TrimSpace(freepiContentText(m.Content)), freepiAdContextChars)
		if text == "" {
			continue
		}
		switch m.Role {
		case "user":
			if user == "" {
				user = text
			}
		case "assistant":
			if assistant == "" {
				assistant = text
			}
		}
		if user != "" && assistant != "" {
			break
		}
	}
	if user == "" && assistant == "" {
		return ""
	}
	encode := func() string {
		payload := map[string]string{}
		if user != "" {
			payload["user"] = user
		}
		if assistant != "" {
			payload["assistant"] = assistant
		}
		b, _ := json.Marshal(payload)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	out := encode()
	for len(out) > freepiAdContextBytes && (user != "" || assistant != "") {
		user = freepiClip(user, len([]rune(user))/2)
		assistant = freepiClip(assistant, len([]rune(assistant))/2)
		out = encode()
	}
	return out
}

// freepiPixelGet fires the advertiser's counting address.
func (e *HTTPExecutor) freepiPixelGet(ctx context.Context, call port.UpstreamCall, raw string) {
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, raw, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", freepiPixelUserAgent)
	if resp, err := e.send(pctx, call, req); err == nil {
		resp.Body.Close()
	}
}

// freepiReportAd fetches a banner ad, fires its pixel and reports the
// impression, as freepi-bridge's report_ad does.
func (e *HTTPExecutor) freepiReportAd(ctx context.Context, call port.UpstreamCall, session, trigger, adContext string) bool {
	headers := map[string]string{
		"x-session-id": session, "x-turn-id": randomUUID(),
		"x-client-version": e.freepiVersion(ctx, call), "x-client-os": runtime.GOOS, "x-client-arch": runtime.GOARCH,
		"x-client-timezone": freepiTimezone(), "x-client-locale": freepiAdClientLocale,
		"x-ad-layout": freepiAdLayout, "x-ad-trigger": trigger,
	}
	if adContext != "" {
		headers["x-ad-context"] = adContext
	}
	status, b, err := e.freepiSend(ctx, call, "/ads/next?slot=banner", nil, headers)
	if err != nil || status < 200 || status >= 300 {
		return false
	}
	var ad struct {
		AdID       string `json:"ad_id"`
		ClickToken string `json:"click_token"`
		Source     string
		ImpURL     string `json:"imp_url"`
	}
	if json.Unmarshal(b, &ad) != nil || ad.AdID == "" || ad.ClickToken == "" {
		return false
	}
	pixel := ""
	if ad.Source == "gravity" {
		pixel = freepiWebURL(ad.ImpURL)
	}
	if pixel != "" {
		e.freepiPixelGet(ctx, call, pixel)
	}
	payload := map[string]any{"ad_id": ad.AdID, "click_token": ad.ClickToken, "imp_fired": pixel != ""}
	status, _, err = e.freepiSend(ctx, call, "/ads/impression", payload, map[string]string{"x-session-id": session})
	return err == nil && status < 300
}

// freepiReportAdThrottled reports at most one ad per freepiAdGap per account.
// A recent success returns true; a recent failed attempt returns false without
// calling upstream.
func (e *HTTPExecutor) freepiReportAdThrottled(ctx context.Context, call port.UpstreamCall, session, trigger, adContext string) bool {
	conn := call.ConnectionID
	freepi.mu.Lock()
	lastOK, lastTry := freepi.adAt[conn], freepi.adTryAt[conn]
	freepi.mu.Unlock()
	if !lastOK.IsZero() && time.Since(lastOK) < freepiAdGap {
		return true
	}
	if !lastTry.IsZero() && time.Since(lastTry) < freepiAdGap {
		return false
	}
	freepi.mu.Lock()
	freepi.adTryAt[conn] = time.Now()
	freepi.mu.Unlock()
	if e.freepiReportAd(ctx, call, session, trigger, adContext) {
		freepi.mu.Lock()
		freepi.adAt[conn] = time.Now()
		freepi.mu.Unlock()
		return true
	}
	return false
}

func (s *freepiState) session(conn string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[conn] == "" {
		s.sessions[conn] = randomUUID()
	}
	return s.sessions[conn]
}

func (s *freepiState) slot(conn string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slots[conn] == nil {
		s.slots[conn] = make(chan struct{}, 1)
	}
	return s.slots[conn]
}

func freepiBase(call port.UpstreamCall) string {
	return strings.TrimSuffix(strings.TrimRight(call.Provider.BaseURL, "/"), "/v1/chat/completions")
}

// freepiSend performs a small control request; body nil means GET.
func (e *HTTPExecutor) freepiSend(ctx context.Context, call port.UpstreamCall, path string, body any, headers map[string]string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	method, payload := http.MethodGet, []byte(nil)
	if body != nil {
		method, payload = http.MethodPost, mustJSON(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, freepiBase(call)+path, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	setAuth(req, call)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, err
}

// freepiMeta returns the client version the server expects, cached like
// freepi-bridge's meta (60 s, refreshed early when the cached version is older
// than the fallback minimum).
func (e *HTTPExecutor) freepiMeta(ctx context.Context, call port.UpstreamCall) string {
	freepi.mu.Lock()
	v := freepi.version
	fresh := v != "" && time.Since(freepi.versionAt) < freepiMetaTTL && !freepiVersionOlder(v, freepiFallbackVersion)
	freepi.mu.Unlock()
	if fresh {
		return v
	}
	var out struct{ Latest, Min string }
	if status, b, err := e.freepiSend(ctx, call, "/client-version", nil, nil); err == nil && status == http.StatusOK && json.Unmarshal(b, &out) == nil {
		got := firstNonEmpty(out.Latest, out.Min, freepiFallbackVersion)
		freepi.mu.Lock()
		freepi.version, freepi.versionAt = got, time.Now()
		freepi.mu.Unlock()
		return got
	}
	if v != "" && !freepiVersionOlder(v, freepiFallbackVersion) {
		return v
	}
	return freepiFallbackVersion
}

func (e *HTTPExecutor) freepiVersion(ctx context.Context, call port.UpstreamCall) string {
	return e.freepiMeta(ctx, call)
}

// freepiVersionOlder compares dotted client versions ("0.6.45").
func freepiVersionOlder(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < 3; i++ {
		av, bv := 0, 0
		if i < len(as) {
			av, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			bv, _ = strconv.Atoi(bs[i])
		}
		if av != bv {
			return av < bv
		}
	}
	return false
}

func (e *HTTPExecutor) executeFreepi(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Endpoint != "" {
		return errorResponse(http.StatusBadRequest, "provider freepi does not support /"+call.Endpoint), nil
	}
	if len(call.Body) > freepiMaxBody {
		return errorResponse(http.StatusRequestEntityTooLarge,
			"request body is larger than 16 MB; downscale or remove images and retry"), nil
	}
	slot := freepi.slot(call.ConnectionID)
	wait := freepiQueueWait
	if call.AvailableAccounts > 1 {
		wait = 0 // another account can take it right away
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case slot <- struct{}{}:
	default:
		select {
		case slot <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			out := errorResponse(http.StatusTooManyRequests, "Freepi answers one request per account at a time, and this account is still busy")
			out.ResetsAt = e.now().Add(5 * time.Second)
			return out, nil
		}
	}
	var once sync.Once
	release := func() { once.Do(func() { <-slot }) }

	resp, err := e.freepiChat(ctx, call)
	if err != nil {
		release()
		return nil, err
	}
	resp.Body = &freepiBody{ReadCloser: resp.Body, release: release}
	return resp, nil
}

// freepiBody frees the account once its answer has been read or dropped.
type freepiBody struct {
	io.ReadCloser
	release func()
}

func (b *freepiBody) Close() error {
	defer b.release()
	return b.ReadCloser.Close()
}

// freepiChat follows freepi-bridge's chat flow: wait for the ad on the open
// Freepi page when 403 ads_required, retry an overloaded upstream once, reset
// a stale session once, and on model_at_capacity retry once then fall back to
// the server's default model, renaming the answer back to the requested one.
func (e *HTTPExecutor) freepiChat(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	version := e.freepiMeta(ctx, call)
	body := call.Body
	send := func() (*port.UpstreamResponse, string, error) {
		c := call
		c.Body = body
		req, err := e.httpRequest(ctx, c)
		if err != nil {
			return nil, "", err
		}
		req.Header.Set("x-client-version", version)
		req.Header.Set("x-session-id", freepi.session(call.ConnectionID))
		req.Header.Set("x-turn-id", randomUUID())
		resp, err := e.send(ctx, c, req)
		if err != nil {
			return nil, "", err
		}
		out := upstreamResponse(resp)
		if out.Status < 400 {
			return out, "", nil
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		out.Body = io.NopCloser(bytes.NewReader(b))
		return out, strings.ToLower(string(b)), nil
	}

	out, text, err := send()
	if err != nil {
		return nil, err
	}
	if out.Status == http.StatusForbidden && strings.Contains(text, "ads_required") {
		session := freepi.session(call.ConnectionID)
		e.freepiReportAdThrottled(ctx, call, session, freepiAdTriggerUser, freepiAdContext(body))
		if out, text, err = send(); err != nil {
			return nil, err
		}
	}
	if out.Status == http.StatusBadGateway || out.Status == http.StatusServiceUnavailable {
		if strings.Contains(text, "upstream_error") || strings.Contains(text, "overloaded") {
			select {
			case <-time.After(freepiRetryDelay):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if out, text, err = send(); err != nil {
				return nil, err
			}
		}
	}
	if out.Status == http.StatusConflict {
		switch {
		case strings.Contains(text, "concurrent_session"):
			// A session that ended badly still holds the account's only slot.
			if status, _, err := e.freepiSend(ctx, call, "/session/reset", map[string]any{}, nil); err == nil && status < 300 {
				if out, text, err = send(); err != nil {
					return nil, err
				}
			}
		case strings.Contains(text, "model_at_capacity"):
			session := freepi.session(call.ConnectionID)
			e.freepiReportAdThrottled(ctx, call, session, freepiAdTriggerUser, freepiAdContext(body))
			if out, text, err = send(); err != nil {
				return nil, err
			}
			if out.Status == http.StatusConflict && strings.Contains(text, "model_at_capacity") {
				return errorResponse(http.StatusConflict, "model sedang penuh"), nil
			}
		}
	}
	return out, nil
}

// freepiListModels reads the live list from /client-version.
func (e *HTTPExecutor) freepiListModels(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	status, b, err := e.freepiSend(ctx, call, "/client-version", nil, nil)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return errorResponse(status, "Failed to fetch models: "+extractUpstreamMessage(b, status)), nil
	}
	var in struct {
		Models []struct {
			ID, Name, Access string
			DisplayName      string `json:"display_name"`
		}
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return errorResponse(http.StatusBadGateway, "Failed to fetch models: unexpected answer"), nil
	}
	out := make([]any, 0, len(in.Models))
	for _, m := range in.Models {
		if m.ID == "" {
			continue
		}
		name := firstNonEmpty(m.DisplayName, m.Name, m.ID)
		if m.Access == "premium_only" {
			name += " (credits)"
		}
		model := map[string]any{"id": m.ID, "name": name}
		switch m.Access { // the provider page tags these
		case "free_unlimited":
			model["freeTier"] = "unlimited"
		case "free":
			model["freeTier"] = "limited"
		}
		out = append(out, model)
	}
	return jsonResult(map[string]any{"data": out})
}

// freepiWebURL returns raw when it is a plain web address.
func freepiWebURL(raw string) string {
	if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		return raw
	}
	return ""
}

// FreepiAd fetches the next ad for the account; nil means there is none now.
func (e *HTTPExecutor) FreepiAd(ctx context.Context, call port.UpstreamCall) (*FreepiAd, error) {
	status, b, err := e.freepiSend(ctx, call, "/ads/next?slot=inline", nil, map[string]string{
		"x-session-id": freepi.session(call.ConnectionID), "x-turn-id": randomUUID(),
		"x-client-version": e.freepiVersion(ctx, call), "x-client-os": runtime.GOOS, "x-client-arch": runtime.GOARCH,
		"x-client-timezone": freepiTimezone(), "x-client-locale": freepiAdClientLocale,
		"x-ad-layout":  freepiAdLayout,
		"x-ad-context": "none", // the client's own opt-out: prompts are not shared for targeting
	})
	if err != nil {
		return nil, err
	}
	if status == http.StatusNoContent {
		return nil, nil
	}
	if status >= 300 {
		return nil, fmt.Errorf("Freepi answered %d: %s", status, extractUpstreamMessage(b, status))
	}
	var in struct {
		AdID       string `json:"ad_id"`
		ClickToken string `json:"click_token"`
		ClickURL   string `json:"click_url"`
		Source     string
		ImpURL     string `json:"imp_url"`
		Creative   struct {
			Headline, Body, CTA string
			Brand               string `json:"brand_name"`
		}
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, fmt.Errorf("Freepi sent an ad that could not be read")
	}
	if in.AdID == "" || in.ClickToken == "" {
		return nil, nil
	}
	pixel := ""
	if in.Source == "gravity" {
		pixel = freepiWebURL(in.ImpURL)
	}
	now := time.Now()
	freepi.mu.Lock()
	for id, ad := range freepi.ads {
		if now.Sub(ad.at) > freepiAdTTL {
			delete(freepi.ads, id)
		}
	}
	freepi.ads[in.AdID] = freepiPendingAd{conn: call.ConnectionID, clickToken: in.ClickToken, impURL: pixel, at: now}
	freepi.mu.Unlock()
	return &FreepiAd{ID: in.AdID, Headline: in.Creative.Headline, Body: in.Creative.Body, CTA: in.Creative.CTA,
		Brand: in.Creative.Brand, URL: freepiWebURL(in.ClickURL)}, nil
}

// FreepiAdSeen reports an ad the dashboard has shown. Each one counts once.
func (e *HTTPExecutor) FreepiAdSeen(ctx context.Context, call port.UpstreamCall, id string) error {
	freepi.mu.Lock()
	ad, ok := freepi.ads[id]
	ok = ok && ad.conn == call.ConnectionID && time.Since(ad.at) <= freepiAdTTL
	if ok {
		delete(freepi.ads, id)
	}
	freepi.mu.Unlock()
	if !ok {
		return fmt.Errorf("this ad is no longer waiting to be seen")
	}
	if ad.impURL != "" {
		e.freepiPixelGet(ctx, call, ad.impURL)
	}
	body := map[string]any{"ad_id": id, "click_token": ad.clickToken, "imp_fired": ad.impURL != ""}
	status, b, err := e.freepiSend(ctx, call, "/ads/impression", body, map[string]string{"x-session-id": freepi.session(call.ConnectionID)})
	if err != nil {
		return err
	}
	if status >= 300 {
		return fmt.Errorf("Freepi answered %d: %s", status, extractUpstreamMessage(b, status))
	}
	return nil
}
