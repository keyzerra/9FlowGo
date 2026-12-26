// Port of 9router open-sse/utils/webCookieAuth.js — cookie-input normalization
// for web-cookie providers (bare value, name=value, DevTools blob, or
// cookie-editor JSON array) to a Cookie header string.
package upstream

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var cookieBearerPrefix = regexp.MustCompile(`(?i)^bearer\s+`)
var cookieHeaderPrefix = regexp.MustCompile(`(?i)^cookie:`)

var cookieAttributeNames = map[string]bool{
	"path": true, "domain": true, "expires": true, "max-age": true,
	"secure": true, "httponly": true, "samesite": true,
}

func cookieStripInputPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	withoutBearer := cookieBearerPrefix.ReplaceAllString(trimmed, "")
	return strings.TrimSpace(cookieHeaderPrefix.ReplaceAllString(withoutBearer, ""))
}

// cookieParseJSONToHeader parses a JSON array of cookie objects (or a
// {cookies: [...]} export). Returns (header, isJSON, err).
func cookieParseJSONToHeader(raw string) (string, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || (!strings.HasPrefix(trimmed, "[") && !strings.HasPrefix(trimmed, "{")) {
		return "", false, nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return "", false, nil
	}
	list, ok := parsed.([]any)
	if !ok {
		if m, isObj := parsed.(map[string]any); isObj {
			list, ok = m["cookies"].([]any)
		}
	}
	if !ok {
		return "", false, nil
	}
	if len(list) == 0 {
		return "", true, nil
	}
	parts := make([]string, 0, len(list))
	for i, x := range list {
		entry, isObj := x.(map[string]any)
		if !isObj {
			return "", true, fmt.Errorf("Invalid cookie JSON at index %d: expected an object", i)
		}
		name, nameOK := entry["name"].(string)
		if !nameOK || name == "" {
			return "", true, fmt.Errorf("Invalid cookie JSON at index %d: missing required field 'name'", i)
		}
		value, valOK := entry["value"].(string)
		if !valOK {
			return "", true, fmt.Errorf("Invalid cookie JSON at index %d: missing required field 'value'", i)
		}
		parts = append(parts, name+"="+value)
	}
	return strings.Join(parts, "; "), true, nil
}

// normalizeCookieHeaderInput normalizes a complete cookie jar without treating
// a bare value as a session.
func normalizeCookieHeaderInput(raw string) (string, error) {
	stripped := cookieStripInputPrefix(raw)
	header, isJSON, err := cookieParseJSONToHeader(stripped)
	if err != nil {
		return "", err
	}
	if isJSON {
		return header, nil
	}
	if strings.HasPrefix(stripped, "[") || strings.HasPrefix(stripped, "{") {
		return "", fmt.Errorf("Invalid cookie JSON: expected an array of cookie objects or an object with a cookies array")
	}
	return stripped, nil
}

func normalizeSessionCookieHeader(raw, defaultCookieName string) (string, error) {
	stripped := cookieStripInputPrefix(raw)
	if stripped == "" {
		return "", nil
	}
	header, isJSON, err := cookieParseJSONToHeader(stripped)
	if err != nil {
		return "", err
	}
	if isJSON {
		return header, nil
	}
	if strings.Contains(stripped, "=") {
		return stripped, nil
	}
	return defaultCookieName + "=" + stripped, nil
}

func normalizeSessionCookieHeaders(rawValues []string, defaultCookieName string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, raw := range rawValues {
		normalized, err := normalizeSessionCookieHeader(raw, defaultCookieName)
		if err != nil {
			return nil, err
		}
		if normalized == "" || seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, normalized)
	}
	return out, nil
}

// extractCookieValue extracts a single cookie's value from whatever the user
// pasted (bare value, single pair, or full DevTools blob).
func extractCookieValue(rawValue, cookieName string) string {
	trimmed := cookieStripInputPrefix(rawValue)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, ";") {
		re := regexp.MustCompile("(?:^|;\\s*)" + regexp.QuoteMeta(cookieName) + "=([^;\\s]+)")
		if m := re.FindStringSubmatch(trimmed); m != nil {
			return m[1]
		}
		return ""
	}
	prefix := cookieName + "="
	if strings.HasPrefix(trimmed, prefix) {
		return trimmed[len(prefix):]
	}
	return trimmed
}

// buildGrokCookieHeader builds the Cookie header value for grok.com from
// whatever the user pasted. Always emits sso=<value>; forwards sso-rw,
// cf_clearance and __cf_bm only when present as real cookie pairs.
func buildGrokCookieHeader(rawValue string) string {
	sso := extractCookieValue(rawValue, "sso")
	if sso == "" {
		return ""
	}
	parts := []string{"sso=" + sso}
	for _, name := range []string{"sso-rw", "cf_clearance", "__cf_bm"} {
		if regexp.MustCompile("(?:^|;\\s*)" + regexp.QuoteMeta(name) + "=").MatchString(rawValue) {
			if value := extractCookieValue(rawValue, name); value != "" {
				parts = append(parts, name+"="+value)
			}
		}
	}
	return strings.Join(parts, "; ")
}
