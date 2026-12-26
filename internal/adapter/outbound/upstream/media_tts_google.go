package upstream

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Google Translate TTS (no auth) — scrape token + batchexecute RPC.
// Port of 9router open-sse/handlers/ttsProviders/googleTts.js.

const googleTTSTokenRefresh = 11 * time.Minute

type googleTTSToken struct {
	fSid string
	bl   string
}

var (
	googleTTSMu        sync.Mutex
	googleTTSCachedTok *googleTTSToken
	googleTTSCacheTime time.Time
	googleTTSIdx       atomic.Int64
)

var (
	googleFSidRe = regexp.MustCompile(`"FdrFJe":"(.*?)"`)
	googleBlRe   = regexp.MustCompile(`"cfb2h":"(.*?)"`)
)

func getGoogleTTSToken(ctx context.Context, client *http.Client) (*googleTTSToken, error) {
	googleTTSMu.Lock()
	defer googleTTSMu.Unlock()
	if googleTTSCachedTok != nil && time.Since(googleTTSCacheTime) < googleTTSTokenRefresh {
		return googleTTSCachedTok, nil
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://translate.google.com/", nil)
	req.Header.Set("User-Agent", edgeTTSUA)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Google translate fetch failed: %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	fSid := googleFSidRe.FindSubmatch(body)
	bl := googleBlRe.FindSubmatch(body)
	if fSid == nil || bl == nil {
		return nil, fmt.Errorf("failed to parse Google token")
	}
	tok := &googleTTSToken{fSid: string(fSid[1]), bl: string(bl[1])}
	googleTTSCachedTok = tok
	googleTTSCacheTime = time.Now()
	return tok, nil
}

var googleTTSCleanRe = regexp.MustCompile(`[@^*()\\/\-_+=><"'\x{201c}\x{201d}\x{3010}\x{3011}]`)

func (r *mediaReq) ttsGoogle(ctx context.Context, text string) (*ttsAudio, error) {
	lang := r.call.Model
	if lang == "" {
		lang = "en"
	}
	tok, err := getGoogleTTSToken(ctx, r.client)
	if err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Google TTS token: " + err.Error()}
	}
	cleanText := googleTTSCleanRe.ReplaceAllString(text, " ")
	cleanText = strings.ReplaceAll(cleanText, ", ", ". ")
	rpcID := "jQ1olc"
	idx := googleTTSIdx.Add(1)
	reqID := fmt.Sprintf("%d", idx*100000+1000+idx%9000)
	query := url.Values{
		"rpcids":       {rpcID},
		"f.sid":        {tok.fSid},
		"bl":           {tok.bl},
		"hl":           {lang},
		"soc-app":      {"1"},
		"soc-platform": {"1"},
		"soc-device":   {"1"},
		"_reqid":       {reqID},
		"rt":           {"c"},
	}
	payload, _ := json.Marshal([]any{cleanText, lang, nil, "undefined", []any{0}})
	form := url.Values{}
	outer, _ := json.Marshal([]any{[]any{[]any{rpcID, string(payload), nil, "generic"}}})
	form.Set("f.req", string(outer))
	target := "https://translate.google.com/_/TranslateWebserverUi/data/batchexecute?" + query.Encode()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", "https://translate.google.com/")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: fmt.Sprintf("Google TTS failed: %d", resp.StatusCode)}
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(body), "\n")
	if len(lines) < 4 {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Google TTS: unexpected response format"}
	}
	var split []any
	if err := json.Unmarshal([]byte(lines[3]), &split); err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Google TTS: parse error"}
	}
	row, ok := split[0].([]any)
	if !ok || len(row) < 3 {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Google TTS: missing data"}
	}
	inner, ok := row[2].(string)
	if !ok {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Google TTS: missing audio data"}
	}
	var parsed []any
	if err := json.Unmarshal([]byte(inner), &parsed); err != nil || len(parsed) == 0 {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Google TTS: parse inner error"}
	}
	b64, _ := parsed[0].(string)
	if b64 == "" || len(b64) < 100 {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Google TTS returned empty audio"}
	}
	return &ttsAudio{b64: b64, format: "mp3"}, nil
}
