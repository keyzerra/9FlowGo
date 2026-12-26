// Port of 9router open-sse/services/webIdentity.js — identity/liveness probes
// for web-cookie credentials.
package weblogin

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const probeUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36"

const probeTimeout = 15 * time.Second

// IdentityResult mirrors {ok, status, email, error}.
type IdentityResult struct {
	OK     bool   `json:"ok"`
	Status string `json:"status"` // valid | invalid | unknown
	Email  string `json:"email"`
	Error  string `json:"error,omitempty"`
}

func idOK(email string) IdentityResult {
	return IdentityResult{OK: true, Status: "valid", Email: email}
}
func idRejected(err string) IdentityResult {
	return IdentityResult{OK: false, Status: "invalid", Error: err}
}
func idUnknown(err string) IdentityResult {
	return IdentityResult{OK: false, Status: "unknown", Error: err}
}

type httpProbeResult struct {
	status int
	ok     bool
	text   string
	err    string
}

var probeClient = &http.Client{Timeout: probeTimeout}

func probeRequest(method, url string, headers map[string]string, body io.Reader) httpProbeResult {
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return httpProbeResult{err: err.Error()}
	}
	req.Header.Set("User-Agent", probeUA)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return httpProbeResult{err: err.Error()}
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	return httpProbeResult{status: resp.StatusCode, ok: resp.StatusCode >= 200 && resp.StatusCode < 300, text: string(b)}
}

func decodeJWTPayload(token string) map[string]any {
	token = strings.TrimPrefix(token, "base64-")
	parts := strings.Split(token, ".")
	if len(parts) < 2 || parts[1] == "" {
		return nil
	}
	b64 := strings.TrimRight(parts[1], "=")
	raw, err := base64.RawURLEncoding.DecodeString(b64)
	if err != nil {
		raw, err = base64.StdEncoding.DecodeString(parts[1] + strings.Repeat("=", (4-len(parts[1])%4)%4))
		if err != nil {
			return nil
		}
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func probeDeepSeek(credential string) IdentityResult {
	token := strings.TrimSpace(credential)
	var parsed map[string]any
	if json.Unmarshal([]byte(token), &parsed) == nil {
		if v, ok := parsed["value"].(string); ok {
			token = v
		}
	}
	if token == "" {
		return idRejected("Missing userToken")
	}
	res := probeRequest("GET", "https://chat.deepseek.com/api/v0/users/current", map[string]string{
		"Authorization": "Bearer " + token, "Accept": "*/*",
		"Origin": "https://chat.deepseek.com", "Referer": "https://chat.deepseek.com/",
		"X-Client-Bundle-Id": "com.deepseek.chat", "X-Client-Platform": "web", "X-Client-Version": "2.0.0",
	}, nil)
	if res.status == 0 {
		return idUnknown(res.err)
	}
	if res.status == 401 || res.status == 403 {
		return idRejected("userToken is invalid or expired")
	}
	if !res.ok {
		return idUnknown(fmt.Sprintf("DeepSeek returned HTTP %d", res.status))
	}
	var body map[string]any
	if json.Unmarshal([]byte(res.text), &body) != nil {
		return idUnknown("DeepSeek returned invalid JSON")
	}
	if code, ok := body["code"].(float64); ok && code == 40003 {
		return idRejected("userToken is invalid or expired")
	}
	data, _ := body["data"].(map[string]any)
	biz, _ := data["biz_data"].(map[string]any)
	if biz == nil || biz["token"] == nil {
		return idRejected("DeepSeek rejected the userToken")
	}
	email, _ := biz["email"].(string)
	return idOK(email)
}

func probeChatGPT(credential string) IdentityResult {
	cookie := NormalizeSessionCookieHeader(credential, "__Secure-next-auth.session-token")
	if cookie == "" {
		return idRejected("Missing session cookie")
	}
	res := probeRequest("GET", "https://chatgpt.com/api/auth/session", map[string]string{
		"Cookie": cookie, "Accept": "application/json",
	}, nil)
	if res.status == 0 {
		return idUnknown(res.err)
	}
	if res.status == 401 || res.status == 403 {
		return idRejected("Session cookie is invalid or expired")
	}
	if !res.ok {
		return idUnknown(fmt.Sprintf("ChatGPT returned HTTP %d", res.status))
	}
	var body map[string]any
	if json.Unmarshal([]byte(res.text), &body) != nil {
		return idUnknown("ChatGPT returned invalid JSON")
	}
	user, _ := body["user"].(map[string]any)
	email, _ := user["email"].(string)
	if email == "" {
		return idRejected("ChatGPT session is not signed in")
	}
	return idOK(email)
}

func probeGrok(credential string) IdentityResult {
	sso := ExtractCookieValue(credential, "sso")
	if sso == "" {
		return idRejected("Missing sso cookie")
	}
	res := probeRequest("GET", "https://grok.com/api/auth/session", map[string]string{
		"Cookie": credential, "Accept": "application/json",
		"Origin": "https://grok.com", "Referer": "https://grok.com/",
	}, nil)
	if res.status == 0 {
		return idUnknown(res.err)
	}
	if res.status == 401 || res.status == 403 {
		return idRejected("sso cookie is invalid or expired")
	}
	if !res.ok {
		return idUnknown(fmt.Sprintf("Grok returned HTTP %d", res.status))
	}
	var body map[string]any
	if json.Unmarshal([]byte(res.text), &body) != nil {
		return idUnknown("Grok returned invalid JSON")
	}
	if body["status"] != "authenticated" {
		return idRejected("Grok session is not signed in")
	}
	session, _ := body["session"].(map[string]any)
	email, _ := session["email"].(string)
	return idOK(email)
}

var geminiSessionTokenRe = regexp.MustCompile(`"SNlM0e"\s*:\s*"[^"]+"`)

func probeGemini(credential string) IdentityResult {
	cookie := NormalizeGeminiValidationCookie(credential)
	if cookie == "" {
		return idRejected("Missing __Secure-1PSID cookie")
	}
	res := probeRequest("GET", "https://gemini.google.com/app", map[string]string{
		"Cookie": cookie, "Accept": "text/html,application/xhtml+xml",
	}, nil)
	if res.status == 0 {
		return idUnknown(res.err)
	}
	if res.status == 401 || res.status == 403 {
		return idRejected("__Secure-1PSID cookie is invalid or expired")
	}
	if !res.ok {
		return idUnknown(fmt.Sprintf("Gemini returned HTTP %d", res.status))
	}
	if !geminiSessionTokenRe.MatchString(res.text) {
		return idRejected("Gemini session is not signed in")
	}
	return idOK("")
}

func probeMuse(credential string) IdentityResult {
	norm, err := NormalizeCookieHeaderInput(credential)
	if err != nil {
		return idRejected(err.Error())
	}
	if CookieJar(norm)["hatch_sess"] == "" {
		return idRejected("Missing hatch_sess cookie")
	}
	res := probeRequest("GET", "https://muse.ai/api/session", map[string]string{
		"Cookie": norm, "Accept": "application/json",
		"Origin": "https://muse.ai", "Referer": "https://muse.ai/thread/new",
	}, nil)
	if res.status == 0 {
		return idUnknown(res.err)
	}
	if res.status == 401 || res.status == 403 {
		return idRejected("muse.ai session cookie is invalid or expired")
	}
	if !res.ok {
		return idUnknown(fmt.Sprintf("muse.ai returned HTTP %d", res.status))
	}
	return idOK("")
}

func probeUC(credential string) IdentityResult {
	jar := CookieJar(credential)
	client := jar["__client"]
	if client == "" {
		return idRejected("Missing __client cookie")
	}
	const clerkOrigin = "https://uncensored.com"
	sid := ""
	if payload := decodeJWTPayload(client); payload != nil {
		sid, _ = payload["sid"].(string)
	}
	if sid == "" {
		list := probeRequest("GET", "https://clerk.uncensored.com/v1/client?_clerk_js_version=5.127.1", map[string]string{
			"Cookie": "__client=" + client, "Accept": "application/json",
			"Origin": clerkOrigin, "Referer": clerkOrigin + "/",
		}, nil)
		if list.status == 0 {
			return idUnknown(list.err)
		}
		if list.status == 401 || list.status == 403 {
			return idRejected("Clerk session is invalid or expired")
		}
		if !list.ok {
			return idUnknown(fmt.Sprintf("Clerk returned HTTP %d", list.status))
		}
		var body map[string]any
		if json.Unmarshal([]byte(list.text), &body) != nil {
			return idUnknown("Clerk returned invalid JSON")
		}
		payload := body
		if r, ok := body["response"].(map[string]any); ok {
			payload = r
		} else if c, ok := body["client"].(map[string]any); ok {
			payload = c
		}
		if sessions, ok := payload["sessions"].([]any); ok && len(sessions) > 0 {
			chosen, _ := sessions[0].(map[string]any)
			for _, s := range sessions {
				sm, _ := s.(map[string]any)
				if sm != nil && sm["status"] == "active" {
					chosen = sm
					break
				}
			}
			if chosen != nil {
				sid, _ = chosen["id"].(string)
			}
		}
		if sid == "" {
			return idRejected("Not signed in to uncensored.com — use Login via Browser")
		}
	}
	res := probeRequest("POST", "https://clerk.uncensored.com/v1/client/sessions/"+sid+"/tokens?_clerk_js_version=5.127.1", map[string]string{
		"Cookie": "__client=" + client, "Content-Type": "application/x-www-form-urlencoded", "Origin": clerkOrigin,
	}, strings.NewReader(""))
	if res.status == 0 {
		return idUnknown(res.err)
	}
	if res.status == 401 || res.status == 403 {
		return idRejected("Clerk session is invalid or expired")
	}
	if !res.ok {
		return idUnknown(fmt.Sprintf("Clerk returned HTTP %d", res.status))
	}
	var body map[string]any
	if json.Unmarshal([]byte(res.text), &body) != nil {
		return idUnknown("Clerk returned invalid JSON")
	}
	jwt, _ := body["jwt"].(string)
	if jwt == "" {
		return idRejected("Clerk did not mint a session token")
	}
	uid := ""
	if payload := decodeJWTPayload(jwt); payload != nil {
		uid, _ = payload["uid"].(string)
	}
	if strings.Contains(uid, "@") {
		return idOK(uid)
	}
	return idOK("")
}

var webIdentityProbes = map[string]func(string) IdentityResult{
	"deepseek-web": probeDeepSeek,
	"chatgpt-web":  probeChatGPT,
	"grok-web":     probeGrok,
	"gemini-web":   probeGemini,
	"muse-web":     probeMuse,
	"uc-web":       probeUC,
}

// HasWebIdentityProbe mirrors hasWebIdentityProbe.
func HasWebIdentityProbe(providerID string) bool {
	_, ok := webIdentityProbes[providerID]
	return ok
}

// FetchWebIdentity mirrors fetchWebIdentity.
func FetchWebIdentity(providerID, credential string) IdentityResult {
	probe, ok := webIdentityProbes[providerID]
	if !ok {
		return idUnknown("No identity probe for this provider")
	}
	return probe(credential)
}
