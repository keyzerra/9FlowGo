package upstream

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Claude Code CLI version resolver — port of claudeCliVersion.js.
// Anthropic gates new models on a minimum CLI version; a hardcoded version
// goes stale with every model launch. We resolve the latest published
// @anthropic-ai/claude-code from npm, cache it, and never go below the
// bundled fallback.
//
// Override: CLAUDE_CLI_VERSION env pins a version and disables the lookup.

const (
	npmURL             = "https://registry.npmjs.org/@anthropic-ai/claude-code/latest"
	cliVersionTTL      = 6 * time.Hour
	cliVersionRetry    = 10 * time.Minute
	cliVersionTimeout  = 3 * time.Second
	cliVersionFallback = "2.1.337"
)

var cliVersionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

var cliVersion struct {
	mu          sync.Mutex
	fallback    string
	current     string
	nextCheckAt time.Time
	pinned      string
	once        sync.Once
}

func initCliVersion() {
	cliVersion.once.Do(func() {
		cliVersion.fallback = cliVersionFallback
		if v := os.Getenv("CLAUDE_CLI_VERSION"); cliVersionRe.MatchString(v) {
			cliVersion.pinned = v
		}
	})
}

func cmpVersion(a, b string) int {
	pa := strings.SplitN(a, ".", 3)
	pb := strings.SplitN(b, ".", 3)
	for i := 0; i < 3; i++ {
		na, _ := strconv.Atoi(pa[i])
		nb, _ := strconv.Atoi(pb[i])
		if na != nb {
			return na - nb
		}
	}
	return 0
}

// SetClaudeCliFallback updates the floor version if the given one is higher.
func SetClaudeCliFallback(version string) {
	initCliVersion()
	cliVersion.mu.Lock()
	defer cliVersion.mu.Unlock()
	if cliVersionRe.MatchString(version) && cmpVersion(version, cliVersion.fallback) > 0 {
		cliVersion.fallback = version
	}
}

// GetClaudeCliVersion returns the best-known CLI version.
func GetClaudeCliVersion() string {
	initCliVersion()
	if cliVersion.pinned != "" {
		return cliVersion.pinned
	}
	cliVersion.mu.Lock()
	defer cliVersion.mu.Unlock()
	if cliVersion.current != "" && cmpVersion(cliVersion.current, cliVersion.fallback) > 0 {
		return cliVersion.current
	}
	return cliVersion.fallback
}

// EnsureClaudeCliVersion refreshes the CLI version from npm if stale.
func EnsureClaudeCliVersion(ctx context.Context, client *http.Client) string {
	initCliVersion()
	if cliVersion.pinned != "" {
		return cliVersion.pinned
	}
	cliVersion.mu.Lock()
	stale := time.Now().After(cliVersion.nextCheckAt)
	cliVersion.mu.Unlock()
	if stale {
		lookupCliVersion(ctx, client)
	}
	return GetClaudeCliVersion()
}

func lookupCliVersion(ctx context.Context, client *http.Client) {
	ctx, cancel := context.WithTimeout(ctx, cliVersionTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, npmURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		cliVersion.mu.Lock()
		cliVersion.nextCheckAt = time.Now().Add(cliVersionRetry)
		cliVersion.mu.Unlock()
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		cliVersion.mu.Lock()
		cliVersion.nextCheckAt = time.Now().Add(cliVersionRetry)
		cliVersion.mu.Unlock()
		return
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(b, &pkg) != nil || !cliVersionRe.MatchString(pkg.Version) {
		cliVersion.mu.Lock()
		cliVersion.nextCheckAt = time.Now().Add(cliVersionRetry)
		cliVersion.mu.Unlock()
		return
	}
	cliVersion.mu.Lock()
	cliVersion.current = pkg.Version
	cliVersion.nextCheckAt = time.Now().Add(cliVersionTTL)
	cliVersion.mu.Unlock()
}

var uaClaudeCliRe = regexp.MustCompile(`claude-cli/\d+\.\d+\.\d+`)

// ApplyClaudeCliVersion rewrites claude-cli/x.y.z in header values to the
// live version.
func ApplyClaudeCliVersion(headers map[string]string) map[string]string {
	v := GetClaudeCliVersion()
	if !cliVersionRe.MatchString(v) || cmpVersion(v, "1.0.0") < 0 {
		return headers
	}
	out := make(map[string]string, len(headers))
	repl := "claude-cli/" + v
	for k, val := range headers {
		out[k] = uaClaudeCliRe.ReplaceAllString(val, repl)
	}
	return out
}
