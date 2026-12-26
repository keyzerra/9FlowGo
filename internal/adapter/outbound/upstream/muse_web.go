// Port of 9router open-sse/executors/muse-web.js + muse-web/session.js +
// muse-web/prompt.js. HTTP-only port: cookie parsing, /api/session renewal, VM
// wake and prompt flattening are ported; the Playwright DOM automation (chat +
// media) is replaced by the source's missing-browser 503.
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

const (
	museSiteURL          = "https://muse.ai"
	museNewThreadURL     = museSiteURL + "/thread/new"
	museSessionAPI       = museSiteURL + "/api/session"
	museVMWakeAPI        = museSiteURL + "/api/hatch/vm/wake"
	museDefaultModelID   = "muse-chat"
	museSessionTimeoutMS = 15000
)

const museUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36"

const museWebBrowserMsg = "Muse Web needs a Chrome/Chromium binary. Install Google Chrome, set NINEROUTER_BROWSER_BIN " +
	"or CHROME_PATH to an existing Chrome, or run `npx playwright-core install chromium`."

var museSessionCookies = []string{"hatch_sess", "hatch_gw", "hatch_vml", "hatch_native_auth_device"}

func init() { customExecutors[catalog.ExecutorMuseWeb] = (*HTTPExecutor).executeMuseWeb }

// museErr kinds mapping to HTTP statuses.
type museErr struct {
	kind string // auth | quota | timeout | upstream
	msg  string
}

func (e *museErr) Error() string { return e.msg }

func museStatForError(err error) int {
	var me *museErr
	if errors.As(err, &me) {
		switch me.kind {
		case "auth":
			return http.StatusUnauthorized
		case "quota":
			return http.StatusTooManyRequests
		case "timeout":
			return http.StatusGatewayTimeout
		case "upstream":
			return http.StatusBadGateway
		}
	}
	low := strings.ToLower(err.Error())
	if strings.Contains(low, "abort") {
		return 499
	}
	return http.StatusInternalServerError
}

type musePair struct{ name, value string }

func museParseCookiePairs(raw string) []musePair {
	var out []musePair
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		eq := strings.Index(part, "=")
		if eq == -1 {
			continue
		}
		name := strings.TrimSpace(part[:eq])
		value := strings.TrimSpace(part[eq+1:])
		if name == "" || value == "" {
			continue
		}
		if cookieAttributeNames[strings.ToLower(name)] {
			continue
		}
		out = append(out, musePair{name, value})
	}
	return out
}

func museCookieHeaderOf(pairs []musePair) string {
	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		if p.value != "" {
			parts = append(parts, p.name+"="+p.value)
		}
	}
	return strings.Join(parts, "; ")
}

// resolveMuseCookie mirrors resolveMuseCookie.
func resolveMuseCookie(call port.UpstreamCall) (string, error) {
	direct := strings.TrimSpace(call.Secret)
	fallback := strings.TrimSpace(psdString(call, "cookie"))
	raw := direct
	if raw == "" {
		raw = fallback
	}
	norm, err := normalizeCookieHeaderInput(raw)
	if err != nil {
		return "", &museErr{kind: "auth", msg: err.Error()}
	}
	return norm, nil
}

func museParseSetCookieLine(line string) (string, string) {
	first := strings.TrimSpace(strings.Split(line, ";")[0])
	eq := strings.Index(first, "=")
	if eq <= 0 {
		return "", ""
	}
	return strings.TrimSpace(first[:eq]), strings.TrimSpace(first[eq+1:])
}

type museSessionResult struct {
	cookieHeader string
	meta         map[string]any
}

// renewMuseSession mirrors renewSession: /api/session rotation + VM wake.
func (e *HTTPExecutor) renewMuseSession(ctx context.Context, call port.UpstreamCall, rawCookieHeader string) (*museSessionResult, error) {
	jar := map[string]string{}
	var order []string
	add := func(name, value string) {
		if _, ok := jar[name]; !ok {
			order = append(order, name)
		}
		jar[name] = value
	}
	for _, p := range museParseCookiePairs(rawCookieHeader) {
		add(p.name, p.value)
	}
	headerOfJar := func() string {
		pairs := make([]musePair, 0, len(order))
		for _, n := range order {
			pairs = append(pairs, musePair{n, jar[n]})
		}
		return museCookieHeaderOf(pairs)
	}

	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(museSessionTimeoutMS)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, museSessionAPI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", museUserAgent)
	req.Header.Set("Origin", museSiteURL)
	req.Header.Set("Referer", museNewThreadURL)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cookie", headerOfJar())
	resp, err := e.send(ctx, call, req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &museErr{kind: "upstream", msg: "muse.ai session endpoint unreachable: " + err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &museErr{kind: "auth", msg: fmt.Sprintf("muse.ai session rejected (HTTP %d); cookies are no longer valid", resp.StatusCode)}
	}
	if resp.StatusCode >= 400 {
		return nil, &museErr{kind: "upstream", msg: fmt.Sprintf("muse.ai session endpoint returned HTTP %d", resp.StatusCode)}
	}
	for _, line := range resp.Header.Values("Set-Cookie") {
		name, value := museParseSetCookieLine(line)
		if value != "" {
			add(name, value)
		}
	}
	var bodyJSON map[string]any
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&bodyJSON)
	}
	meta := map[string]any{}
	if bodyJSON != nil {
		meta["session_status"] = bodyJSON["status"]
		meta["vm_id"] = bodyJSON["vm_id"]
		meta["vm_state"] = bodyJSON["vm_state"]
	}

	vmID, _ := meta["vm_id"].(string)
	vmState, _ := meta["vm_state"].(string)
	if vmID != "" && vmState != "DISABLED" {
		wakeBody, _ := json.Marshal(map[string]any{
			"vm_id":              vmID,
			"retry_count":        0,
			"connect_attempt_id": randomUUID(),
		})
		wakeCtx, wakeCancel := context.WithTimeout(ctx, time.Duration(museSessionTimeoutMS)*time.Millisecond)
		wreq, err := http.NewRequestWithContext(wakeCtx, http.MethodPost, museVMWakeAPI, bytes.NewReader(wakeBody))
		if err == nil {
			wreq.Header.Set("User-Agent", museUserAgent)
			wreq.Header.Set("Origin", museSiteURL)
			wreq.Header.Set("Referer", museNewThreadURL)
			wreq.Header.Set("Content-Type", "application/json")
			wreq.Header.Set("Cookie", headerOfJar())
			wresp, werr := e.send(ctx, call, wreq)
			if werr == nil && wresp != nil {
				meta["vm_wake_ok"] = wresp.StatusCode == 200
				wresp.Body.Close()
			} else {
				meta["vm_wake_ok"] = false
			}
		} else {
			meta["vm_wake_ok"] = false
		}
		wakeCancel()
	}
	if st, ok := meta["session_status"].(string); ok && st != "" && st != "assigned" {
		meta["warning"] = fmt.Sprintf("session status %q", st)
	}
	return &museSessionResult{cookieHeader: headerOfJar(), meta: meta}, nil
}

func museContentToText(content any, images *[]string) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, p := range c {
			pm := obj(p)
			if pm == nil {
				continue
			}
			t := str(pm, "type")
			if t == "text" || t == "input_text" || t == "output_text" {
				if txt, _ := pm["text"].(string); txt != "" {
					parts = append(parts, txt)
				}
			} else if t == "image_url" || t == "input_image" {
				ref := ""
				switch iu := pm["image_url"].(type) {
				case string:
					ref = iu
				case map[string]any:
					ref, _ = iu["url"].(string)
				}
				if ref != "" {
					*images = append(*images, ref)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

var museRoleLabels = map[string]string{
	"system": "System", "developer": "System", "user": "User", "assistant": "Assistant", "tool": "Tool",
}

// museFlattenMessages mirrors flattenMessages.
func museFlattenMessages(messages []any) (string, []string) {
	type turn struct{ role, text string }
	var images []string
	var turns []turn
	for _, x := range messages {
		m := obj(x)
		if m == nil {
			continue
		}
		role := str(m, "role")
		if role == "" {
			role = "user"
		}
		text := strings.TrimSpace(museContentToText(m["content"], &images))
		if text != "" {
			turns = append(turns, turn{role, text})
		}
	}
	if len(turns) == 0 {
		return "", images
	}
	if len(turns) == 1 && turns[0].role == "user" {
		return turns[0].text, images
	}
	blocks := make([]string, 0, len(turns)+1)
	for _, t := range turns {
		label := museRoleLabels[t.role]
		if label == "" {
			label = t.role
		}
		blocks = append(blocks, "["+label+"]\n"+t.text)
	}
	blocks = append(blocks, "[Instruction]\nContinue the conversation above and reply as the Assistant to the last "+
		"User message. Output only the reply.")
	return strings.Join(blocks, "\n\n"), images
}

// executeMuseWeb port: tool guards, prompt flatten, cookie + session renewal,
// then the missing-browser 503.
func (e *HTTPExecutor) executeMuseWeb(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return webPlainErrResponse(http.StatusBadRequest, "Invalid JSON body"), nil
	}
	if body == nil {
		body = map[string]any{}
	}
	if tools := body["tools"]; tools != nil {
		if list, ok := tools.([]any); !ok || len(list) > 0 {
			return webPlainErrResponse(http.StatusBadRequest, "Muse Web does not support OpenAI function tools"), nil
		}
	}
	if functions := body["functions"]; functions != nil {
		if list, ok := functions.([]any); !ok || len(list) > 0 {
			return webPlainErrResponse(http.StatusBadRequest, "Muse Web does not support legacy function tools"), nil
		}
	}
	flat, _ := museFlattenMessages(arr(body["messages"]))
	if flat == "" {
		return webPlainErrResponse(http.StatusBadRequest, "No user message found"), nil
	}

	rawCookie, err := resolveMuseCookie(call)
	if err != nil {
		return webPlainErrResponse(http.StatusUnauthorized, err.Error()), nil
	}
	if rawCookie == "" {
		return webPlainErrResponse(http.StatusUnauthorized, "Missing muse.ai cookies"), nil
	}
	if _, err := e.renewMuseSession(ctx, call, rawCookie); err != nil {
		return webPlainErrResponse(museStatForError(err), err.Error()), nil
	}
	// Playwright browser pool acquisition is unavailable in an HTTP-only build.
	return webPlainErrResponse(http.StatusServiceUnavailable, museWebBrowserMsg), nil
}

// museWebMedia is the media adapter for muse-web: both image and video require
// the browser pool, so after cookie/session checks it returns the same 503.
func (r *mediaReq) museWebMedia(ctx context.Context) (*port.UpstreamResponse, error) {
	rawCookie, err := resolveMuseCookie(r.call)
	if err != nil {
		return nil, &upstreamErr{status: http.StatusUnauthorized, msg: err.Error()}
	}
	if rawCookie == "" {
		return nil, &upstreamErr{status: http.StatusUnauthorized, msg: "Missing muse.ai cookies"}
	}
	if _, err := r.e.renewMuseSession(ctx, r.call, rawCookie); err != nil {
		return nil, &upstreamErr{status: museStatForError(err), msg: err.Error()}
	}
	return nil, &upstreamErr{status: http.StatusServiceUnavailable, msg: museWebBrowserMsg}
}
