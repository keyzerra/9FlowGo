package catalog

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Port of 9router open-sse/services/clinepassModels.js and
// open-sse/shared/clineAuth.js.

const (
	clinePassModelsEndpoint  = "https://api.cline.bot/api/v1/models"
	clineRecommendedEndpoint = "https://api.cline.bot/api/v1/ai/cline/recommended-models"
	clineModelsFetchTimeout  = 5 * time.Second
	clineAppVersion          = "0.6.5"
	clineReferer             = "https://cline.bot"
	clineTitle               = "Cline"
)

// ClineModel is one live model entry returned by Cline's /models endpoint.
type ClineModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type clineCredentials struct {
	apiKey      string
	accessToken string
}

// GetClineAccessToken mirrors getClineAccessToken: WorkOS JWTs get the
// "workos:" prefix; ClinePass keys (clp_...) stay verbatim.
func GetClineAccessToken(token string) string {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "workos:") {
		return trimmed
	}
	if clineWorkOSJWT.MatchString(trimmed) {
		return "workos:" + trimmed
	}
	return trimmed
}

var clineWorkOSJWT = regexp.MustCompile(`^eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)

// GetClineAuthorizationHeader mirrors getClineAuthorizationHeader.
func GetClineAuthorizationHeader(token string) string {
	if t := GetClineAccessToken(token); t != "" {
		return "Bearer " + t
	}
	return ""
}

// BuildClineHeaders mirrors buildClineHeaders (without extra headers).
func BuildClineHeaders(token string) map[string]string {
	h := map[string]string{
		"HTTP-Referer":       clineReferer,
		"X-Title":            clineTitle,
		"User-Agent":         "9Router/" + clineAppVersion,
		"X-PLATFORM":         runtime.GOOS,
		"X-PLATFORM-VERSION": runtime.Version(),
		"X-CLIENT-TYPE":      "9router",
		"X-CLIENT-VERSION":   clineAppVersion,
		"X-CORE-VERSION":     clineAppVersion,
		"X-IS-MULTIROOT":     "false",
	}
	if a := GetClineAuthorizationHeader(token); a != "" {
		h["Authorization"] = a
	}
	return h
}

func clineBuildModelListHeaders(creds clineCredentials) map[string]string {
	if creds.apiKey != "" {
		return map[string]string{"Accept": "application/json", "Authorization": "Bearer " + creds.apiKey}
	}
	h := BuildClineHeaders(creds.accessToken)
	h["Accept"] = "application/json"
	return h
}

func clineHTTPClient() *http.Client {
	return &http.Client{Timeout: clineModelsFetchTimeout}
}

var clineModelsEndpointOverride string
var clineRecommendedEndpointOverride string

func fetchClineRawModels(creds clineCredentials) []map[string]any {
	if creds.apiKey == "" && creds.accessToken == "" {
		return nil
	}
	url := clinePassModelsEndpoint
	if clineModelsEndpointOverride != "" {
		url = clineModelsEndpointOverride
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	for k, v := range clineBuildModelListHeaders(creds) {
		req.Header.Set(k, v)
	}
	resp, err := clineHTTPClient().Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	var raw any
	if json.Unmarshal(b, &raw) != nil {
		return nil
	}
	var list []any
	if arr, ok := raw.([]any); ok {
		list = arr
	} else if m, ok := raw.(map[string]any); ok {
		// The endpoint can answer {success:true,data:[...]}.
		if arr, ok := m["data"].([]any); ok {
			list = arr
		}
	}
	if list == nil {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, it := range list {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func fetchClineFreeTierModels() []ClineModel {
	url := clineRecommendedEndpoint
	if clineRecommendedEndpointOverride != "" {
		url = clineRecommendedEndpointOverride
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	resp, err := clineHTTPClient().Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	var parsed map[string]any
	if json.Unmarshal(b, &parsed) != nil {
		return nil
	}
	free, _ := parsed["free"].([]any)
	if len(free) == 0 {
		return nil
	}
	out := make([]ClineModel, 0, len(free))
	for _, it := range free {
		m, _ := it.(map[string]any)
		if m == nil {
			continue
		}
		id, _ := m["id"].(string)
		if strings.TrimSpace(id) == "" {
			continue
		}
		name, _ := m["name"].(string)
		if name == "" {
			name = id
		}
		out = append(out, ClineModel{ID: id, Name: name})
	}
	return out
}

// ResolveClinepassModels mirrors resolveClinepassModels: live catalog filtered
// to the cline-pass/ prefix.
func ResolveClinepassModels(accessToken, apiKey string) []ClineModel {
	raw := fetchClineRawModels(clineCredentials{accessToken: accessToken, apiKey: apiKey})
	if raw == nil {
		return nil
	}
	out := make([]ClineModel, 0)
	for _, m := range raw {
		id, _ := m["id"].(string)
		if !strings.HasPrefix(id, "cline-pass/") {
			continue
		}
		name, _ := m["name"].(string)
		if name == "" {
			name = id
		}
		out = append(out, ClineModel{ID: id, Name: name})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ResolveClineModels mirrors resolveClineModels: all models plus the free[]
// tier from the recommended feed (first writer wins on duplicate ids).
func ResolveClineModels(accessToken, apiKey string) []ClineModel {
	raw := fetchClineRawModels(clineCredentials{accessToken: accessToken, apiKey: apiKey})
	if raw == nil {
		return nil
	}
	seen := map[string]int{}
	out := make([]ClineModel, 0, len(raw))
	for _, m := range raw {
		id, _ := m["id"].(string)
		if strings.TrimSpace(id) == "" {
			continue
		}
		name, _ := m["name"].(string)
		if name == "" {
			name = id
		}
		seen[id] = len(out)
		out = append(out, ClineModel{ID: id, Name: name})
	}
	for _, m := range fetchClineFreeTierModels() {
		if _, ok := seen[m.ID]; !ok {
			seen[m.ID] = len(out)
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
