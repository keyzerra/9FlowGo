// Port of 9router open-sse/utils/webCookieAuth.js + geminiCookies.js.
package weblogin

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// cookieAttributes are cookie blob attributes that are not name=value pairs.
var cookieAttributes = map[string]bool{
	"path": true, "domain": true, "expires": true, "max-age": true,
	"secure": true, "httponly": true, "samesite": true,
}

var bearerPrefixRe = regexp.MustCompile(`(?i)^bearer\s+`)
var cookiePrefixRe = regexp.MustCompile(`(?i)^cookie:`)

// StripCookieInputPrefix mirrors stripCookieInputPrefix.
func StripCookieInputPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	withoutBearer := bearerPrefixRe.ReplaceAllString(trimmed, "")
	return strings.TrimSpace(cookiePrefixRe.ReplaceAllString(withoutBearer, ""))
}

// ParseJSONCookiesToHeader mirrors parseJsonCookiesToHeader. Returns
// (header, isJSON, err). isJSON is false when the input is not JSON.
func ParseJSONCookiesToHeader(raw string) (string, bool, error) {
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
	for i, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			return "", true, fmt.Errorf("Invalid cookie JSON at index %d: expected an object", i)
		}
		name, ok := entry["name"].(string)
		if !ok || name == "" {
			return "", true, fmt.Errorf("Invalid cookie JSON at index %d: missing required field 'name'", i)
		}
		value, ok := entry["value"].(string)
		if !ok {
			return "", true, fmt.Errorf("Invalid cookie JSON at index %d: missing required field 'value'", i)
		}
		parts = append(parts, name+"="+value)
	}
	return strings.Join(parts, "; "), true, nil
}

// NormalizeCookieHeaderInput mirrors normalizeCookieHeaderInput.
func NormalizeCookieHeaderInput(raw string) (string, error) {
	stripped := StripCookieInputPrefix(raw)
	header, isJSON, err := ParseJSONCookiesToHeader(stripped)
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

// NormalizeSessionCookieHeader mirrors normalizeSessionCookieHeader.
func NormalizeSessionCookieHeader(raw, defaultCookieName string) string {
	stripped := StripCookieInputPrefix(raw)
	if stripped == "" {
		return ""
	}
	if header, isJSON, err := ParseJSONCookiesToHeader(stripped); err == nil && isJSON {
		return header
	}
	if strings.Contains(stripped, "=") {
		return stripped
	}
	return defaultCookieName + "=" + stripped
}

// NormalizeSessionCookieHeaders mirrors normalizeSessionCookieHeaders.
func NormalizeSessionCookieHeaders(rawValues []string, defaultCookieName string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range rawValues {
		normalized := NormalizeSessionCookieHeader(raw, defaultCookieName)
		if normalized == "" || seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, normalized)
	}
	return out
}

// PlaywrightCookie is the browser addCookies() shape.
type PlaywrightCookie struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Domain string `json:"domain"`
	Path   string `json:"path"`
	Secure bool   `json:"secure"`
}

// ToPlaywrightCookies mirrors toPlaywrightCookies.
func ToPlaywrightCookies(raw, defaultDomain string) []PlaywrightCookie {
	bareDomain := strings.TrimPrefix(defaultDomain, ".")
	var out []PlaywrightCookie
	for _, part := range strings.Split(raw, ";") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		eq := strings.Index(trimmed, "=")
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(trimmed[:eq])
		value := strings.TrimSpace(trimmed[eq+1:])
		if name == "" || value == "" || cookieAttributes[strings.ToLower(name)] {
			continue
		}
		domain := defaultDomain
		if strings.HasPrefix(name, "__Host-") {
			domain = bareDomain
		}
		out = append(out, PlaywrightCookie{Name: name, Value: value, Domain: domain, Path: "/", Secure: true})
	}
	return out
}

// ExtractCookieValue mirrors extractCookieValue.
func ExtractCookieValue(raw, cookieName string) string {
	trimmed := StripCookieInputPrefix(raw)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, ";") {
		pattern := `(?:^|;\s*)` + regexp.QuoteMeta(cookieName) + `=([^;\s]+)`
		re := regexp.MustCompile(pattern)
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

// BuildGrokCookieHeader mirrors buildGrokCookieHeader.
func BuildGrokCookieHeader(raw string) string {
	sso := ExtractCookieValue(raw, "sso")
	if sso == "" {
		return ""
	}
	parts := []string{"sso=" + sso}
	for _, name := range []string{"sso-rw", "cf_clearance", "__cf_bm"} {
		re := regexp.MustCompile(`(?:^|;\s*)` + regexp.QuoteMeta(name) + `=`)
		if re.MatchString(raw) {
			if v := ExtractCookieValue(raw, name); v != "" {
				parts = append(parts, name+"="+v)
			}
		}
	}
	return strings.Join(parts, "; ")
}

// CookieJar parses a raw Cookie header into a name→value map.
func CookieJar(raw string) map[string]string {
	jar := map[string]string{}
	for _, part := range strings.Split(raw, ";") {
		eq := strings.Index(part, "=")
		if eq <= 0 {
			continue
		}
		jar[strings.TrimSpace(part[:eq])] = strings.TrimSpace(part[eq+1:])
	}
	return jar
}

// NormalizeGeminiCookieInput mirrors normalizeGeminiCookieInput.
func NormalizeGeminiCookieInput(raw, cookieName string) string {
	if cookieName == "" {
		cookieName = "__Secure-1PSID"
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "{") {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			cookies := parsed
			if inner, ok := parsed["cookies"].(map[string]any); ok {
				cookies = inner
			}
			var pairs []string
			for name, v := range cookies {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					pairs = append(pairs, name+"="+strings.TrimSpace(s))
				}
			}
			if len(pairs) > 0 {
				return strings.Join(pairs, "; ")
			}
		}
	}
	if strings.Contains(trimmed, "=") {
		return trimmed
	}
	return cookieName + "=" + trimmed
}

// NormalizeGeminiValidationCookie mirrors normalizeGeminiValidationCookie.
// Returns "" when no non-empty __Secure-1PSID is present.
func NormalizeGeminiValidationCookie(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = cookiePrefixRe.ReplaceAllString(trimmed, "")
	cookie := NormalizeGeminiCookieInput(strings.TrimSpace(trimmed), "__Secure-1PSID")
	if cookie == "" {
		return ""
	}
	for _, part := range strings.Split(cookie, ";") {
		p := strings.TrimSpace(part)
		lower := strings.ToLower(p)
		if strings.HasPrefix(lower, "__secure-1psid=") {
			value := strings.TrimSpace(p[strings.Index(p, "=")+1:])
			if value == "" {
				return ""
			}
			return cookie
		}
	}
	return ""
}
