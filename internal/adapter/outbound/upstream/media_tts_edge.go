package upstream

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Edge TTS (Bing translator endpoint, no auth).
// Port of 9router open-sse/handlers/ttsProviders/edgeTts.js.

const (
	edgeTokenRefresh = 5 * time.Minute
	edgeVoicesTTL    = 24 * time.Hour
	edgeTTSUA        = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"
)

type edgeToken struct {
	key    string
	token  string
	cookie string
}

var (
	edgeCacheMu    sync.Mutex
	edgeCachedTok  *edgeToken
	edgeCacheTime  time.Time
	edgeVoicesData []byte
	edgeVoicesTime time.Time
)

var bingTokenRe = regexp.MustCompile(`params_AbusePreventionHelper\s*=\s*\[([^,]+),([^,]+),`)

func getEdgeToken(ctx context.Context, client *http.Client) (*edgeToken, error) {
	edgeCacheMu.Lock()
	defer edgeCacheMu.Unlock()
	if edgeCachedTok != nil && time.Since(edgeCacheTime) < edgeTokenRefresh {
		return edgeCachedTok, nil
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.bing.com/translator", nil)
	req.Header.Set("User-Agent", edgeTTSUA)
	req.Header.Set("Accept-Language", "vi,en-US;q=0.9,en;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Bing translator fetch failed: %d", resp.StatusCode)
	}
	var cookies []string
	for _, c := range resp.Cookies() {
		cookies = append(cookies, c.Name+"="+c.Value)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	m := bingTokenRe.FindSubmatch(body)
	if m == nil {
		return nil, fmt.Errorf("failed to parse Bing token")
	}
	tok := &edgeToken{
		key:    string(m[1]),
		token:  strings.Trim(string(m[2]), `"`),
		cookie: strings.Join(cookies, "; "),
	}
	edgeCachedTok = tok
	edgeCacheTime = time.Now()
	return tok, nil
}

func edgeTTSRequest(ctx context.Context, client *http.Client, text, voiceID string, tok *edgeToken) (*http.Response, error) {
	parts := strings.Split(voiceID, "-")
	xmlLang := strings.Join(parts[:min(2, len(parts))], "-")
	gender := "Female"
	if strings.Contains(strings.ToLower(voiceID), "male") && !strings.Contains(strings.ToLower(voiceID), "female") {
		gender = "Male"
	}
	ssml := fmt.Sprintf(`<speak version='1.0' xml:lang='%s'><voice xml:lang='%s' xml:gender='%s' name='%s'><prosody rate='0.00%%'>%s</prosody></voice></speak>`,
		xmlLang, xmlLang, gender, voiceID, text)
	form := url.Values{}
	form.Set("ssml", ssml)
	form.Set("token", tok.token)
	form.Set("key", tok.key)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://www.bing.com/tfettts?isVertical=1&&IG=1&IID=translator.5023&SFX=1", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Origin", "https://www.bing.com")
	req.Header.Set("Referer", "https://www.bing.com/translator")
	req.Header.Set("User-Agent", edgeTTSUA)
	if tok.cookie != "" {
		req.Header.Set("Cookie", tok.cookie)
	}
	return client.Do(req)
}

func (r *mediaReq) ttsEdge(ctx context.Context, text string) (*ttsAudio, error) {
	voiceID := r.call.Model
	if voiceID == "" {
		voiceID = "vi-VN-HoaiMyNeural"
	}
	tok, err := getEdgeToken(ctx, r.client)
	if err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Edge TTS token: " + err.Error()}
	}
	resp, err := edgeTTSRequest(ctx, r.client, text, voiceID, tok)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 || resp.StatusCode == 403 {
		resp.Body.Close()
		edgeCacheMu.Lock()
		edgeCachedTok = nil
		edgeCacheTime = time.Time{}
		edgeCacheMu.Unlock()
		tok, err = getEdgeToken(ctx, r.client)
		if err != nil {
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Edge TTS token retry: " + err.Error()}
		}
		resp, err = edgeTTSRequest(ctx, r.client, text, voiceID, tok)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
	}
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: fmt.Sprintf("Bing TTS failed: %d %s", resp.StatusCode, string(b))}
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if len(b) < 1024 {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Bing TTS returned empty audio"}
	}
	return &ttsAudio{b64: base64.StdEncoding.EncodeToString(b), format: "mp3"}, nil
}
