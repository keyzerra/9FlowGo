package upstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/user"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// Port of 9router open-sse/executors/mimo-free.js — Xiaomi's free MiMo channel.
// There is no credential: a per-process JWT is bootstrapped from a device
// fingerprint, and the chat endpoint refuses anything that does not look like
// the MiMoCode CLI (Chrome user agent + a system message carrying the marker).
//
// The original registry marks this provider, and its mmf twin, hidden: Xiaomi
// ended the service ("MiMo free API service has ended").

func init() { customExecutors[catalog.ExecutorMimoFree] = (*HTTPExecutor).executeMimoFree }

const (
	mimoBootstrapURL      = "https://api.xiaomimimo.com/api/free-ai/bootstrap"
	MimoFreeChatURL       = "https://api.xiaomimimo.com/api/free-ai/openai/chat"
	mimoSessionPrefix     = "ses_"
	mimoSessionIDLength   = 24
	mimoJWTFallbackTTLSec = 3000
	mimoJWTExpiryBuffer   = 300000 * time.Millisecond
	mimoSessionChars      = "abcdefghijklmnopqrstuvwxyz0123456789"

	// MimoSystemMarker is the anti-abuse marker the chat endpoint looks for in a
	// system message (MIMO_SYSTEM_MARKER).
	MimoSystemMarker = "You are MiMoCode, an interactive CLI tool that helps users with software engineering tasks."
)

// mimoUserAgents are the Chrome user agents the original rotates between;
// without one upstream answers 403 "Illegal access".
var mimoUserAgents = []string{
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
}

func mimoUserAgent() string { return mimoUserAgents[rand.IntN(len(mimoUserAgents))] }

// MimoFingerprint mirrors generateFingerprint: a stable per-machine hash.
func MimoFingerprint() string {
	username := "unknown-user"
	if u, err := user.Current(); err == nil && u.Username != "" {
		username = u.Username
	}
	host, _ := os.Hostname()
	seed := strings.Join([]string{host, nodePlatform(), nodeArch(), mimoCPUModel(), username}, "|")
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

// MimoSessionID mirrors generateSessionId.
func MimoSessionID() string {
	var b strings.Builder
	b.WriteString(mimoSessionPrefix)
	for i := 0; i < mimoSessionIDLength; i++ {
		b.WriteByte(mimoSessionChars[rand.IntN(len(mimoSessionChars))])
	}
	return b.String()
}

// mimoCPUModel stands in for os.cpus()[0].model; "unknown-cpu" when unknown, as
// in the original.
func mimoCPUModel() string {
	if runtime.GOOS == "linux" {
		if b, err := os.ReadFile("/proc/cpuinfo"); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if name, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(name) == "model name" {
					if v := strings.TrimSpace(value); v != "" {
						return v
					}
				}
			}
		}
	}
	if runtime.GOOS == "darwin" {
		if v := strings.TrimSpace(commandOutput("sysctl", "-n", "machdep.cpu.brand_string")); v != "" {
			return v
		}
	}
	if v := strings.TrimSpace(os.Getenv("PROCESSOR_IDENTIFIER")); v != "" {
		return v
	}
	return "unknown-cpu"
}

// nodePlatform and nodeArch report os.platform() / os.arch() spellings.
func nodePlatform() string {
	switch runtime.GOOS {
	case "windows":
		return "win32"
	default:
		return runtime.GOOS
	}
}

func nodeArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	default:
		return runtime.GOARCH
	}
}

// MimoParseJWTExpiry mirrors parseJwtExp: the exp claim, else now + the fallback
// TTL.
func MimoParseJWTExpiry(jwt string, now time.Time) time.Time {
	parts := strings.Split(jwt, ".")
	if len(parts) > 1 {
		if raw, err := base64.StdEncoding.WithPadding(base64.NoPadding).DecodeString(parts[1]); err == nil {
			var claims struct {
				Exp float64 `json:"exp"`
			}
			if json.Unmarshal(raw, &claims) == nil && claims.Exp != 0 {
				return time.UnixMilli(int64(claims.Exp * 1000))
			}
		}
	}
	return now.Add(mimoJWTFallbackTTLSec * time.Second)
}

// mimoJWT is the per-process bootstrap cache (cachedJwt / jwtExpiresAt).
var mimoJWT struct {
	sync.Mutex
	token     string
	expiresAt time.Time
	session   string
}

// ResetMimoJWT mirrors resetJwtCache (used by tests).
func ResetMimoJWT() {
	mimoJWT.Lock()
	defer mimoJWT.Unlock()
	mimoJWT.token, mimoJWT.expiresAt = "", time.Time{}
}

// mimoSession is created once per process, as the original creates it once per
// executor instance.
func mimoSession() string {
	mimoJWT.Lock()
	defer mimoJWT.Unlock()
	if mimoJWT.session == "" {
		mimoJWT.session = MimoSessionID()
	}
	return mimoJWT.session
}

// mimoBootstrap mirrors bootstrapJwt.
func (e *HTTPExecutor) mimoBootstrap(ctx context.Context, call port.UpstreamCall) (string, error) {
	now := e.now()
	mimoJWT.Lock()
	if mimoJWT.token != "" && now.Before(mimoJWT.expiresAt.Add(-mimoJWTExpiryBuffer)) {
		token := mimoJWT.token
		mimoJWT.Unlock()
		return token, nil
	}
	mimoJWT.Unlock()

	body, _ := json.Marshal(map[string]any{"client": MimoFingerprint()})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mimoBootstrapURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", mimoUserAgent())
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("MiMo bootstrap failed: %d", resp.StatusCode)
	}
	var out struct {
		JWT string `json:"jwt"`
	}
	if json.Unmarshal(b, &out) != nil || out.JWT == "" {
		return "", fmt.Errorf("MiMo bootstrap returned no JWT")
	}
	mimoJWT.Lock()
	mimoJWT.token, mimoJWT.expiresAt = out.JWT, MimoParseJWTExpiry(out.JWT, e.now())
	mimoJWT.Unlock()
	return out.JWT, nil
}

// MimoInjectSystemMarker mirrors injectSystemMarker: idempotent, and a body
// without a messages array is left alone.
func MimoInjectSystemMarker(raw []byte) []byte {
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return raw
	}
	messages, ok := body["messages"].([]any)
	if !ok {
		return raw
	}
	for _, m := range messages {
		msg, ok := m.(map[string]any)
		if !ok {
			continue
		}
		if content, ok := msg["content"].(string); ok && jsString(msg["role"]) == "system" &&
			strings.Contains(content, MimoSystemMarker) {
			return raw
		}
	}
	body["messages"] = append([]any{map[string]any{"role": "system", "content": MimoSystemMarker}}, messages...)
	out, err := json.Marshal(body)
	if err != nil {
		return raw
	}
	return out
}

func (e *HTTPExecutor) executeMimoFree(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	jwt, err := e.mimoBootstrap(ctx, call)
	if err != nil {
		return errorResponse(http.StatusBadGateway, err.Error()), nil
	}
	body := MimoInjectSystemMarker(call.Body)
	resp, err := e.mimoSend(ctx, call, jwt, body)
	if err != nil {
		return errorResponse(http.StatusBadGateway, err.Error()), nil
	}
	// Auth failure: drop the cached JWT and try once more with a fresh one.
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		resp.Body.Close()
		ResetMimoJWT()
		jwt, err = e.mimoBootstrap(ctx, call)
		if err != nil {
			return errorResponse(http.StatusBadGateway, err.Error()), nil
		}
		resp, err = e.mimoSend(ctx, call, jwt, body)
		if err != nil {
			return errorResponse(http.StatusBadGateway, err.Error()), nil
		}
	}
	return upstreamResponse(resp), nil
}

func (e *HTTPExecutor) mimoSend(ctx context.Context, call port.UpstreamCall, jwt string, body []byte) (*http.Response, error) {
	u := call.Provider.BaseURL
	if u == "" {
		u = MimoFreeChatURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mimo-Source", "mimocode-cli-free")
	req.Header.Set("User-Agent", mimoUserAgent())
	req.Header.Set("x-session-affinity", mimoSession())
	if call.Stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	return e.send(ctx, call, req)
}
