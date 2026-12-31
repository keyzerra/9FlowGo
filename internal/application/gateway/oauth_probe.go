package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Credential checks that spend no quota (9router
// src/app/api/providers/[id]/test/testUtils.js and providers/validate).

// probe is one HTTP request that only a valid credential passes.
type probe struct {
	method, url, body string
	headers           map[string]string
	accept            []int // error statuses that still prove the credential
	softMessage       map[int]string
}

// oauthProbes check signed-in accounts. A provider in refreshProbes is checked
// by renewing its token instead.
var oauthProbes = map[string]probe{
	"codex": {method: http.MethodPost, url: "https://chatgpt.com/backend-api/codex/responses",
		// Invalid on purpose: 400 means the account was accepted.
		body:    `{"model":"gpt-5.3-codex","input":[],"stream":false,"store":false}`,
		headers: map[string]string{"originator": "codex_cli_rs", "User-Agent": "codex_cli_rs/0.177.1"}, accept: []int{400}},
	"gemini-cli":  {url: "https://www.googleapis.com/oauth2/v1/userinfo?alt=json"},
	"antigravity": {url: "https://www.googleapis.com/oauth2/v1/userinfo?alt=json"},
	"github":      {url: "https://api.github.com/user", headers: map[string]string{"User-Agent": "9Router", "Accept": "application/vnd.github+json"}},
	"qoder":       {url: "https://openapi.qoder.sh/api/v1/userinfo"},
	"qoder-cn":    {url: "https://openapi.qoder.com.cn/api/v1/userinfo"},
	"kilocode":    {url: "https://api.kilo.ai/api/profile"},
	"cline":       {url: "https://api.cline.bot/api/v1/users/me"},
	"freepi":      {url: "https://api.freepi.ai/me"},
	"agentastic":  {url: "https://api.agentastic.ai/v1/user", headers: map[string]string{"User-Agent": "agentastic-cli/0.28.1"}},
	"gitlab":      {url: "https://gitlab.com/api/v4/user"},
	"kimchi":      {url: "https://api.cast.ai/v1/llm/openai/supported-providers", headers: map[string]string{"User-Agent": "kimchi/0.1.40"}},
	"muse":        {url: "https://api.meta.ai/v1/models", headers: map[string]string{"x-api-version": "1.0.0"}},
	"nous": {method: http.MethodPost, url: "https://inference-api.nousresearch.com/v1/chat/completions",
		body: `{"model":"` + upstream.NousValidationModel + `","messages":[{"role":"user","content":"ping"}],"max_tokens":1,"stream":false}`},
	"opencode-go":  {url: "https://opencode.ai/console/api/user", headers: map[string]string{"User-Agent": "opencode/1.18.31"}},
	"opencode-zen": {url: "https://opencode.ai/console/api/user", headers: map[string]string{"User-Agent": "opencode/1.18.31"}},
	"grok-cli": {url: "https://cli-chat-proxy.grok.com/v1/user", headers: map[string]string{"x-xai-token-auth": "xai-grok-cli",
		"x-grok-client-identifier": "grok-pager"}, accept: []int{402},
		softMessage: map[int]string{402: "Connected, but Grok Build credits are exhausted (spending limit). Add credits or upgrade SuperGrok."}},
}

var refreshProbes = map[string]bool{"claude": true, "kiro": true, "kimi": true}

// probeOAuth tests a signed-in account; ok is false when the provider has no
// cheap check.
func (s *ChatService) probeOAuth(ctx context.Context, p catalog.Provider, conn *connection.Connection, res *ConnTestResult) (status int, ok bool) {
	if refreshProbes[p.ID] {
		if res.Refreshed {
			res.Valid = true
			return 0, true
		}
		if conn.RefreshToken == "" {
			return 0, false
		}
		if _, err := s.refresh(ctx, p, conn.ID, conn.AccessToken); err != nil {
			res.Error = "Token invalid or revoked (" + clip(err.Error(), 160) + ")"
			return http.StatusUnauthorized, true
		}
		res.Valid, res.Refreshed = true, true
		return 0, true
	}
	pr, found := oauthProbes[p.ID]
	if !found {
		return 0, false
	}
	if p.ID == "nous" {
		pr.body = strings.Replace(pr.body, upstream.NousValidationModel, upstream.NousFreeModel(ctx, nil), 1)
	}
	secret := callSecret(p, conn)
	if p.ID == "cline" && strings.HasPrefix(secret, "eyJ") {
		secret = "workos:" + secret // the account endpoint wants the token's issuer
	}
	pr.headers = withHeader(pr.headers, "Authorization", "Bearer "+secret)
	status, _, err := s.sendProbe(ctx, p, conn, pr)
	accepted := err == nil && status >= 200 && status < 300
	for _, a := range pr.accept {
		accepted = accepted || status == a
	}
	switch {
	case err != nil:
		res.Error = "upstream request failed: " + err.Error()
	case accepted:
		res.Valid, res.Error = true, pr.softMessage[status]
	case status == http.StatusUnauthorized:
		res.Error = "Token invalid or revoked"
	case status == http.StatusForbidden:
		res.Error = "Access denied"
	default:
		res.Error = fmt.Sprintf("API returned %d", status)
	}
	return status, true
}

func withHeader(h map[string]string, k, v string) map[string]string {
	out := map[string]string{k: v}
	for a, b := range h {
		out[a] = b
	}
	return out
}

// sendProbe sends pr the way the connection's requests travel (its proxy).
func (s *ChatService) sendProbe(ctx context.Context, p catalog.Provider, conn *connection.Connection, pr probe) (int, []byte, error) {
	st, err := s.d.Settings.Get(ctx)
	if err != nil {
		return 0, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	call := s.upstreamCall(ctx, &request{settings: st, internal: true}, p, "", conn)
	if pr.method == "" {
		pr.method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, pr.method, pr.url, bytes.NewReader([]byte(pr.body)))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if pr.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range pr.headers {
		req.Header.Set(k, v)
	}
	sender, ok := s.d.Executor.(interface {
		Do(call port.UpstreamCall, req *http.Request) (*http.Response, error)
	})
	if !ok {
		return 0, nil, fmt.Errorf("the executor cannot send probes")
	}
	resp, err := sender.Do(call, req)
	if err != nil {
		if sec := call.Secret; sec != "" {
			err = fmt.Errorf("%s", strings.ReplaceAll(err.Error(), sec, "[redacted]"))
		}
		return 0, nil, err
	}
	defer resp.Body.Close()
	head, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, head, nil
}

// refusedText matches replies that refuse the credential under another status:
// Google and xAI answer 400, Brave and Black Forest Labs 422, NanoBanana 200.
var refusedText = regexp.MustCompile(`(?i)api key not valid|(invalid|incorrect) (api|subscription) (key|token)|(api key|token) is invalid|subscription_token_invalid|"code":\s*401\b|error_not_logged_in`)

// keyRefused reports whether a reply turns the credential itself down.
func keyRefused(status int, body []byte) bool {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return true
	}
	return status < 500 && status != http.StatusTooManyRequests && refusedText.Match(body)
}

// serviceProbes are cheap checks of media and search services whose general
// one (serviceProbe) would bill or prove nothing.
var serviceProbes = map[string]func(key string) probe{
	"desearch": func(k string) probe {
		return probe{url: "https://api.desearch.ai/desearch/balance", headers: map[string]string{"Authorization": k}}
	},
	"assemblyai": func(k string) probe {
		// The original asks /v1/account, which is gone (404 for every key).
		return probe{url: "https://api.assemblyai.com/v2/transcript?limit=1", headers: map[string]string{"Authorization": k}}
	},
	"black-forest-labs": func(k string) probe {
		return probe{url: "https://api.bfl.ai/v1/credits", headers: map[string]string{"x-key": k}}
	},
	"stability-ai": func(k string) probe {
		return probe{url: "https://api.stability.ai/v1/user/balance", headers: map[string]string{"Authorization": "Bearer " + k}}
	},
	"voyage-ai": func(k string) probe { // notices missing input before a wrong key
		return probe{method: http.MethodPost, url: "https://api.voyageai.com/v1/embeddings", body: `{"model":"voyage-3.5-lite","input":["ping"]}`,
			headers: map[string]string{"Authorization": "Bearer " + k}}
	},
	"fal-ai": func(k string) probe {
		return probe{url: "https://api.fal.ai/v1/models?limit=1", headers: map[string]string{"Authorization": "Key " + k}}
	},
	"elevenlabs": func(k string) probe {
		return probe{url: "https://api.elevenlabs.io/v1/voices", headers: map[string]string{"xi-api-key": k}}
	},
	"deepgram": func(k string) probe {
		return probe{url: "https://api.deepgram.com/v1/projects", headers: map[string]string{"Authorization": "Token " + k}}
	},
}

// serviceProbe sends a near-empty request to one of the provider's own
// services: a wrong key is refused before the missing input is noticed.
func serviceProbe(p catalog.Provider, conn *connection.Connection) (probe, bool) {
	key := conn.Secret()
	if f, ok := serviceProbes[p.ID]; ok {
		return f(key), true
	}
	if p.SystemOneURL != "" {
		return probe{method: http.MethodPost, url: p.SystemOneURL, body: `{}`, headers: map[string]string{"Authorization": "Bearer " + key}}, true
	}
	for _, kind := range []string{catalog.MediaSearch, catalog.MediaFetch, catalog.MediaTTS, catalog.MediaSTT, catalog.MediaEmbeddings, catalog.MediaImage, catalog.MediaVideo} {
		c, ok := p.Media[kind]
		if !ok {
			continue
		}
		u := c.BaseURL
		if b := conn.Options["baseUrl"]; b != "" {
			u = b
		}
		if !strings.HasPrefix(u, "http") || strings.Contains(u, "{") {
			continue
		}
		pr := probe{method: strings.ToUpper(c.Method), url: u, headers: map[string]string{}}
		if pr.method == "" {
			pr.method = http.MethodPost
		}
		query := func(name string) {
			sep := "?"
			if strings.Contains(pr.url, "?") {
				sep = "&"
			}
			pr.url += sep + name + "=" + url.QueryEscape(key) + "&q=ping"
		}
		switch c.AuthHeader {
		case "", "bearer":
			pr.headers["Authorization"] = "Bearer " + key
		case "key":
			if kind == catalog.MediaSearch {
				query("key")
			} else {
				pr.headers["Authorization"] = "Key " + key
			}
		case "token":
			pr.headers["Authorization"] = "Token " + key
		case "basic":
			pr.headers["Authorization"] = "Basic " + basicKey(key)
		case "api_key":
			query("api_key")
		case "x-api-key", "x-key", "xi-api-key", "x-subscription-token", "x-goog-api-key":
			pr.headers[c.AuthHeader] = key
		default:
			continue
		}
		if pr.method != http.MethodGet {
			pr.body = `{"query":"ping","q":"ping","url":"https://example.com"}`
			if kind != catalog.MediaSearch && kind != catalog.MediaFetch {
				pr.body = `{}` // no input: nothing to bill
			}
		}
		return pr, true
	}
	return probe{}, false
}

// basicKey accepts "user:password" and an already encoded pair.
func basicKey(key string) string {
	if strings.Contains(key, ":") {
		return base64.StdEncoding.EncodeToString([]byte(key))
	}
	return key
}

// testService checks a provider without a chat model. A provider nothing can
// be asked is accepted: its first real request tells.
func (s *ChatService) testService(ctx context.Context, conn *connection.Connection, p catalog.Provider, save bool) (ConnTestResult, error) {
	res := ConnTestResult{TestedAt: s.d.Clock.Now(), Valid: true}
	status := 0
	if pr, ok := serviceProbe(p, conn); ok {
		var body []byte
		var err error
		status, body, err = s.sendProbe(ctx, p, conn, pr)
		res.LatencyMs = s.d.Clock.Now().Sub(res.TestedAt).Milliseconds()
		switch {
		case err != nil:
			res.Valid, res.Error = false, "upstream request failed: "+err.Error()
		case keyRefused(status, body):
			res.Valid, res.Error = false, "Invalid API key"
		}
	} else if conn.AuthType == connection.AuthOAuth {
		res.Valid, res.Error = false, "Provider test not supported"
		return res, nil // proves nothing about the account: leave its status alone
	}
	if !save {
		return res, nil
	}
	conn.RecordTest(res.Valid, res.Error, status, s.d.Clock.Now())
	return res, s.d.Connections.Save(ctx, conn)
}

// callSecret is the credential p's requests carry: Nous takes the agent key it
// issued for the account instead of the sign-in token.
func callSecret(p catalog.Provider, conn *connection.Connection) string {
	if p.ID == "nous" && conn.APIKey != "" {
		return conn.APIKey
	}
	return conn.Secret()
}

// keyURLs answer 200 to a valid API key and spend nothing.
var keyURLs = map[string]string{
	"adaption":          "https://api.prod.adaptionlabs.ai/api/v1/models",
	"agnes":             "https://apihub.agnes-ai.com/v1/models",
	"api-airforce":      "https://api.airforce/v1/models",
	"atria":             "https://api.atria-asi.ai/v1/models",
	"bai":               "https://api.b.ai/v1/models",
	"baidu":             "https://qianfan.baidubce.com/v2/models",
	"bazaarlink":        "https://bazaarlink.ai/api/v1/models",
	"bluesminds":        "https://api.bluesminds.com/v1/models",
	"cerebras":          "https://api.cerebras.ai/v1/models",
	"chutes":            "https://llm.chutes.ai/v1/models",
	"cohere":            "https://api.cohere.ai/v1/models",
	"commandcode":       "https://api.commandcode.ai/alpha/whoami?limits=1",
	"dahl":              "https://inference.dahl.global/v1/models",
	"deeprelay":         "https://api.deeprelay.ai/v1/models",
	"deepseek":          "https://api.deepseek.com/models",
	"desearch":          "https://api.desearch.ai/desearch/balance",
	"featherless":       "https://api.featherless.ai/v1/models",
	"fireworks":         "https://api.fireworks.ai/inference/v1/models",
	"gemini":            "https://generativelanguage.googleapis.com/v1beta/models?pageSize=1",
	"grok-tts":          "https://api.x.ai/v1/models",
	"groq":              "https://api.groq.com/openai/v1/models",
	"hyperbolic":        "https://api.hyperbolic.xyz/v1/models",
	"kilo-gateway":      "https://api.kilo.ai/api/gateway/models",
	"kimchi":            "https://api.cast.ai/v1/llm/openai/supported-providers",
	"llm7":              "https://api.llm7.io/v1/models",
	"mistral":           "https://api.mistral.ai/v1/models",
	"morph":             "https://api.morphllm.com/v1/models",
	"muse":              "https://api.meta.ai/v1/models",
	"nanobanana":        "https://api.nanobananaapi.ai/api/v1/common/credit",
	"nebius":            "https://api.studio.nebius.ai/v1/models",
	"nvidia":            "https://integrate.api.nvidia.com/v1/models",
	"ollama":            "https://ollama.com/api/tags",
	"openai":            "https://api.openai.com/v1/models",
	"opendesign-go":     "https://amr-link.open-design.ai/v1/models",
	"openrouter":        "https://openrouter.ai/api/v1/auth/key",
	"perplexity":        "https://api.perplexity.ai/v1/models",
	"perplexity-agent":  "https://api.perplexity.ai/v1/models",
	"poolside":          "https://inference.poolside.ai/v1/models",
	"qwencloud":         "https://token-plan.maas.qwencloudapi.com/compatible-mode/v1/models",
	"runcrate":          "https://www.runcrate.ai/api/v1/billing/balance",
	"sambanova":         "https://api.sambanova.ai/v1/models",
	"sensenova":         "https://token.sensenova.cn/v1/models",
	"sensenova-intl":    "https://token.sensenova.ai/v1/models",
	"siliconflow":       "https://api.siliconflow.com/v1/models",
	"synthetic":         "https://api.synthetic.new/v2/quotas",
	"system-duo":        "https://app.vllm-sr.ai/pt/api/keys/self", // its model list is open to all
	"tagflow":           "https://api.tagflow-ai.com/v1/models",
	"tencent":           "https://api.hunyuan.cloud.tencent.com/v1/models",
	"tinyfish":          "https://api.search.tinyfish.ai/usage?limit=1",
	"together":          "https://api.together.xyz/v1/models",
	"tokenharbor":       "https://tokenharbor.ai/v1/models",
	"tokenrouter":       "https://api.tokenrouter.com/v1/models",
	"venice":            "https://api.venice.ai/api/v1/models",
	"vercel-ai-gateway": "https://ai-gateway.vercel.sh/v1/models",
	"xai":               "https://api.x.ai/v1/models",
	"xiaomi-mimo":       "https://api.xiaomimimo.com/v1/models",
	"xiaomi-tokenplan":  "https://token-plan-sgp.xiaomimimo.com/v1/models",
	"xquik":             "https://xquik.com/api/v1/credits",
}

// openLists are the providers whose keyURL answers anyone, so it proves nothing
// about the key. They get a chat request without messages instead: a wrong key
// is refused first, a right one fails on the missing messages and costs nothing.
var openLists = map[string]bool{"api-airforce": true, "dahl": true, "kilo-gateway": true, "morph": true, "nvidia": true,
	"ollama": true, "sambanova": true, "venice": true}

// oneTokenKeys name the model for providers that look at the key last: only a
// complete request tells a wrong one, so the shortest possible is sent.
var oneTokenKeys = map[string]string{"tagflow": "tagflow-code-mini-1"}

// noCreditKeys answer 403 to a right key: xAI without credit, Xiaomi's token
// plan without the permission to list models.
var noCreditKeys = map[string]bool{"xai": true, "xiaomi-tokenplan": true}

// probeKey checks an API key at the provider's free endpoint; ok is false when
// it has none.
func (s *ChatService) probeKey(ctx context.Context, p catalog.Provider, conn *connection.Connection, res *ConnTestResult) (status int, ok bool) {
	pr := probe{url: keyURLs[p.ID]}
	if p.ID == "ollama-local" {
		host := strings.TrimSuffix(strings.TrimRight(firstNonEmpty(conn.Options["baseUrl"], "http://localhost:11434"), "/"), "/v1")
		pr.url = host + "/api/tags"
	}
	if p.ID == "xiaomi-tokenplan" { // a key only works in the region that issued it
		if base := p.Regions[firstNonEmpty(conn.Options["region"], p.DefaultRegion)]; base != "" {
			pr.url = strings.TrimRight(base, "/") + "/models"
		}
	}
	if pr.url == "" {
		return 0, false
	}
	switch key := conn.Secret(); {
	case key == "":
	case p.ID == "gemini":
		pr.headers = map[string]string{"x-goog-api-key": key}
	default:
		pr.headers = map[string]string{"Authorization": "Bearer " + key}
	}
	open := openLists[p.ID] && p.BaseURL != "" && len(p.Models) > 0
	if open {
		body, _ := json.Marshal(map[string]any{"model": firstNonEmpty(p.Models[0].Upstream, p.Models[0].ID), "messages": []any{}})
		pr.method, pr.url, pr.body = http.MethodPost, p.BaseURL, string(body)
	}
	if model := oneTokenKeys[p.ID]; model != "" {
		open = true
		body, _ := json.Marshal(map[string]any{"model": model, "max_tokens": 1, "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
		pr.method, pr.url, pr.body = http.MethodPost, p.BaseURL, string(body)
	}
	status, body, err := s.sendProbe(ctx, p, conn, pr)
	switch {
	case err != nil:
		res.Error = "upstream request failed: " + err.Error()
	case status == http.StatusForbidden && noCreditKeys[p.ID]:
		res.Valid = true
	case keyRefused(status, body):
		res.Error = "Invalid API key"
	case status < 300 || open && status < 500:
		res.Valid = true
	case status >= 500 || status == http.StatusTooManyRequests || status == http.StatusNotFound || status == http.StatusGone:
		res.Error = fmt.Sprintf("Provider error HTTP %d", status)
	default:
		res.Error = "Invalid API key"
	}
	return status, true
}
