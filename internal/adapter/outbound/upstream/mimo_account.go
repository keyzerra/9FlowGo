package upstream

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // MiMo Desktop cookie store

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/shared/mimoAccount.js — MiMo account-service
// session (passToken → Xiaomi SSO → serviceToken cookie).

var mimoAPIBaseByRegion = map[string]string{
	"cn":  "https://mimo-server-cn.xiaomimimo.com",
	"sgp": "https://mimo-server-sgp.xiaomimimo.com",
	"ams": "https://mimo-server-ams.xiaomimimo.com",
	"ru":  "https://mimo-server-ru.xiaomimimo.com",
	"in":  "https://mimo-server-in.xiaomimimo.com",
}

var mimoSIDByRegion = map[string]string{"cn": "mimopc", "sgp": "mimosgp", "ams": "mimoams", "ru": "mimoru", "in": "mimoin"}

const (
	mimoAccountHost = "account.xiaomi.com"
	MimoAPIUA       = "miNative PC/Normal Windows_NT/10.0.19045 SDKV/1.0.0 DEVT/PC DEVS/Windows APP/miaccount_desktop APPV/0.1.0"
	mimoSSOUA       = "MiClaw/1.0"
	mimoCookieTTL   = 30 * time.Minute
)

func mimoSID(region string) string {
	if s, ok := mimoSIDByRegion[strings.ToLower(region)]; ok {
		return s
	}
	return mimoSIDByRegion["sgp"]
}

// ResolveMimoServerBase mirrors resolveMimoServerBase.
func ResolveMimoServerBase(region string) string {
	if b, ok := mimoAPIBaseByRegion[strings.ToLower(region)]; ok {
		return b
	}
	return mimoAPIBaseByRegion["sgp"]
}

func mimoDesktopCookiePath() string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(home, "AppData", "Roaming", "Xiaomi MiMo", "Partitions", "xiaomi-account", "Network", "Cookies")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Xiaomi MiMo", "Partitions", "xiaomi-account", "Network", "Cookies")
	}
	return filepath.Join(home, ".config", "Xiaomi MiMo", "Partitions", "xiaomi-account", "Network", "Cookies")
}

// readMimoDesktopCookies copies the Desktop cookie DB (it may be locked) and
// reads the account.xiaomi.com jar; nil unless it holds a passToken.
func readMimoDesktopCookies() map[string]string {
	src := mimoDesktopCookiePath()
	b, err := os.ReadFile(src)
	if err != nil {
		return nil
	}
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("9r-mimo-cookies-%d-%s.db", os.Getpid(), hex.EncodeToString(rnd[:])))
	if os.WriteFile(tmp, b, 0o600) != nil {
		return nil
	}
	defer os.Remove(tmp)
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: tmp}).EscapedPath()+"?mode=ro")
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query("SELECT name, value FROM cookies WHERE host_key = ?", "."+mimoAccountHost)
	if err != nil {
		return nil
	}
	defer rows.Close()
	jar := map[string]string{}
	for rows.Next() {
		var n, v string
		if rows.Scan(&n, &v) == nil {
			jar[n] = v
		}
	}
	if jar["passToken"] == "" {
		return nil
	}
	return jar
}

// MimoDesktopPassToken mirrors readDesktopPassToken.
func MimoDesktopPassToken() (passToken, userID, cUserID string, ok bool) {
	jar := readMimoDesktopCookies()
	if jar == nil {
		return "", "", "", false
	}
	return jar["passToken"], jar["userId"], jar["cUserId"], true
}

// mimoClientSign mirrors signatureClientSign.
func mimoClientSign(nonce, ssecurity string) string {
	in := "nonce=" + nonce
	if strings.TrimSpace(ssecurity) != "" {
		in += "&" + ssecurity
	}
	sum := sha1.Sum([]byte(in))
	return url.QueryEscape(base64.StdEncoding.EncodeToString(sum[:]))
}

var reSetCookie = regexp.MustCompile(`^([^=]+)=([^;]*)`)

func absorbSetCookie(jar map[string]string, resp *http.Response) {
	for _, c := range resp.Header.Values("Set-Cookie") {
		if m := reSetCookie.FindStringSubmatch(strings.TrimSpace(c)); m != nil && m[2] != "" {
			jar[m[1]] = m[2]
		}
	}
}

// cookieHeader keeps insertion order in JS; Go maps are unordered, so the
// pairs are emitted in a stable sorted order (cookie order is not significant).
func cookieHeader(jar map[string]string) string {
	keys := make([]string, 0, len(jar))
	for k, v := range jar {
		if v != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+jar[k])
	}
	return strings.Join(parts, "; ")
}

var (
	reMimoNonce = regexp.MustCompile(`"nonce"\s*:\s*(\d+)`)
	reMimoPhSlh = regexp.MustCompile(`_(ph|slh)$`)
)

// acquireMimoServiceCookie mirrors acquireViaDesktopPhases (CN never uses
// the proxy).
func (e *HTTPExecutor) acquireMimoServiceCookie(ctx context.Context, call port.UpstreamCall, pass map[string]string, region string) string {
	if strings.ToLower(region) == "cn" {
		call.Proxy = nil
	}
	sid := mimoSID(region)
	jar := map[string]string{}
	for k, v := range pass {
		jar[k] = v
	}
	p1 := map[string]string{"userId": pass["userId"], "passToken": pass["passToken"], "cUserId": pass["cUserId"]}
	u := fmt.Sprintf("https://%s/pass/serviceLogin?_locale=zh_CN&_snsNone=true&sid=%s&_json=true", mimoAccountHost, url.QueryEscape(sid))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Cookie", cookieHeader(p1))
	req.Header.Set("User-Agent", mimoSSOUA)
	req.Header.Set("Accept", "application/json")
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return ""
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	clean := strings.TrimPrefix(string(raw), "&&&START&&&")
	nonce := ""
	if m := reMimoNonce.FindStringSubmatch(clean); m != nil {
		nonce = m[1]
	}
	var j map[string]any
	_ = json.Unmarshal([]byte(clean), &j)
	if nonce == "" && j != nil {
		nonce = jsString(j["nonce"])
	}
	code, _ := j["code"].(float64)
	loc, _ := j["location"].(string)
	ssec, _ := j["ssecurity"].(string)
	if j == nil || j["code"] == nil || code != 0 || loc == "" || nonce == "" || ssec == "" {
		return ""
	}
	absorbSetCookie(jar, resp)
	sep := "?"
	if strings.Contains(loc, "?") {
		sep = "&"
	}
	current := loc + sep + "clientSign=" + mimoClientSign(nonce, ssec)
	client, _, err := e.routeClient(call.Proxy, "")
	if err != nil {
		return ""
	}
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for hop := 0; hop < 8; hop++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, current, nil)
		if err != nil {
			break
		}
		req.Header.Set("User-Agent", mimoSSOUA)
		resp, err := noRedirect.Do(req)
		if err != nil {
			break
		}
		resp.Body.Close()
		absorbSetCookie(jar, resp)
		if l := resp.Header.Get("Location"); resp.StatusCode >= 300 && resp.StatusCode < 400 && l != "" {
			base, _ := url.Parse(current)
			next, err := base.Parse(l)
			if err != nil {
				break
			}
			current = next.String()
			continue
		}
		break
	}
	if jar["serviceToken"] == "" && jar[sid+"_serviceToken"] != "" {
		jar["serviceToken"] = jar[sid+"_serviceToken"]
	}
	if jar["serviceToken"] == "" {
		return ""
	}
	out := map[string]string{}
	for k, v := range jar {
		if v != "" && (k == "serviceToken" || k == "userId" || reMimoPhSlh.MatchString(k)) {
			out[k] = v
		}
	}
	return cookieHeader(out)
}

var mimoCookies = struct {
	sync.Mutex
	m map[string]mimoCookie
}{m: map[string]mimoCookie{}}

type mimoCookie struct {
	cookie string
	at     time.Time
}

// MimoAccountCookie mirrors getMimoAccountCookie: the cached service cookie
// for the connection's passToken (or the Desktop one); "" when unavailable.
// reason is "no-pass-token" or "sso-failed" when empty.
func (e *HTTPExecutor) MimoAccountCookie(ctx context.Context, call port.UpstreamCall) (cookie, reason string) {
	p := psd(call)
	region := psdOr(p, "region", "")
	base := ResolveMimoServerBase(region)
	var pass map[string]string
	if pt := psdOr(p, "mimoPassToken", ""); pt != "" {
		pass = map[string]string{"passToken": pt, "userId": psdOr(p, "mimoUserId", ""), "cUserId": psdOr(p, "mimoCUserId", "")}
	} else {
		pass = readMimoDesktopCookies()
	}
	if pass == nil {
		return "", "no-pass-token"
	}
	sum := sha256.Sum256([]byte(base + "|" + pass["passToken"]))
	key := hex.EncodeToString(sum[:])
	mimoCookies.Lock()
	defer mimoCookies.Unlock() // serializes SSO per process (the JS inflight map)
	if c, ok := mimoCookies.m[key]; ok && time.Since(c.at) < mimoCookieTTL {
		return c.cookie, ""
	}
	c := e.acquireMimoServiceCookie(ctx, call, pass, region)
	if c == "" {
		return "", "sso-failed"
	}
	mimoCookies.m[key] = mimoCookie{cookie: c, at: time.Now()}
	return c, ""
}

// InvalidateMimoAccountCookieCache mirrors invalidateMimoAccountCookieCache.
func InvalidateMimoAccountCookieCache() {
	mimoCookies.Lock()
	mimoCookies.m = map[string]mimoCookie{}
	mimoCookies.Unlock()
}

// MimoAccountUsage mirrors getMimoAccountUsage.
func (e *HTTPExecutor) MimoAccountUsage(ctx context.Context, call port.UpstreamCall) map[string]any {
	cookie, reason := e.MimoAccountCookie(ctx, call)
	if cookie == "" {
		if reason == "no-pass-token" {
			return map[string]any{"error": "no-session"}
		}
		return map[string]any{"error": "session-failed"}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ResolveMimoServerBase(psdString(call, "region"))+"/api/user/usage", nil)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	req.Header.Set("User-Agent", MimoAPIUA)
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Accept", "application/json")
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return map[string]any{"error": fmt.Sprintf("http-%d", resp.StatusCode)}
	}
	var data struct {
		Code *float64       `json:"code"`
		Data map[string]any `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&data) != nil || data.Code == nil || *data.Code != 0 || data.Data == nil {
		return map[string]any{"error": "bad-response"}
	}
	return map[string]any{"percent": data.Data["percent"], "resetDate": data.Data["resetDate"], "resetAt": data.Data["resetAt"]}
}
