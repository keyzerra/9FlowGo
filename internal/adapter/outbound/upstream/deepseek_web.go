// Port of 9router open-sse/executors/deepseek-web.js — chat.deepseek.com web
// API (Bearer userToken exchanged for an access token, PoW-gated completion).
package upstream

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andybalholm/brotli"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

const (
	dsWebBase          = "https://chat.deepseek.com"
	dsAPIBase          = dsWebBase + "/api"
	dsCompletionURL    = dsAPIBase + "/v0/chat/completion"
	dsUsersCurrentURL  = dsAPIBase + "/v0/users/current"
	dsSessionCreateURL = dsAPIBase + "/v0/chat_session/create"
	dsSessionDeleteURL = dsAPIBase + "/v0/chat_session/delete"
	dsPowChallengeURL  = dsAPIBase + "/v0/chat/create_pow_challenge"

	dsCacheMaxSize      = 100
	dsTokenTTL          = 3600
	dsAutoHistoryWindow = 20
	dsFinishedDrain     = 750 * time.Millisecond
)

var dsFakeHeaders = map[string]string{
	"Accept":              "*/*",
	"Accept-Encoding":     "gzip, deflate, br",
	"Accept-Language":     "en-US,en;q=0.9",
	"Origin":              dsWebBase,
	"Referer":             dsWebBase + "/",
	"User-Agent":          "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36",
	"X-Client-Bundle-Id":  "com.deepseek.chat",
	"X-Client-Locale":     "en-US",
	"X-Client-Platform":   "web",
	"X-Client-Version":    "2.0.0",
}

var (
	dsCitationRe      = regexp.MustCompile(`\[citation:(\d+)\]`)
	dsSearchPrefixRe  = regexp.MustCompile(`(?i)^(SEARCH|WEB_SEARCH|SEARCHING)\s*`)
	dsImageMarkdownRe = regexp.MustCompile(`!\[.*?\]\(.*?\)`)
	dsCiteIndexRe     = regexp.MustCompile(`^(\d+)/cite_index$`)
)

func init() { customExecutors[catalog.ExecutorDeepSeekWeb] = (*HTTPExecutor).executeDeepSeekWeb }

// ── Caches ──────────────────────────────────────────────────────────────────

type dsTokenEntry struct {
	accessToken string
	expiresAt   int64
}

type dsSessionEntry struct {
	sessionID string
	createdAt int64
}

var (
	dsCacheMu      sync.Mutex
	dsTokenCache   = map[string]dsTokenEntry{}
	dsTokenOrder   []string
	dsSessionCache = map[string]dsSessionEntry{}
	dsSessionOrder []string
)

// dsEvictTokenLocked mirrors evictOldest(tokenCache): drop the oldest entry
// when the cache is at capacity, before inserting the new one.
func dsEvictTokenLocked() {
	for len(dsTokenOrder) > 0 {
		key := dsTokenOrder[0]
		dsTokenOrder = dsTokenOrder[1:]
		if _, ok := dsTokenCache[key]; ok {
			delete(dsTokenCache, key)
			return
		}
	}
}

func dsEvictSessionLocked() {
	for len(dsSessionOrder) > 0 {
		key := dsSessionOrder[0]
		dsSessionOrder = dsSessionOrder[1:]
		if _, ok := dsSessionCache[key]; ok {
			delete(dsSessionCache, key)
			return
		}
	}
}

func dsTokenGet(userToken string) (string, bool) {
	dsCacheMu.Lock()
	defer dsCacheMu.Unlock()
	ent, ok := dsTokenCache[userToken]
	if !ok || ent.expiresAt <= nowSec() {
		return "", false
	}
	return ent.accessToken, true
}

func dsTokenSet(userToken, accessToken string) {
	dsCacheMu.Lock()
	defer dsCacheMu.Unlock()
	if len(dsTokenCache) >= dsCacheMaxSize {
		dsEvictTokenLocked()
	}
	if _, exists := dsTokenCache[userToken]; !exists {
		dsTokenOrder = append(dsTokenOrder, userToken)
	}
	dsTokenCache[userToken] = dsTokenEntry{accessToken: accessToken, expiresAt: nowSec() + dsTokenTTL}
}

func dsTokenDelete(userToken string) {
	dsCacheMu.Lock()
	delete(dsTokenCache, userToken)
	dsCacheMu.Unlock()
}

func dsSessionGet(userToken string) (string, bool) {
	dsCacheMu.Lock()
	defer dsCacheMu.Unlock()
	ent, ok := dsSessionCache[userToken]
	if !ok {
		return "", false
	}
	return ent.sessionID, true
}

func dsSessionSet(userToken, sessionID string) {
	dsCacheMu.Lock()
	defer dsCacheMu.Unlock()
	if len(dsSessionCache) >= dsCacheMaxSize {
		dsEvictSessionLocked()
	}
	if _, exists := dsSessionCache[userToken]; !exists {
		dsSessionOrder = append(dsSessionOrder, userToken)
	}
	dsSessionCache[userToken] = dsSessionEntry{sessionID: sessionID, createdAt: time.Now().UnixMilli()}
}

func dsSessionDelete(userToken string) {
	dsCacheMu.Lock()
	delete(dsSessionCache, userToken)
	dsCacheMu.Unlock()
}

// ── Helpers ─────────────────────────────────────────────────────────────────

func dsExtractUserToken(raw string) string {
	if raw == "" {
		return ""
	}
	var parsed any
	if json.Unmarshal([]byte(raw), &parsed) == nil {
		if m, ok := parsed.(map[string]any); ok {
			if v, ok := m["value"].(string); ok {
				return v
			}
		}
	}
	return raw
}

func dsTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	}
	return true
}

func dsJSVal(v any) string {
	switch x := v.(type) {
	case nil:
		return "undefined"
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "true"
		}
		return "false"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func dsNumStr(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func dsNumJSON(f float64) any {
	if f == float64(int64(f)) {
		return int64(f)
	}
	return f
}

func dsMarshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func dsErrorResponse(status int, message string, code any) *port.UpstreamResponse {
	if code == nil {
		code = fmt.Sprintf("HTTP_%d", status)
	}
	b, _ := json.Marshal(map[string]any{
		"error": map[string]any{"message": message, "type": "upstream_error", "code": code},
	})
	return rawResult(status, "application/json", b)
}

func dsResolveModelOptions(model string, body map[string]any) (modelType string, thinking, search bool) {
	m := strings.ToLower(model)
	modelType = "default"
	if strings.Contains(m, "pro") || strings.Contains(m, "expert") {
		modelType = "expert"
	}
	thinking = strings.Contains(m, "r1") || strings.Contains(m, "think") || strings.Contains(m, "reason") ||
		body["thinking_enabled"] == true || body["thinking"] == true || dsTruthy(body["reasoning_effort"])
	search = strings.Contains(m, "search") ||
		body["search_enabled"] == true || body["search"] == true || body["web_search"] == true
	return
}

func dsRandNibble() int {
	n, err := rand.Int(rand.Reader, big.NewInt(16))
	if err != nil {
		return 0
	}
	return int(n.Int64())
}

func dsRandHex(n int) string {
	const digits = "0123456789abcdef"
	b := make([]byte, n)
	for i := range b {
		b[i] = digits[dsRandNibble()]
	}
	return string(b)
}

func dsRandUID() string {
	const pattern = "xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx"
	var out strings.Builder
	for _, ch := range pattern {
		switch ch {
		case 'x':
			out.WriteString(dsRandHex(1))
		case 'y':
			out.WriteByte("0123456789abcdef"[(dsRandNibble()&0x3)|0x8])
		default:
			out.WriteRune(ch)
		}
	}
	return out.String()
}

func dsRandBase36(n int) string {
	const chars = "0123456789abcdefghijklmnopqrstuvwxyz"
	b := make([]byte, n)
	for i := range b {
		idx := 0
		if v, err := rand.Int(rand.Reader, big.NewInt(int64(len(chars)))); err == nil {
			idx = int(v.Int64())
		}
		b[i] = chars[idx]
	}
	return string(b)
}

func dsGenerateFakeCookie() string {
	ts := time.Now().UnixMilli()
	return fmt.Sprintf("intercom-HWWAFSESTIME=%d; HWWAFSESID=%s; Hm_lvt_%s=%d; _frid=%s",
		ts, dsRandHex(18), dsRandUID(), ts/1000, dsRandUID())
}

func dsApplyFakeHeaders(req *http.Request) {
	for k, v := range dsFakeHeaders {
		req.Header.Set(k, v)
	}
}

// ── Response body decompression (we send Accept-Encoding explicitly) ────────

type dsReadCloser struct {
	io.Reader
	closers []io.Closer
}

func (d *dsReadCloser) Close() error {
	var first error
	for _, c := range d.closers {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func dsDecodeBody(resp *http.Response) (io.ReadCloser, error) {
	switch strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding"))) {
	case "gzip":
		zr, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		return &dsReadCloser{Reader: zr, closers: []io.Closer{zr, resp.Body}}, nil
	case "deflate":
		zr, err := zlib.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		return &dsReadCloser{Reader: zr, closers: []io.Closer{zr, resp.Body}}, nil
	case "br":
		return &dsReadCloser{Reader: brotli.NewReader(resp.Body), closers: []io.Closer{resp.Body}}, nil
	}
	return resp.Body, nil
}

func dsReadAllDecoded(resp *http.Response) ([]byte, error) {
	body, err := dsDecodeBody(resp)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(body)
}

// ── DeepSeek API calls ──────────────────────────────────────────────────────

func (e *HTTPExecutor) dsAcquireAccessToken(ctx context.Context, call port.UpstreamCall, userToken string) (string, error) {
	if cached, ok := dsTokenGet(userToken); ok {
		return cached, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dsUsersCurrentURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	dsApplyFakeHeaders(req)
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", errors.New("Token invalid or expired — get a new userToken from DeepSeek localStorage")
	}
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("users/current HTTP %d", resp.StatusCode)
	}
	raw, err := dsReadAllDecoded(resp)
	if err != nil {
		return "", err
	}
	var j map[string]any
	if err := json.Unmarshal(raw, &j); err != nil {
		return "", err
	}
	if code, ok := j["code"]; ok && dsTruthy(code) {
		errMsg := ""
		if s, ok := j["msg"].(string); ok && s != "" {
			errMsg = s
		}
		if errMsg == "" {
			if data := obj(j["data"]); data != nil {
				if s, ok := data["biz_msg"].(string); ok && s != "" {
					errMsg = s
				}
			}
		}
		if errMsg == "" {
			errMsg = "error code " + dsJSVal(code)
		}
		dsTokenDelete(userToken)
		return "", errors.New("DeepSeek rejected token: " + errMsg)
	}
	var bizData map[string]any
	if data := obj(j["data"]); data != nil {
		bizData = obj(data["biz_data"])
	}
	if bizData == nil {
		bizData = obj(j["biz_data"])
	}
	var tokenVal any
	if bizData != nil {
		tokenVal = bizData["token"]
	}
	if !dsTruthy(tokenVal) {
		errMsg := ""
		if s, ok := j["msg"].(string); ok && s != "" {
			errMsg = s
		}
		if errMsg == "" {
			if data := obj(j["data"]); data != nil {
				if s, ok := data["biz_msg"].(string); ok && s != "" {
					errMsg = s
				}
			}
		}
		if errMsg == "" {
			errMsg = "Unknown error"
		}
		return "", errors.New("Failed to acquire token: " + errMsg)
	}
	accessToken := dsJSVal(tokenVal)
	dsTokenSet(userToken, accessToken)
	return accessToken, nil
}

func (e *HTTPExecutor) dsCreateSession(ctx context.Context, call port.UpstreamCall, accessToken string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dsSessionCreateURL, strings.NewReader("{}"))
	if err != nil {
		return "", err
	}
	dsApplyFakeHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Cookie", dsGenerateFakeCookie())
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("chat_session/create HTTP %d", resp.StatusCode)
	}
	raw, err := dsReadAllDecoded(resp)
	if err != nil {
		return "", err
	}
	var j map[string]any
	if err := json.Unmarshal(raw, &j); err != nil {
		return "", err
	}
	var bizData map[string]any
	if data := obj(j["data"]); data != nil {
		bizData = obj(data["biz_data"])
	}
	if bizData == nil {
		bizData = obj(j["biz_data"])
	}
	var id any
	if bizData != nil {
		if cs := obj(bizData["chat_session"]); cs != nil {
			id = cs["id"]
		}
	}
	if !dsTruthy(id) {
		return "", fmt.Errorf("No session id: code=%s", dsJSVal(j["code"]))
	}
	return dsJSVal(id), nil
}

func (e *HTTPExecutor) dsDeleteSession(call port.UpstreamCall, accessToken, sessionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	payload, _ := json.Marshal(map[string]any{"chat_session_id": sessionID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dsSessionDeleteURL, bytes.NewReader(payload))
	if err != nil {
		return
	}
	dsApplyFakeHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
}

func (e *HTTPExecutor) dsPerformCompletion(ctx context.Context, call port.UpstreamCall, accessToken, sessionID, modelType, prompt string,
	thinking, search bool, refFileIDs []any) (*http.Response, error) {
	ch, err := e.dsRequestPowChallenge(ctx, call, accessToken, "/api/v0/chat/completion")
	if err != nil {
		return nil, err
	}
	answer, err := solveDeepSeekPowAsync(ctx, ch.Algorithm, ch.Challenge, ch.Salt, ch.Difficulty, ch.ExpireAt, 0)
	if err != nil {
		return nil, err
	}
	if answer < 0 {
		return nil, errors.New("PoW solver failed")
	}
	powPayload := struct {
		Algorithm  string `json:"algorithm"`
		Challenge  string `json:"challenge"`
		Salt       string `json:"salt"`
		Answer     int64  `json:"answer"`
		Signature  string `json:"signature"`
		TargetPath string `json:"target_path"`
	}{ch.Algorithm, ch.Challenge, ch.Salt, answer, ch.Signature, ch.TargetPath}
	rawPow, err := dsMarshalNoEscape(powPayload)
	if err != nil {
		return nil, err
	}
	powAnswer := base64.StdEncoding.EncodeToString(rawPow)

	_, tzOffset := time.Now().Zone()
	requestPayload := map[string]any{
		"chat_session_id":  sessionID,
		"parent_message_id": nil,
		"model_type":       modelType,
		"prompt":           prompt,
		"ref_file_ids":     refFileIDs,
		"thinking_enabled": thinking,
		"search_enabled":   search,
		"preempt":          false,
	}
	rawBody, err := dsMarshalNoEscape(requestPayload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dsCompletionURL, bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	dsApplyFakeHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("X-Ds-Pow-Response", powAnswer)
	req.Header.Set("X-Client-Timezone-Offset", strconv.Itoa(tzOffset))
	req.Header.Set("Cookie", dsGenerateFakeCookie())
	return e.send(ctx, call, req)
}

func dsParseErrorPayload(payload map[string]any) (float64, string, bool) {
	if payload == nil {
		return 0, "", false
	}
	code, isNum := payload["code"].(float64)
	if !isNum || code == 0 {
		return 0, "", false
	}
	bizMsg := ""
	if data := obj(payload["data"]); data != nil {
		if s, ok := data["biz_msg"].(string); ok {
			bizMsg = s
		}
	}
	messageRaw := ""
	if s, ok := payload["msg"].(string); ok {
		messageRaw = s
	} else if bizMsg != "" {
		messageRaw = bizMsg
	}
	if messageRaw == "" {
		messageRaw = "DeepSeek error " + dsNumStr(code)
	}
	return code, messageRaw, true
}

// ── Stream formatting helpers ───────────────────────────────────────────────

func dsIsThinkingModel(model string) bool {
	m := strings.ToLower(model)
	return strings.Contains(m, "think") || strings.Contains(m, "r1") || strings.Contains(m, "reason")
}

func dsIsSearchModel(model string) bool {
	m := strings.ToLower(model)
	return strings.Contains(m, "search") || strings.Contains(m, "fold")
}

func dsCleanDeepSeekToken(text string) string {
	text = strings.ReplaceAll(text, "FINISHED", "")
	return dsSearchPrefixRe.ReplaceAllString(text, "")
}

func dsFormatStreamContent(raw, model string) string {
	text := dsCleanDeepSeekToken(raw)
	if !dsIsSearchModel(model) {
		return text
	}
	if strings.Contains(strings.ToLower(model), "search-silent") {
		return dsCitationRe.ReplaceAllString(text, "")
	}
	return dsCitationRe.ReplaceAllString(text, "[${1}]")
}

func dsAppendSearchCitations(searchResults []any, model string) string {
	if len(searchResults) == 0 || strings.Contains(strings.ToLower(model), "search-silent") {
		return ""
	}
	type cite struct {
		index float64
		item  map[string]any
	}
	var items []cite
	for _, raw := range searchResults {
		m := obj(raw)
		if m == nil || !dsTruthy(m["cite_index"]) {
			continue
		}
		idx := 0.0
		switch v := m["cite_index"].(type) {
		case float64:
			idx = v
		case string:
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				idx = f
			}
		}
		items = append(items, cite{idx, m})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].index < items[j].index })
	lines := make([]string, 0, len(items))
	for _, c := range items {
		lines = append(lines, fmt.Sprintf("[%s]: [%s](%s)",
			dsJSVal(c.item["cite_index"]), dsJSVal(c.item["title"]), dsJSVal(c.item["url"])))
	}
	return strings.Join(lines, "\n")
}

// ── SSE event state ─────────────────────────────────────────────────────────

type dsSSEState struct {
	model         string
	thinkingModel bool
	currentPath   string
	searchResults []any
}

type dsAction int

const (
	dsActionNormal dsAction = iota
	dsActionSkipBottom
	dsActionFinished
)

func (st *dsSSEState) applyFragmentType(frag map[string]any) {
	if frag == nil {
		return
	}
	typ := ""
	if v, ok := frag["type"]; ok && dsTruthy(v) {
		typ = strings.ToUpper(dsJSVal(v))
	}
	if typ == "THINK" {
		st.currentPath = "thinking"
	} else if typ == "ANSWER" || typ == "RESPONSE" {
		st.currentPath = "content"
	}
}

func (st *dsSSEState) handleFragment(frag map[string]any, setPathFromType bool, emit func(string)) {
	if frag == nil {
		return
	}
	if setPathFromType {
		st.applyFragmentType(frag)
	}
	content, ok := frag["content"].(string)
	if !ok || content == "" {
		return
	}
	if !setPathFromType {
		st.applyFragmentType(frag)
	}
	emit(content)
}

func dsJoinElem(v any) string {
	if v == nil {
		return ""
	}
	return dsJSVal(v)
}

func dsHandleData(st *dsSSEState, data map[string]any, emit func(string)) dsAction {
	p, _ := data["p"].(string)
	o := data["o"]
	v := data["v"]

	if vObj := obj(v); vObj != nil {
		if respVal, ok := vObj["response"]; ok && dsTruthy(respVal) {
			if resp := obj(respVal); resp != nil {
				if te, ok := resp["thinking_enabled"].(bool); ok {
					if te {
						st.currentPath = "thinking"
					} else {
						st.currentPath = "content"
					}
				}
				if fragments, ok := resp["fragments"].([]any); ok {
					for _, frag := range fragments {
						st.handleFragment(obj(frag), false, emit)
					}
				}
			}
		}
	}

	if p == "response/fragments" {
		if vArr, ok := v.([]any); ok {
			for _, frag := range vArr {
				st.handleFragment(obj(frag), true, emit)
			}
		} else if vMap := obj(v); vMap != nil {
			st.handleFragment(vMap, true, emit)
		}
	}

	if p == "response" {
		if vArr, ok := v.([]any); ok {
			for _, entry := range vArr {
				em := obj(entry)
				if em == nil || em["p"] != "response" {
					continue
				}
				if ev := obj(em["v"]); ev != nil {
					if te, ok := ev["thinking_enabled"].(bool); ok && te {
						st.currentPath = "thinking"
					}
				}
			}
		}
	}

	if p == "response/search_status" {
		return dsActionSkipBottom
	}

	if p == "response/search_results" {
		if vArr, ok := v.([]any); ok {
			if o != "BATCH" {
				st.searchResults = append([]any(nil), vArr...)
			} else {
				for _, opRaw := range vArr {
					op := obj(opRaw)
					if op == nil {
						continue
					}
					opPath, _ := op["p"].(string)
					if m := dsCiteIndexRe.FindStringSubmatch(opPath); m != nil {
						if idx, err := strconv.Atoi(m[1]); err == nil && idx >= 0 && idx < len(st.searchResults) {
							if dsTruthy(st.searchResults[idx]) {
								if sm, ok := st.searchResults[idx].(map[string]any); ok {
									sm["cite_index"] = op["v"]
								}
							}
						}
					}
				}
			}
			return dsActionSkipBottom
		}
	}

	if s, ok := v.(string); ok {
		emit(s)
	} else if p == "response" {
		if vArr, ok := v.([]any); ok {
			for _, entry := range vArr {
				em := obj(entry)
				if em == nil {
					continue
				}
				if evArr, ok := em["v"].([]any); ok {
					var sb strings.Builder
					for _, item := range evArr {
						im := obj(item)
						if im == nil {
							continue
						}
						if c := im["content"]; dsTruthy(c) {
							sb.WriteString(dsJoinElem(c))
						}
					}
					if sb.Len() > 0 {
						emit(sb.String())
					}
				}
			}
		}
	}

	if p == "response/status" {
		if vs, ok := v.(string); ok && vs == "FINISHED" {
			return dsActionFinished
		}
	}
	return dsActionNormal
}

// ── SSE transform (DeepSeek → OpenAI) ───────────────────────────────────────

type dsStreamBody struct {
	pr    *io.PipeReader
	close func()
}

func (b *dsStreamBody) Read(p []byte) (int, error) { return b.pr.Read(p) }
func (b *dsStreamBody) Close() error {
	b.close()
	return b.pr.Close()
}

func dsTransformSSE(body io.ReadCloser, model string, cleanup func()) io.ReadCloser {
	pr, pw := io.Pipe()
	streamModel := model
	if streamModel == "" {
		streamModel = "deepseek-web"
	}
	id := fmt.Sprintf("chatcmpl-%d-%s", time.Now().UnixMilli(), dsRandBase36(6))
	created := nowSec()
	emittedRole := false
	st := &dsSSEState{model: streamModel, thinkingModel: dsIsThinkingModel(streamModel)}

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	stopAll := func() {
		stopOnce.Do(func() {
			close(stopCh)
			body.Close()
		})
	}

	go func() {
		defer cleanup()
		defer stopAll()

		writeRaw := func(s string) bool {
			_, err := pw.Write([]byte(s))
			return err == nil
		}
		writeChunk := func(delta map[string]any, finish any) bool {
			b, err := dsMarshalNoEscape(map[string]any{
				"id":                 id,
				"object":             "chat.completion.chunk",
				"created":            created,
				"model":              streamModel,
				"system_fingerprint": nil,
				"choices": []any{map[string]any{
					"index": 0, "delta": delta, "finish_reason": finish, "logprobs": nil,
				}},
			})
			if err != nil {
				return false
			}
			return writeRaw("data: " + string(b) + "\n\n")
		}
		ensureRole := func() {
			if !emittedRole {
				emittedRole = true
				writeChunk(map[string]any{"role": "assistant", "content": ""}, nil)
			}
		}
		emit := func(raw string) {
			text := dsFormatStreamContent(raw, streamModel)
			if text == "" {
				return
			}
			ensureRole()
			path := st.currentPath
			if path == "" && st.thinkingModel {
				path = "thinking"
			} else if path == "" && dsIsSearchModel(streamModel) {
				path = "content"
			}
			if path == "thinking" {
				writeChunk(map[string]any{"reasoning_content": text}, nil)
			} else {
				writeChunk(map[string]any{"content": text}, nil)
			}
		}

		finished := false
		finishStream := func() {
			if finished {
				return
			}
			finished = true
			if citations := dsAppendSearchCitations(st.searchResults, streamModel); citations != "" {
				ensureRole()
				writeChunk(map[string]any{"content": "\n\n" + citations}, nil)
			}
			ensureRole()
			writeChunk(map[string]any{}, "stop")
			writeRaw("data: [DONE]\n\n")
			pw.Close()
		}

		var timer *time.Timer
		var timerC <-chan time.Time
		drainPending := false
		clearDrain := func() {
			if timer != nil {
				timer.Stop()
				timer = nil
			}
			timerC = nil
			drainPending = false
		}
		scheduleDrain := func() {
			if timer != nil {
				timer.Stop()
			}
			timer = time.NewTimer(dsFinishedDrain)
			timerC = timer.C
			drainPending = true
		}
		defer clearDrain()

		lines := make(chan string, 16)
		readErr := make(chan error, 1)
		go func() {
			defer close(lines)
			r := bufio.NewReader(body)
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					if err != io.EOF && !errors.Is(err, io.ErrClosedPipe) {
						select {
						case readErr <- err:
						default:
						}
					}
					return
				}
				select {
				case lines <- line:
				case <-stopCh:
					return
				}
			}
		}()

		for {
			select {
			case <-stopCh:
				return
			case <-timerC:
				timerC = nil
				timer = nil
				drainPending = false
				finishStream()
				return
			case line, ok := <-lines:
				if !ok {
					select {
					case err := <-readErr:
						if err != nil && !finished {
							pw.CloseWithError(err)
							return
						}
					default:
					}
					finishStream()
					return
				}
				if !strings.HasPrefix(line, "data:") {
					continue
				}
				payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if payload == "[DONE]" {
					finishStream()
					return
				}
				var data map[string]any
				if json.Unmarshal([]byte(payload), &data) != nil {
					continue
				}
				switch dsHandleData(st, data, emit) {
				case dsActionFinished:
					scheduleDrain()
				case dsActionSkipBottom:
					// continue skips the drain extension below (matches JS)
				case dsActionNormal:
					if drainPending {
						scheduleDrain()
					}
				}
			}
		}
	}()

	return &dsStreamBody{pr: pr, close: stopAll}
}

// ── Non-stream collection ───────────────────────────────────────────────────

func dsCollectSSEContent(body io.Reader, model string) (string, string, error) {
	streamModel := model
	if streamModel == "" {
		streamModel = "deepseek-web"
	}
	st := &dsSSEState{model: streamModel, thinkingModel: dsIsThinkingModel(streamModel)}
	content := ""
	reasoningContent := ""
	appendByPath := func(raw string) {
		text := dsFormatStreamContent(raw, streamModel)
		if text == "" {
			return
		}
		path := st.currentPath
		if path == "" && st.thinkingModel {
			path = "thinking"
		} else if path == "" && dsIsSearchModel(streamModel) {
			path = "content"
		}
		if path == "thinking" {
			reasoningContent += text
		} else {
			content += text
		}
	}
	sawFinished := false
	r := bufio.NewReader(body)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			break
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		var data map[string]any
		if json.Unmarshal([]byte(payload), &data) != nil {
			continue
		}
		if p, _ := data["p"].(string); p == "response/status" {
			if vs, ok := data["v"].(string); ok && vs == "FINISHED" {
				sawFinished = true
			}
		}
		dsHandleData(st, data, appendByPath)
	}
	if citations := dsAppendSearchCitations(st.searchResults, streamModel); citations != "" {
		content += "\n\n" + citations
	}
	if !sawFinished {
		return "", "", errors.New("DeepSeek web session ended before completion (no FINISHED signal received) — " +
			"likely a dropped cookie session or network interruption upstream. Retry the request.")
	}
	return content, reasoningContent, nil
}

// ── Prompt builders ─────────────────────────────────────────────────────────

// dsJoinText mirrors Array.prototype.join's treatment of a member: null and
// undefined become empty strings, everything else String(value).
func dsJoinText(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return dsJSVal(v)
}

func dsExtractMessageText(content any) string {
	if list, ok := content.([]any); ok {
		var parts []string
		for _, item := range list {
			im := obj(item)
			if im == nil || im["type"] != "text" {
				continue
			}
			parts = append(parts, dsJoinText(im["text"]))
		}
		return strings.Join(parts, "\n")
	}
	if !dsTruthy(content) {
		return ""
	}
	switch x := content.(type) {
	case string:
		return x
	case float64:
		return dsNumStr(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		// JS String(object) for plain objects and other non-array values.
		return "[object Object]"
	}
}

type dsTurn struct {
	role string
	text string
}

func dsMessagesToPrompt(messages []any, historyWindow float64) string {
	if len(messages) == 0 {
		return ""
	}
	var systemParts []string
	var conversation []dsTurn
	callNameByID := map[string]string{}
	lastUserContent := ""
	for _, raw := range messages {
		m := obj(raw)
		if m == nil {
			continue
		}
		text := strings.TrimSpace(dsExtractMessageText(m["content"]))
		role, _ := m["role"].(string)
		switch role {
		case "system":
			if text != "" {
				systemParts = append(systemParts, text)
			}
		case "user", "assistant":
			if text != "" {
				conversation = append(conversation, dsTurn{role, text})
			}
			if role == "user" {
				lastUserContent = text
			}
			if calls, ok := m["tool_calls"].([]any); ok {
				for _, c := range calls {
					cm := obj(c)
					if cm == nil {
						continue
					}
					fn := obj(cm["function"])
					if fn == nil {
						continue
					}
					if name, ok := fn["name"].(string); ok && dsTruthy(cm["id"]) {
						callNameByID[dsJSVal(cm["id"])] = name
					}
				}
			}
		case "tool":
			if text != "" {
				name := ""
				if id, ok := m["tool_call_id"].(string); ok && id != "" {
					name = callNameByID[id]
				}
				if name == "" && dsTruthy(m["name"]) {
					name = dsJSVal(m["name"])
				}
				if name == "" {
					name = "tool"
				}
				conversation = append(conversation, dsTurn{"tool", fmt.Sprintf("(%s) %s", name, text)})
			}
		}
	}
	var parts []string
	if len(systemParts) > 0 {
		parts = append(parts, strings.Join(systemParts, "\n\n"))
	}
	effectiveWindow := 0.0
	if historyWindow > 0 {
		effectiveWindow = historyWindow
	} else if len(conversation) > 1 {
		effectiveWindow = dsAutoHistoryWindow
	}
	if effectiveWindow > 0 && len(conversation) > 1 {
		w := int(effectiveWindow)
		if w < 1 {
			w = 1
		}
		start := len(conversation) - w
		if start < 0 {
			start = 0
		}
		var turns []string
		for _, t := range conversation[start:] {
			switch t.role {
			case "assistant":
				turns = append(turns, "Assistant: "+t.text)
			case "tool":
				turns = append(turns, "Tool result "+t.text)
			default:
				turns = append(turns, "User: "+t.text)
			}
		}
		parts = append(parts, strings.Join(turns, "\n\n"))
	} else if lastUserContent != "" {
		parts = append(parts, lastUserContent)
	}
	return dsImageMarkdownRe.ReplaceAllString(strings.Join(parts, "\n\n"), "")
}

// ── Tool-call response builder ──────────────────────────────────────────────

func dsBuildToolAwareOpenAIResult(stream bool, clientModel, content, reasoningContent string, toolCalls []map[string]any) *port.UpstreamResponse {
	hasCalls := len(toolCalls) > 0
	finishReason := "stop"
	if hasCalls {
		finishReason = "tool_calls"
	}
	id := fmt.Sprintf("chatcmpl-%d", time.Now().UnixMilli())
	created := nowSec()
	if stream {
		var sb strings.Builder
		emit := func(delta map[string]any, finish any) {
			b, _ := dsMarshalNoEscape(map[string]any{
				"id":                 id,
				"object":             "chat.completion.chunk",
				"created":            created,
				"model":              clientModel,
				"system_fingerprint": nil,
				"choices": []any{map[string]any{
					"index": 0, "delta": delta, "finish_reason": finish, "logprobs": nil,
				}},
			})
			sb.WriteString("data: ")
			sb.Write(b)
			sb.WriteString("\n\n")
		}
		emit(map[string]any{"role": "assistant", "content": ""}, nil)
		if reasoningContent != "" {
			emit(map[string]any{"reasoning_content": reasoningContent}, nil)
		}
		if content != "" {
			emit(map[string]any{"content": content}, nil)
		}
		if hasCalls {
			calls := make([]any, 0, len(toolCalls))
			for i, tc := range toolCalls {
				fn := obj(tc["function"])
				calls = append(calls, map[string]any{
					"index": i, "id": tc["id"], "type": "function",
					"function": map[string]any{"name": fn["name"], "arguments": fn["arguments"]},
				})
			}
			emit(map[string]any{"tool_calls": calls}, nil)
		}
		emit(map[string]any{}, finishReason)
		sb.WriteString("data: [DONE]\n\n")
		return rawResult(http.StatusOK, "text/event-stream", []byte(sb.String()))
	}
	message := map[string]any{"role": "assistant", "content": content}
	if reasoningContent != "" {
		message["reasoning_content"] = reasoningContent
	}
	if hasCalls {
		message["tool_calls"] = toolCalls
		if content == "" {
			message["content"] = nil
		}
	}
	out := map[string]any{
		"id":      id,
		"object":  "chat.completion",
		"created": created,
		"model":   clientModel,
		"choices": []any{map[string]any{
			"index": 0, "message": message, "finish_reason": finishReason, "logprobs": nil,
		}},
		"usage": map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
	}
	b, _ := dsMarshalNoEscape(out)
	return rawResult(http.StatusOK, "application/json", b)
}

// ── Executor ────────────────────────────────────────────────────────────────

func (e *HTTPExecutor) executeDeepSeekWeb(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var bodyObj map[string]any
	if err := json.Unmarshal(call.Body, &bodyObj); err != nil {
		return dsErrorResponse(http.StatusBadRequest, "invalid request body", nil), nil
	}
	requestedTools, _ := bodyObj["tools"].([]any)
	hasTools := len(requestedTools) > 0
	nonce := ""
	toolSystemPrompt := ""
	if hasTools {
		nonce = translator.NewWebToolNonce()
		toolSystemPrompt = translator.SerializeDeepSeekToolPrompt(requestedTools, nonce)
	}
	messages := arr(bodyObj["messages"])
	promptMessages := messages
	if toolSystemPrompt != "" {
		promptMessages = append([]any{map[string]any{"role": "system", "content": toolSystemPrompt}}, messages...)
	}
	userToken := dsExtractUserToken(firstNonEmpty(call.APIKey, call.Secret))
	if userToken == "" {
		return dsErrorResponse(http.StatusBadRequest,
			"Missing userToken — paste it from DeepSeek localStorage "+
				"(DevTools → Application → Local Storage → chat.deepseek.com → userToken)", nil), nil
	}
	resp, err := e.dsExecuteChat(ctx, call, bodyObj, userToken, messages, promptMessages,
		requestedTools, hasTools, nonce, toolSystemPrompt)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, dsPowAbortedErr) || ctx.Err() == context.Canceled {
			return dsErrorResponse(499, "Request cancelled", nil), nil
		}
		return dsErrorResponse(http.StatusBadGateway, "DeepSeek error: "+err.Error(), nil), nil
	}
	return resp, nil
}

func (e *HTTPExecutor) dsExecuteChat(ctx context.Context, call port.UpstreamCall, bodyObj map[string]any,
	userToken string, messages, promptMessages, requestedTools []any, hasTools bool, nonce, toolSystemPrompt string) (*port.UpstreamResponse, error) {
	model := call.Model
	modelType, thinkingEnabled, searchEnabled := dsResolveModelOptions(model, bodyObj)
	p := psd(call)
	persistSession := false
	if v, ok := p["persistSession"].(bool); ok {
		persistSession = v
	}
	historyWindow := 0.0
	if v, ok := p["historyWindow"].(float64); ok && v > 0 {
		historyWindow = v
	}
	refFileIDs := []any{}
	if v, ok := bodyObj["ref_file_ids"].([]any); ok {
		refFileIDs = v
	}

	accessToken, err := e.dsAcquireAccessToken(ctx, call, userToken)
	if err != nil {
		return nil, err
	}
	var prompt string
	if hasTools {
		prompt = translator.BuildToolConversationPrompt(messages, toolSystemPrompt)
	} else {
		prompt = dsMessagesToPrompt(promptMessages, historyWindow)
	}

	var sessionID string
	reusedSession := false
	if persistSession {
		if cached, ok := dsSessionGet(userToken); ok {
			sessionID = cached
			reusedSession = true
		} else {
			sid, err := e.dsCreateSession(ctx, call, accessToken)
			if err != nil {
				return nil, err
			}
			dsSessionSet(userToken, sid)
			sessionID = sid
		}
	} else {
		sid, err := e.dsCreateSession(ctx, call, accessToken)
		if err != nil {
			return nil, err
		}
		sessionID = sid
	}

	perform := func(sid, completionPrompt string) (*http.Response, error) {
		return e.dsPerformCompletion(ctx, call, accessToken, sid, modelType, completionPrompt,
			thinkingEnabled, searchEnabled, refFileIDs)
	}

	resp, err := perform(sessionID, prompt)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 && persistSession && reusedSession {
		resp.Body.Close()
		dsSessionDelete(userToken)
		sid, err := e.dsCreateSession(ctx, call, accessToken)
		if err != nil {
			return nil, err
		}
		sessionID = sid
		dsSessionSet(userToken, sessionID)
		reusedSession = false
		resp, err = perform(sessionID, prompt)
		if err != nil {
			return nil, err
		}
	}

	if resp.StatusCode/100 != 2 {
		status := resp.StatusCode
		errMsg := fmt.Sprintf("DeepSeek API error (%d)", status)
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			dsTokenDelete(userToken)
			errMsg = "DeepSeek token expired — get a fresh userToken from localStorage."
		} else if status == http.StatusTooManyRequests {
			errMsg = "DeepSeek rate limited. Wait and retry."
		}
		raw, _ := dsReadAllDecoded(resp)
		resp.Body.Close()
		var errBody map[string]any
		if json.Unmarshal(raw, &errBody) == nil {
			if code, ok := errBody["code"]; ok && dsTruthy(code) {
				errMsg = fmt.Sprintf("DeepSeek error %s: %s", dsJSVal(code), dsJSVal(errBody["msg"]))
			}
		}
		if persistSession {
			dsSessionDelete(userToken)
		}
		go e.dsDeleteSession(call, accessToken, sessionID)
		return dsErrorResponse(status, errMsg, nil), nil
	}

	ct := resp.Header.Get("Content-Type")
	if strings.Contains(ct, "application/json") {
		raw, readErr := dsReadAllDecoded(resp)
		resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		var j map[string]any
		if json.Unmarshal(raw, &j) == nil {
			if code, message, ok := dsParseErrorPayload(j); ok {
				errMsg := fmt.Sprintf("DeepSeek error %s: %s", dsNumStr(code), message)
				status := http.StatusBadGateway
				if code == 40003 {
					status = http.StatusUnauthorized
					dsTokenDelete(userToken)
				} else if code == 40002 {
					status = http.StatusTooManyRequests
				}
				if persistSession {
					dsSessionDelete(userToken)
				}
				go e.dsDeleteSession(call, accessToken, sessionID)
				return dsErrorResponse(status, errMsg, dsNumJSON(code)), nil
			}
			if !persistSession {
				go e.dsDeleteSession(call, accessToken, sessionID)
			}
			return rawResult(http.StatusOK, "application/json", raw), nil
		}
		resp.Body = io.NopCloser(bytes.NewReader(raw))
	}

	cleanup := func() {
		if persistSession {
			return
		}
		e.dsDeleteSession(call, accessToken, sessionID)
	}
	clientModel := strings.TrimSpace(model)
	if clientModel == "" {
		clientModel = "deepseek-web"
	}

	if hasTools {
		content, reasoningContent, err := dsCollectSSEContent(resp.Body, clientModel)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		parsedContent, toolCalls := translator.ParseDeepSeekToolCalls(content,
			fmt.Sprintf("call-%d", time.Now().UnixMilli()), requestedTools, nonce)
		repairFailed := func(message string) (*port.UpstreamResponse, error) {
			cleanup()
			return dsErrorResponse(http.StatusBadGateway, message, nil), nil
		}
		if translator.HasMalformedDeepSeekToolIntent(parsedContent, requestedTools) {
			dsSessionDelete(userToken)
			e.dsDeleteSession(call, accessToken, sessionID)
			sid, err := e.dsCreateSession(ctx, call, accessToken)
			if err != nil {
				return nil, err
			}
			sessionID = sid
			if persistSession {
				dsSessionSet(userToken, sessionID)
			}
			repairPrompt := strings.Join([]string{
				prompt,
				"Your previous response used an invalid tool envelope and was rejected.",
				"Retry the requested next action from scratch. Follow the client tool contract exactly, " +
					"including its _nonce binding and argument schema. Do not emit bare JSON or unbound DSML.",
			}, "\n\n")
			resp, err = perform(sessionID, repairPrompt)
			if err != nil {
				return nil, err
			}
			if resp.StatusCode/100 != 2 {
				resp.Body.Close()
				return repairFailed("DeepSeek tool-call repair request failed.")
			}
			content, reasoningContent, err = dsCollectSSEContent(resp.Body, clientModel)
			resp.Body.Close()
			if err != nil {
				return nil, err
			}
			parsedContent, toolCalls = translator.ParseDeepSeekToolCalls(content,
				fmt.Sprintf("call-%d", time.Now().UnixMilli()), requestedTools, nonce)
			if translator.HasMalformedDeepSeekToolMarkup(parsedContent) {
				return repairFailed("DeepSeek emitted an invalid tool call after repair.")
			}
		}
		cleanup()
		return dsBuildToolAwareOpenAIResult(call.Stream, clientModel, parsedContent, reasoningContent, toolCalls), nil
	}

	if call.Stream {
		streamBody := dsTransformSSE(resp.Body, clientModel, cleanup)
		return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "text/event-stream", Body: streamBody}, nil
	}

	content, reasoningContent, err := dsCollectSSEContent(resp.Body, clientModel)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	cleanup()
	message := map[string]any{"role": "assistant", "content": content}
	if reasoningContent != "" {
		message["reasoning_content"] = reasoningContent
	}
	respModel := model
	if respModel == "" {
		respModel = modelType
	}
	out := map[string]any{
		"id":      fmt.Sprintf("chatcmpl-%d", time.Now().UnixMilli()),
		"object":  "chat.completion",
		"created": nowSec(),
		"model":   respModel,
		"choices": []any{map[string]any{
			"index": 0, "message": message, "finish_reason": "stop", "logprobs": nil,
		}},
		"usage": map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
	}
	b, _ := dsMarshalNoEscape(out)
	return rawResult(http.StatusOK, "application/json", b), nil
}
