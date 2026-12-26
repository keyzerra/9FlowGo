package upstream

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/shared/zedAuth.js — Zed hosted LLM aggregator
// auth (RSA native-app sign-in, LLM token exchange) and live model catalog.

const (
	ZedWebBaseURL   = "https://zed.dev"
	ZedCloudBaseURL = "https://cloud.zed.dev"
	ZedLLMBaseURL   = "https://cloud.zed.dev"

	zedHdrExpiredToken     = "x-zed-expired-token"
	zedHdrOutdatedToken    = "x-zed-outdated-token"
	zedHdrSupportsStatus   = "x-zed-client-supports-status-messages"
	zedHdrSupportsEnded    = "x-zed-client-supports-stream-ended-request-completion-status"
	zedHdrClientSupportXai = "x-zed-client-supports-x-ai"
	zedHdrSystemID         = "x-zed-system-id"

	zedPrivateKeyPrefix = "zed-rsa-pkcs1:"
	zedLLMTokenTTL      = 50 * time.Minute
	zedModelCacheTTL    = time.Hour
)

// ZedNativeAuth is createZedNativeAuthData's result.
type ZedNativeAuth struct {
	AuthURL            string
	PrivateKeyVerifier string
	NativeAppPort      int
	SystemID           string
	PublicKey          string
}

// CreateZedNativeAuthData generates an RSA-2048 keypair and the
// zed.dev/native_app_signin URL for its public key.
func CreateZedNativeAuthData(webBase string, nativeAppPort int, systemID string) (ZedNativeAuth, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return ZedNativeAuth{}, err
	}
	if nativeAppPort == 0 {
		nativeAppPort = 58443
	}
	if systemID == "" {
		systemID = copilotRequestID()
	}
	der := x509.MarshalPKCS1PublicKey(&key.PublicKey)
	pub := base64.URLEncoding.EncodeToString(der) // padded URL-safe (b64urlPadded)
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if webBase == "" {
		webBase = ZedWebBaseURL
	}
	u, _ := url.Parse(strings.TrimRight(webBase, "/") + "/native_app_signin")
	q := u.Query()
	q.Set("native_app_port", strconv.Itoa(nativeAppPort))
	q.Set("native_app_public_key", pub)
	q.Set("system_id", systemID)
	u.RawQuery = q.Encode()
	return ZedNativeAuth{AuthURL: u.String(), PrivateKeyVerifier: zedPrivateKeyPrefix + base64.RawURLEncoding.EncodeToString(privPEM),
		NativeAppPort: nativeAppPort, SystemID: systemID, PublicKey: pub}, nil
}

// ParseZedCallbackPayload reads user_id + access_token from a pasted callback
// URL, query string or JSON.
func ParseZedCallbackPayload(input string) (userID, encrypted string, err error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return "", "", errors.New("Missing Zed callback URL")
	}
	data := map[string]string{}
	var obj map[string]any
	if json.Unmarshal([]byte(raw), &obj) == nil {
		for k, v := range obj {
			data[k] = jsString(v)
		}
	} else {
		var q url.Values
		if u, perr := url.Parse(raw); perr == nil && u.Scheme != "" && u.Host != "" {
			q = u.Query()
		} else {
			query := strings.TrimPrefix(raw, "?")
			if i := strings.Index(raw, "?"); i >= 0 {
				query = raw[i+1:]
			}
			if q, perr = url.ParseQuery(query); perr != nil {
				return "", "", errors.New("Invalid Zed callback URL")
			}
		}
		for k := range q {
			data[k] = q.Get(k)
		}
	}
	userID = firstNonEmptyStr(data["user_id"], data["userId"])
	encrypted = firstNonEmptyStr(data["access_token"], data["accessToken"], data["token"])
	if userID == "" || encrypted == "" {
		return "", "", errors.New("Zed callback must include user_id and access_token")
	}
	return userID, encrypted, nil
}

var zedTokenShape = regexp.MustCompile(`^[\x20-\x7e\r\n\t]{16,}$`)

// DecryptZedAccessToken decrypts the RSA-encrypted token (OAEP-SHA256, then
// PKCS#1 v1.5 with a token-shape check).
func DecryptZedAccessToken(encrypted, verifier string) (string, error) {
	if !strings.HasPrefix(verifier, zedPrivateKeyPrefix) {
		return "", errors.New("Missing Zed private key verifier; restart the login flow")
	}
	pemBytes, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(verifier[len(zedPrivateKeyPrefix):], "="))
	if err != nil {
		return "", fmt.Errorf("Failed to decrypt Zed access token: %v", err)
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return "", errors.New("Failed to decrypt Zed access token: invalid private key")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("Failed to decrypt Zed access token: %v", err)
	}
	ct, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.NewReplacer("+", "-", "/", "_").Replace(encrypted), "="))
	if err != nil {
		return "", fmt.Errorf("Failed to decrypt Zed access token: %v", err)
	}
	pt, oaepErr := rsa.DecryptOAEP(sha256.New(), nil, key, ct, nil)
	if oaepErr == nil {
		return string(pt), nil
	}
	if pt, err := rsa.DecryptPKCS1v15(nil, key, ct); err == nil && zedTokenShape.Match(pt) {
		return string(pt), nil
	}
	return "", fmt.Errorf("Failed to decrypt Zed access token: %v", oaepErr)
}

// zedCreds is the credential view zedAuth.js reads.
type zedCreds struct {
	accessToken, userID, systemID, organizationID string
}

func zedCredsFrom(call port.UpstreamCall) zedCreds {
	return zedCreds{
		accessToken:    firstNonEmptyStr(call.Secret, call.APIKey),
		userID:         psdString(call, "userId"),
		systemID:       psdString(call, "systemId"),
		organizationID: firstNonEmptyStr(psdString(call, "organizationId"), psdString(call, "defaultOrganizationId")),
	}
}

func (c zedCreds) authHeader() (string, error) {
	if c.userID == "" || c.accessToken == "" {
		return "", errors.New("Zed credential is missing userId or accessToken")
	}
	return c.userID + " " + c.accessToken, nil
}

func tail16(s string) string {
	if len(s) > 16 {
		return s[len(s)-16:]
	}
	return s
}

type zedTokenEntry struct {
	token   string
	expires time.Time
}

type zedModelEntry struct {
	expires time.Time
	models  []map[string]any
	rawByID map[string]map[string]any
}

var zedCache = struct {
	sync.Mutex
	tokens map[string]zedTokenEntry
	models map[string]zedModelEntry
}{tokens: map[string]zedTokenEntry{}, models: map[string]zedModelEntry{}}

type zedHTTPError struct {
	status int
	msg    string
}

func (e *zedHTTPError) Error() string { return e.msg }

func (e *HTTPExecutor) zedFetchJSON(ctx context.Context, call port.UpstreamCall, method, u string, hdr map[string]string, body []byte) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var data map[string]any
	if len(b) > 0 && json.Unmarshal(b, &data) != nil {
		data = map[string]any{"raw": string(b)}
	}
	if resp.StatusCode/100 != 2 {
		msg := jsString(firstAny(data["message"], asMapAny(data["error"])["message"], data["error"]))
		if msg == "" {
			msg = string(b)
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, &zedHTTPError{status: resp.StatusCode, msg: msg}
	}
	return data, nil
}

// FetchZedAuthenticatedUser mirrors fetchZedAuthenticatedUser (GET /client/users/me).
func (e *HTTPExecutor) FetchZedAuthenticatedUser(ctx context.Context, call port.UpstreamCall) (map[string]any, error) {
	return e.fetchZedUser(ctx, call, zedCredsFrom(call))
}

func (e *HTTPExecutor) fetchZedUser(ctx context.Context, call port.UpstreamCall, c zedCreds) (map[string]any, error) {
	auth, err := c.authHeader()
	if err != nil {
		return nil, err
	}
	h := map[string]string{"Accept": "application/json", "Authorization": auth}
	if c.systemID != "" {
		h[zedHdrSystemID] = c.systemID
	}
	return e.zedFetchJSON(ctx, call, http.MethodGet, ZedCloudBaseURL+"/client/users/me", h, nil)
}

func normalizeZedID(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []any:
		if len(x) > 0 {
			if s, ok := x[0].(string); ok {
				return s
			}
		}
	case map[string]any:
		if s, ok := x["id"].(string); ok {
			return s
		}
	}
	return jsString(v)
}

// ResolveZedOrganizationID mirrors resolveZedOrganizationId.
func ResolveZedOrganizationID(explicit string, user map[string]any) string {
	if explicit != "" {
		return explicit
	}
	if id := normalizeZedID(firstAny(user["default_organization_id"], user["defaultOrganizationId"])); id != "" {
		return id
	}
	orgs, _ := user["organizations"].([]any)
	var pick any
	for _, o := range orgs {
		if m, ok := o.(map[string]any); ok && m["is_personal"] == true {
			pick = m
			break
		}
	}
	if pick == nil && len(orgs) > 0 {
		pick = orgs[0]
	}
	return normalizeZedID(asMapAny(pick)["id"])
}

func (e *HTTPExecutor) zedLLMToken(ctx context.Context, call port.UpstreamCall, c zedCreds, force bool) (string, error) {
	org := c.organizationID
	if org == "" {
		user, err := e.fetchZedUser(ctx, call, c)
		if err != nil {
			return "", err
		}
		org = ResolveZedOrganizationID("", user)
	}
	if org == "" {
		return "", errors.New("No Zed organization selected")
	}
	uid := firstNonEmptyStr(c.userID, "unknown")
	key := uid + ":" + org + ":" + tail16(c.accessToken)
	zedCache.Lock()
	cached, ok := zedCache.tokens[key]
	zedCache.Unlock()
	if !force && ok && cached.expires.After(time.Now()) {
		return cached.token, nil
	}
	auth, err := c.authHeader()
	if err != nil {
		return "", err
	}
	h := map[string]string{"Content-Type": "application/json", "Accept": "application/json", "Authorization": auth}
	if c.systemID != "" {
		h[zedHdrSystemID] = c.systemID
	}
	body, _ := json.Marshal(map[string]any{"organization_id": org})
	data, err := e.zedFetchJSON(ctx, call, http.MethodPost, ZedCloudBaseURL+"/client/llm_tokens", h, body)
	if err != nil {
		return "", err
	}
	token := ""
	switch t := data["token"].(type) {
	case string:
		token = t
	case []any:
		if len(t) > 0 {
			token, _ = t[0].(string)
		}
	case map[string]any:
		token, _ = t["value"].(string)
	}
	if token == "" {
		return "", errors.New("Zed did not return an LLM token")
	}
	zedCache.Lock()
	zedCache.tokens[key] = zedTokenEntry{token: token, expires: time.Now().Add(zedLLMTokenTTL)}
	zedCache.Unlock()
	return token, nil
}

// zedLLMFetch mirrors zedLlmFetch: one retry with a fresh LLM token on 401 /
// expired / outdated token.
func (e *HTTPExecutor) zedLLMFetch(ctx context.Context, call port.UpstreamCall, method, path string, hdr map[string]string, body []byte) (*http.Response, error) {
	c := zedCredsFrom(call)
	do := func(force bool) (*http.Response, error) {
		token, err := e.zedLLMToken(ctx, call, c, force)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, ZedLLMBaseURL+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return e.send(ctx, call, req)
	}
	resp, err := do(false)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.Header.Get(zedHdrExpiredToken) != "" || resp.Header.Get(zedHdrOutdatedToken) != "" {
		resp.Body.Close()
		return do(true)
	}
	return resp, nil
}

// mapZedModel mirrors mapZedModel.
func mapZedModel(m map[string]any) map[string]any {
	id := normalizeZedID(m["id"])
	if id == "" {
		return nil
	}
	b := func(k string) bool { v, _ := m[k].(bool); return v }
	effort := firstAny(m["supported_effort_levels"], m["supportedEffortLevels"])
	if effort == nil {
		effort = []any{}
	}
	return map[string]any{
		"id": id, "name": firstNonEmptyStr(jsString(m["display_name"]), jsString(m["displayName"]), id),
		"provider": m["provider"], "isLatest": b("is_latest"),
		"contextLength": firstAny(m["max_token_count"], m["maxTokenCount"]), "contextLengthInMaxMode": firstAny(m["max_token_count_in_max_mode"], m["maxTokenCountInMaxMode"]),
		"maxOutputTokens": firstAny(m["max_output_tokens"], m["maxOutputTokens"]), "supportsTools": b("supports_tools"),
		"supportsImages": b("supports_images"), "supportsThinking": b("supports_thinking"),
		"supportsDisablingThinking": b("supports_disabling_thinking"), "supportsFastMode": b("supports_fast_mode"),
		"supportsServerSideCompaction": b("supports_server_side_compaction"), "supportedEffortLevels": effort,
		"supportsStreamingTools": b("supports_streaming_tools"), "supportsParallelToolCalls": b("supports_parallel_tool_calls"),
		"isDisabled": b("is_disabled"), "disabledReason": m["disabled_reason"],
	}
}

// resolveZedModels mirrors resolveZedModels: the live catalog, cached 1h.
func (e *HTTPExecutor) resolveZedModels(ctx context.Context, call port.UpstreamCall, force bool) (zedModelEntry, error) {
	c := zedCredsFrom(call)
	if c.accessToken == "" {
		return zedModelEntry{}, errors.New("no access token")
	}
	key := firstNonEmptyStr(c.userID, "unknown") + ":" + firstNonEmptyStr(c.organizationID, "default") + ":" + tail16(c.accessToken)
	zedCache.Lock()
	cached, ok := zedCache.models[key]
	zedCache.Unlock()
	if !force && ok && cached.expires.After(time.Now()) {
		return cached, nil
	}
	resp, err := e.zedLLMFetch(ctx, call, http.MethodGet, "/models", map[string]string{"Accept": "application/json", zedHdrClientSupportXai: "true"}, nil)
	if err != nil {
		return zedModelEntry{}, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		return zedModelEntry{}, fmt.Errorf("Zed models failed: %d %s", resp.StatusCode, b)
	}
	var data map[string]any
	if err := json.Unmarshal(b, &data); err != nil {
		return zedModelEntry{}, err
	}
	entry := zedModelEntry{expires: time.Now().Add(zedModelCacheTTL), rawByID: map[string]map[string]any{}}
	raws, _ := data["models"].([]any)
	for _, x := range raws {
		raw, _ := x.(map[string]any)
		if raw == nil {
			continue
		}
		if id := normalizeZedID(raw["id"]); id != "" {
			entry.rawByID[id] = raw
		}
		if m := mapZedModel(raw); m != nil && m["isDisabled"] != true {
			entry.models = append(entry.models, m)
		}
	}
	zedCache.Lock()
	zedCache.models[key] = entry
	zedCache.Unlock()
	return entry, nil
}
