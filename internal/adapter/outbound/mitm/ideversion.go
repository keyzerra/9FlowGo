package mitm

import (
	"net/http"
	"strings"
)

// Port of 9router src/mitm/antigravityIdeVersion.js: generation requests carry
// the Hub desktop version the Antigravity 2.x backend accepts; every other
// passthrough request keeps the client's identity.

// AntigravityIDEVersion is the version written into the IDE markers.
const AntigravityIDEVersion = "2.33.0"

const (
	uaHubPrefix  = "antigravity/hub/"
	uaBarePrefix = "antigravity/"
)

func isGeneration(url string) bool {
	return strings.Contains(url, ":generateContent") || strings.Contains(url, ":streamGenerateContent")
}

func shouldRewriteMetadata(v any) bool {
	m, ok := v.(*object)
	if !ok {
		return false
	}
	if strings.EqualFold(str(m.vals["ideName"]), "antigravity") || strings.EqualFold(str(m.vals["ideType"]), "ANTIGRAVITY") {
		return true
	}
	_, has := m.vals["ideVersion"]
	return has
}

// rewriteUserAgent replaces the version token and keeps the suffix.
func rewriteUserAgent(ua, version string) string {
	for _, prefix := range []string{uaHubPrefix, uaBarePrefix} {
		if rest, ok := strings.CutPrefix(ua, prefix); ok {
			suffix := ""
			if i := strings.IndexByte(rest, ' '); i >= 0 {
				suffix = rest[i:]
			}
			return prefix + version + suffix
		}
	}
	return ua
}

// overrideIDEVersion edits h in place and returns the body to forward.
func overrideIDEVersion(body []byte, h http.Header, url string) []byte {
	if !isGeneration(url) {
		return body
	}
	if ua := h.Get("User-Agent"); ua != "" {
		h.Set("User-Agent", rewriteUserAgent(ua, AntigravityIDEVersion))
	}
	v, err := parseJSON(body)
	if err != nil {
		return body
	}
	md := dig(v, "metadata")
	if !shouldRewriteMetadata(md) {
		return body
	}
	md.(*object).set("ideVersion", AntigravityIDEVersion)
	return stringify(v)
}
