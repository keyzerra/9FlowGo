package http

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Port of 9router src/lib/mimoLoginSession.js and the two routes of
// src/app/api/oauth/xiaomi-mimo/login/{start,status}.
//
// The login walks the MiMo Desktop surface server-side: me → account SSO →
// serviceLogin SPA. The session (region + accumulated cookie jar) travels in
// the httpOnly 9r_mimo_login cookie between hops; the browser's own account
// traffic passes through this server (src/proxy.js) so the jar fills in. When
// the jar holds a passToken the status route reports done with the identity.

const (
	mimoAccountHost   = "account.xiaomi.com"
	mimoSessionCookie = "9r_mimo_login"
	mimoSessionTTL    = 15 * time.Minute
	mimoAPIUA         = "miNative PC/Normal Windows_NT/10.0.19045 SDKV/1.0.0 DEVT/PC DEVS/Windows APP/miaccount_desktop APPV/0.1.0"
	mimoSSOUA         = "MiClaw/1.0"
	mimoProxyPrefix   = "/__mimo_login/mimo"

	mimoKEEPOnOverflow = `^(passToken|userId|cUserId|serviceToken|.*_serviceToken|.*_ph|.*_slh|deviceId)$`
)

var mimoRegions = map[string]string{
	"cn":  "https://mimo-server-cn.xiaomimimo.com",
	"sgp": "https://mimo-server-sgp.xiaomimimo.com",
	"ams": "https://mimo-server-ams.xiaomimimo.com",
	"ru":  "https://mimo-server-ru.xiaomimimo.com",
	"in":  "https://mimo-server-in.xiaomimimo.com",
}

const mimoDefaultRegion = "sgp"

// mimoAppPrefixes are the paths that never belong to the account proxy.
var mimoAppPrefixes = []string{"/_next/", "/api/", "/dashboard", "/v1/", "/v1beta/",
	"/login", "/__mimo_login/", "/i18n/", "/icons/", "/providers/"}

func mimoResolveRegionBase(region string) string {
	if base, ok := mimoRegions[strings.ToLower(region)]; ok {
		return base
	}
	return mimoRegions[mimoDefaultRegion]
}

type mimoCookie struct {
	name, value, domain, path string
}

type mimoSession struct {
	state        string
	region       string
	proxyURL     string
	jar          map[string]mimoCookie
	status       string
	createdAt    time.Time
	upstreamBase string
}

// mimoSessions is the server-side store. The original keeps state in the cookie;
// a single Go process can hold it in memory, keyed by the state.
var mimoSessions = struct {
	sync.Mutex
	m map[string]*mimoSession
}{m: map[string]*mimoSession{}}

func mimoNewSession(region string) *mimoSession {
	if _, ok := mimoRegions[strings.ToLower(region)]; !ok {
		region = mimoDefaultRegion
	}
	s := &mimoSession{state: randomID(), region: region, jar: map[string]mimoCookie{},
		status: "pending", createdAt: time.Now(), upstreamBase: mimoResolveRegionBase(region)}
	mimoSessions.Lock()
	mimoSessions.m[s.state] = s
	mimoSessions.Unlock()
	return s
}

func mimoGetSession(state string) *mimoSession {
	mimoSessions.Lock()
	defer mimoSessions.Unlock()
	s := mimoSessions.m[state]
	if s == nil || time.Since(s.createdAt) > mimoSessionTTL {
		if s != nil {
			delete(mimoSessions.m, state)
		}
		return nil
	}
	return s
}

func mimoSessionFromRequest(r *http.Request) *mimoSession {
	c, err := r.Cookie(mimoSessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(c.Value, "v1."))
	if err != nil {
		return nil
	}
	var payload struct {
		S string `json:"s"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	return mimoGetSession(payload.S)
}

func mimoAttachCookie(w http.ResponseWriter, s *mimoSession) {
	raw, _ := json.Marshal(map[string]string{"s": s.state})
	http.SetCookie(w, &http.Cookie{Name: mimoSessionCookie, Value: "v1." + base64.RawURLEncoding.EncodeToString(raw),
		Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 900})
}

func mimoCookieDomainMatch(cookieDomain, host string) bool {
	d := strings.ToLower(strings.TrimPrefix(cookieDomain, "."))
	h := strings.ToLower(host)
	return h == d || strings.HasSuffix(h, "."+d)
}

func mimoAbsorbCookies(s *mimoSession, resp *http.Response, requestURL string) {
	u, err := url.Parse(requestURL)
	if err != nil {
		return
	}
	for _, raw := range resp.Header.Values("Set-Cookie") {
		parts := strings.Split(raw, ";")
		nv := strings.SplitN(strings.TrimSpace(parts[0]), "=", 2)
		if len(nv) != 2 {
			continue
		}
		name, value := strings.TrimSpace(nv[0]), strings.TrimSpace(nv[1])
		basePath := "/"
		if u.Path != "" {
			if i := strings.LastIndex(u.Path, "/"); i >= 0 {
				basePath = u.Path[:i+1]
			}
		}
		c := mimoCookie{name: name, value: value, domain: u.Hostname(), path: basePath}
		expired := value == "EXPIRED"
		for _, f := range parts[1:] {
			kv := strings.SplitN(strings.TrimSpace(f), "=", 2)
			k := strings.ToLower(strings.TrimSpace(kv[0]))
			v := ""
			if len(kv) == 2 {
				v = strings.TrimSpace(kv[1])
			}
			switch k {
			case "domain":
				if v != "" {
					c.domain = strings.TrimPrefix(v, ".")
				}
			case "path":
				if v != "" {
					c.path = v
				}
			case "max-age":
				if n, err := time.ParseDuration(v + "s"); err == nil && n <= 0 {
					expired = true
				}
			}
		}
		key := c.name + "|" + c.domain + "|" + c.path
		if expired || value == "" {
			delete(s.jar, key)
		} else {
			s.jar[key] = c
		}
	}
}

func mimoCookieHeader(s *mimoSession, targetURL string) string {
	u, err := url.Parse(targetURL)
	if err != nil {
		return ""
	}
	var parts []string
	for _, c := range s.jar {
		if !mimoCookieDomainMatch(c.domain, u.Hostname()) {
			continue
		}
		if !strings.HasPrefix(u.Path, c.path) {
			continue
		}
		parts = append(parts, c.name+"="+c.value)
	}
	return strings.Join(parts, "; ")
}

// mimoIdentity mirrors readSessionIdentity.
func mimoIdentity(s *mimoSession) (passToken, userID, cUserID string) {
	pick := func(name string) string {
		for _, c := range s.jar {
			if c.name == name && mimoCookieDomainMatch(c.domain, mimoAccountHost) {
				return c.value
			}
		}
		return ""
	}
	passToken = pick("passToken")
	if passToken == "" || passToken == "EXPIRED" {
		return "", "", ""
	}
	return passToken, pick("userId"), pick("cUserId")
}

// mimoHop is one start-flow hop: no redirect following, cookie jar updated.
func mimoHop(ctx context.Context, s *mimoSession, target, ua string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/json,*/*")
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	mimoAbsorbCookies(s, resp, target)
	return resp, nil
}

// mimoLoginStart mirrors POST /api/oauth/xiaomi-mimo/login/start.
func (s *Server) mimoLoginStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Region string `json:"region"`
	}
	_ = decode(r, &in)
	region := strings.ToLower(strings.TrimSpace(in.Region))
	switch region {
	case "cn", "sgp", "ams", "ru", "in":
	default:
		region = "cn"
	}
	sess := mimoNewSession(region)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	meURL := sess.upstreamBase + "/api/user/xiaomi/me"
	meResp, err := mimoHop(ctx, sess, meURL, mimoAPIUA)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	meResp.Body.Close()
	ssoLoc := meResp.Header.Get("Location")
	if ssoLoc == "" || !strings.Contains(ssoLoc, "account.xiaomi.com") {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("Unexpected me response (%d) — no account redirect", meResp.StatusCode)})
		return
	}
	loginResp, err := mimoHop(ctx, sess, ssoLoc, mimoSSOUA)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	loginResp.Body.Close()
	pageLoc := loginResp.Header.Get("Location")
	if pageLoc == "" {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("Unexpected serviceLogin response (%d)", loginResp.StatusCode)})
		return
	}
	pageURL, err := url.Parse(pageLoc)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	if pageURL.Host == "" {
		pageURL, _ = url.Parse("https://account.xiaomi.com" + pageLoc)
	}
	origin := mimoRequestOrigin(r)
	proxiedPath := mimoRewriteBases(pageURL.Path+pageURL.RawQuery, "toProxy", origin)
	mimoAttachCookie(w, sess)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "state": sess.state, "pageUrl": proxiedPath, "region": region})
}

func mimoRequestOrigin(r *http.Request) string {
	proto := r.Header.Get("X-Forwarded-Proto")
	if proto == "" {
		if r.TLS != nil {
			proto = "https"
		} else {
			proto = "http"
		}
	}
	host := r.Host
	if host == "" {
		host = "localhost:20128"
	}
	return proto + "//" + host
}

// mimoLoginStatus mirrors GET /api/oauth/xiaomi-mimo/login/status.
func (s *Server) mimoLoginStatus(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	sess := mimoSessionFromRequest(r)
	if sess == nil || (state != "" && sess.state != state) {
		writeJSON(w, http.StatusNotFound, map[string]any{"status": "expired"})
		return
	}
	if sess.status != "done" {
		if pass, _, _ := mimoIdentity(sess); pass != "" {
			sess.status = "done"
		}
	}
	if sess.status != "done" {
		mimoAttachCookie(w, sess)
		writeJSON(w, http.StatusOK, map[string]any{"status": "pending", "region": sess.region})
		return
	}
	pass, userID, cUserID := mimoIdentity(sess)
	http.SetCookie(w, &http.Cookie{Name: mimoSessionCookie, Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{"status": "done", "region": sess.region,
		"passToken": pass, "userId": nullStr(userID), "cUserId": nullStr(cUserID)})
}

// mimoRewriteBases mirrors rewriteMimoBases: mimо-server base <-> proxy base and
// account.xiaomi.com absolute URLs <-> our origin, at any URL-encoding depth.
func mimoRewriteBases(text, direction, origin string) string {
	if text == "" {
		return text
	}
	proxyBase := origin + mimoProxyPrefix
	var bases []string
	for _, b := range mimoRegions {
		bases = append(bases, b)
	}
	enc := func(s string) []string {
		out := []string{s}
		cur := s
		for i := 0; i < 3; i++ {
			cur = url.QueryEscape(cur)
			cur = strings.ReplaceAll(cur, "+", "%20")
			out = append(out, cur)
		}
		return out
	}
	replaceAll := func(in, from, to string) string {
		fromL, toL := enc(from), enc(to)
		for i := range fromL {
			in = strings.ReplaceAll(in, fromL[i], toL[i])
		}
		return in
	}
	out := text
	if direction == "toProxy" {
		for _, b := range bases {
			out = replaceAll(out, b, proxyBase)
			out = replaceAll(out, strings.ReplaceAll(b, "https://", "http://"), strings.ReplaceAll(proxyBase, "https://", "http://"))
			out = replaceAll(out, strings.ReplaceAll(b, "/", `\/`), strings.ReplaceAll(proxyBase, "/", `\/`))
		}
		for _, a := range []string{"https://account.xiaomi.com", "http://account.xiaomi.com", "//account.xiaomi.com"} {
			out = replaceAll(out, a, origin)
		}
	} else {
		upBase := bases[0]
		for _, b := range bases {
			out = replaceAll(out, proxyBase, b)
			_ = upBase
		}
		for _, a := range []string{"https://account.xiaomi.com", "https://account.xiaomi.com"} {
			out = replaceAll(out, origin, a)
		}
	}
	return out
}

func mimoIsTakeover(path string) bool { return strings.HasPrefix(path, mimoProxyPrefix+"/") }

func mimoIsAccountProxy(path string) bool {
	for _, pre := range mimoAppPrefixes {
		if path == strings.TrimSuffix(pre, "/") || strings.HasPrefix(path, strings.TrimSuffix(pre, "/")+"/") {
			return false
		}
	}
	if strings.HasPrefix(path, "/api/") {
		return false
	}
	return true
}

// mimoProxyMiddleware routes a session cookie's browser traffic: account host
// requests are forwarded (cookies absorbed into the server jar), and the
// takeover path completes the login chain.
func (s *Server) mimoProxyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/oauth/xiaomi-mimo/login/start" || r.URL.Path == "/api/oauth/xiaomi-mimo/login/status" {
			next.ServeHTTP(w, r)
			return
		}
		sess := mimoSessionFromRequest(r)
		if sess == nil {
			next.ServeHTTP(w, r)
			return
		}
		if mimoIsTakeover(r.URL.Path) {
			s.mimoTakeover(w, r, sess)
			return
		}
		if mimoIsAccountProxy(r.URL.Path) {
			s.mimoProxyAccount(w, r, sess)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// mimoTakeover mirrors runTakeover: the sts callback lands back here; when the
// jar carries a passToken the session is done.
func (s *Server) mimoTakeover(w http.ResponseWriter, r *http.Request, sess *mimoSession) {
	upstreamURL := sess.upstreamBase + strings.TrimPrefix(r.URL.Path, mimoProxyPrefix) + r.URL.RawQuery
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, upstreamURL, nil)
	if err != nil {
		http.Error(w, "mimo login proxy error", http.StatusBadGateway)
		return
	}
	req.Header.Set("User-Agent", mimoAPIUA)
	if c := mimoCookieHeader(sess, upstreamURL); c != "" {
		req.Header.Set("Cookie", c)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	if resp, err := client.Do(req); err == nil {
		mimoAbsorbCookies(sess, resp, upstreamURL)
		resp.Body.Close()
	}
	mimoAttachCookie(w, sess)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if pass, _, _ := mimoIdentity(sess); pass != "" {
		sess.status = "done"
		io.WriteString(w, mimoDonePage)
		return
	}
	io.WriteString(w, mimoPendingPage)
}

const mimoDonePage = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>登录成功 ✅</title>
<style>body{font-family:system-ui,sans-serif;display:flex;align-items:center;justify-content:center;height:100vh;margin:0;background:#111;color:#eee}
.card{padding:2rem 2.5rem;border-radius:12px;background:#1b1b1f;text-align:center;max-width:420px}
h1{font-size:1.1rem;margin:.2rem 0 .6rem}p{opacity:.8;font-size:.9rem;line-height:1.6}</style></head>
<body><div class="card"><h1>登录成功 ✅</h1><p>账号会话已捕获，可以关闭此窗口。</p><p>回到 9FlowGo 弹窗继续。</p></div>
<script>setTimeout(function(){try{window.opener&&window.opener.postMessage({mimoSession:"ok"},location.origin)}catch(e){}},300);setTimeout(function(){try{window.close()}catch(e){}},1600);</script>
</body></html>`

const mimoPendingPage = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>登录未完成</title>
<style>body{font-family:system-ui,sans-serif;display:flex;align-items:center;justify-content:center;height:100vh;margin:0;background:#111;color:#eee}
.card{padding:2rem 2.5rem;border-radius:12px;background:#1b1b1f;text-align:center;max-width:420px}
h1{font-size:1.1rem;margin:.2rem 0 .6rem}p{opacity:.8;font-size:.9rem;line-height:1.6}</style></head>
<body><div class="card"><h1>登录未完成</h1><p>未检测到有效会话，请重试。</p></div>
<script>setTimeout(function(){try{window.opener&&window.opener.postMessage({mimoSession:"ok"},location.origin)}catch(e){}},300);</script>
</body></html>`

// mimoProxyAccount mirrors proxyAccountRequest: forwards one account.xiaomi.com
// request through the server jar. The browser sees only the rewritten body.
func (s *Server) mimoProxyAccount(w http.ResponseWriter, r *http.Request, sess *mimoSession) {
	q := r.URL.Query()
	q.Del("__9r_sess")
	origin := mimoRequestOrigin(r)
	upstream := "https://" + mimoAccountHost + r.URL.Path
	if enc := q.Encode(); enc != "" {
		upstream += "?" + enc
	}
	upstream = mimoRewriteBases(upstream, "toUpstream", origin)

	body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	req, err := http.NewRequestWithContext(r.Context(), r.Method, upstream, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "mimo login proxy error", http.StatusBadGateway)
		return
	}
	for k, vs := range r.Header {
		lk := strings.ToLower(k)
		switch lk {
		case "host", "cookie", "connection", "content-length", "transfer-encoding",
			"keep-alive", "upgrade", "expect", "proxy-connection", "authorization", "proxy-authorization":
			continue
		}
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Header.Del("Referer")
	if ref := r.Header.Get("Referer"); ref != "" {
		req.Header.Set("Referer", "https://"+mimoAccountHost+"/fe/service/login")
	} else {
		req.Header.Set("Referer", "https://"+mimoAccountHost+"/fe/service/login")
	}
	if r.Header.Get("Origin") != "" {
		req.Header.Set("Origin", "https://"+mimoAccountHost)
	}
	if c := mimoCookieHeader(sess, upstream); c != "" {
		req.Header.Set("Cookie", c)
	}
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		http.Error(w, "mimo login proxy error", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	mimoAbsorbCookies(sess, resp, upstream)
	mimoAttachCookie(w, sess)
	for _, h := range []string{"Content-Type", "Cache-Control", "ETag", "Last-Modified", "Date"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	ct := resp.Header.Get("Content-Type")
	if !strings.Contains(ct, "text/") && !strings.Contains(ct, "json") && !strings.Contains(ct, "javascript") {
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if strings.Contains(ct, "json") {
		raw = bytes.ReplaceAll(raw, []byte(`\/`), []byte(`/`))
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.WriteString(w, mimoRewriteBases(string(raw), "toProxy", origin))
}

// mimoProxyLocalProbe probes the common local HTTP proxy ports for the
// non-CN regions (start route's egress selection). nil means direct.
func mimoProxyLocalProbe() string {
	for _, port := range []int{10808, 10809, 7890, 7891, 1080, 1081, 8080, 8888} {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 500*time.Millisecond)
		if err == nil {
			conn.Close()
			return fmt.Sprintf("http://127.0.0.1:%d", port)
		}
	}
	return ""
}
