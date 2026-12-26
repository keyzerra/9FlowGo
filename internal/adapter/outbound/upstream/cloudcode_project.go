package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/services/projectId.js: the Cloud Code project bound
// to an account, found through loadCodeAssist and, for accounts never
// onboarded, onboardUser.
//
// ponytail: discovered ids live in memory only (the original also writes them
// to the connection); after a restart the lookup runs once more per account.

const (
	cloudCodeAPI            = "https://cloudcode-pa.googleapis.com/v1internal"
	projectCacheTTL         = time.Hour
	projectDiscoveryBackoff = 5 * time.Minute
	projectLookupTimeout    = 2 * time.Minute
)

type projectEntry struct {
	id    string
	until time.Time     // cache expiry, or end of the backoff when id is ""
	done  chan struct{} // closed when the lookup finished
}

var projectStore = struct {
	sync.Mutex
	m map[string]*projectEntry
}{m: map[string]*projectEntry{}}

// cloudCodeProject returns the connection's project id, discovering it when
// the login did not store one ("" when Google assigns none).
func (e *HTTPExecutor) cloudCodeProject(ctx context.Context, call port.UpstreamCall) string {
	if id := strings.TrimSpace(psdString(call, "projectId")); id != "" {
		return id
	}
	if call.ConnectionID == "" || call.Secret == "" {
		return ""
	}
	projectStore.Lock()
	entry := projectStore.m[call.ConnectionID]
	fresh := false
	if entry != nil {
		select {
		case <-entry.done:
			fresh = e.now().Before(entry.until)
		default:
			fresh = true // in flight: share it
		}
	}
	if !fresh {
		entry = &projectEntry{done: make(chan struct{})}
		projectStore.m[call.ConnectionID] = entry
		go func(entry *projectEntry) {
			defer close(entry.done)
			// Outlives the request: a client that gives up must not restart onboarding.
			lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), projectLookupTimeout)
			defer cancel()
			entry.id = e.discoverProject(lctx, call)
			ttl := projectCacheTTL
			if entry.id == "" {
				ttl = projectDiscoveryBackoff
				slog.Warn("could not discover the Cloud Code project", "provider", call.Provider.ID)
			}
			entry.until = e.now().Add(ttl)
		}(entry)
	}
	projectStore.Unlock()
	select {
	case <-entry.done:
		return entry.id
	case <-ctx.Done():
		return ""
	}
}

// cloudCodePlatform is getPlatformEnum.
func cloudCodePlatform() int {
	arm := runtime.GOARCH == "arm64"
	switch runtime.GOOS {
	case "darwin":
		if arm {
			return 2
		}
		return 1
	case "linux":
		if arm {
			return 4
		}
		return 3
	case "windows":
		return 5
	}
	return 0
}

func envInt(name string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil && n > 0 {
		return n
	}
	return def
}

func (e *HTTPExecutor) cloudCodePost(ctx context.Context, call port.UpstreamCall, action string, body map[string]any) (map[string]any, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cloudCodeAPI+":"+action, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+call.Secret)
	if call.Provider.ID == "antigravity" {
		req.Header.Set("User-Agent", antigravityIDEUserAgent)
	} else {
		meta, _ := json.Marshal(cloudCodeMetadata())
		req.Header.Set("User-Agent", "google-api-nodejs-client/9.15.1")
		req.Header.Set("X-Goog-Api-Client", "google-cloud-sdk vscode_cloudshelleditor/0.1")
		req.Header.Set("Client-Metadata", string(meta))
	}
	resp, err := clientFrom(ctx, e.Client).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s HTTP %d", action, resp.StatusCode)
	}
	var out map[string]any
	return out, json.Unmarshal(b, &out)
}

func cloudCodeMetadata() map[string]any {
	return map[string]any{"ideType": 9, "platform": cloudCodePlatform(), "pluginType": 2}
}

func readCloudProject(v any) string {
	if m := tsMap(v); m != nil {
		v = m["id"]
	}
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func (e *HTTPExecutor) discoverProject(ctx context.Context, call port.UpstreamCall) string {
	tier := "legacy-tier"
	data, err := e.cloudCodePost(ctx, call, "loadCodeAssist", map[string]any{"metadata": cloudCodeMetadata()})
	if err != nil {
		// A refused lookup is exactly the account that still needs onboarding.
		slog.Warn("loadCodeAssist failed, trying onboarding", "err", err)
	} else {
		if id := readCloudProject(data["cloudaicompanionProject"]); id != "" {
			return id
		}
		for _, raw := range tsSlice(data["allowedTiers"]) {
			t := tsMap(raw)
			if id, _ := t["id"].(string); t["isDefault"] == true && strings.TrimSpace(id) != "" {
				tier = strings.TrimSpace(id)
				break
			}
		}
	}
	attempts := envInt("ONBOARD_MAX_ATTEMPTS", 5)
	delay := time.Duration(envInt("ONBOARD_RETRY_DELAY_MS", 2000)) * time.Millisecond
	timeout := time.Duration(envInt("ONBOARD_TIMEOUT_MS", 15000)) * time.Millisecond
	for i := 0; i < attempts; i++ {
		actx, cancel := context.WithTimeout(ctx, timeout)
		op, err := e.cloudCodePost(actx, call, "onboardUser", map[string]any{"tier_id": tier, "metadata": cloudCodeMetadata()})
		cancel()
		if err == nil && op["done"] == true {
			if id := readCloudProject(tsMap(op["response"])["cloudaicompanionProject"]); id != "" {
				return id
			}
		}
		if err != nil {
			slog.Warn("onboardUser failed", "attempt", i+1, "err", err)
		}
		if i == attempts-1 {
			break
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(delay + rand.N(5*time.Second)):
		}
	}
	return ""
}
