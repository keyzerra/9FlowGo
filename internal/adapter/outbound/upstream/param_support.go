package upstream

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// stripRule mirrors one STRIP_RULES entry of open-sse/translator/concerns/paramSupport.js.
type stripRule struct {
	provider             string
	match                func(model string) bool
	drop                 []string
	renameParams         [][2]string
	dropMessageFields    []string
	renameMessageFields  [][2]string
	flattenContent       bool
	maxOutputCap         int
	coerceToolSchemaNums bool
}

func reMatch(expr string) func(string) bool {
	re := regexp.MustCompile(expr)
	return re.MatchString
}

var (
	reCopilotClaude46 = regexp.MustCompile(`(?i)claude.*(opus|sonnet).*4\.6`)
	reClaude          = regexp.MustCompile(`(?i)claude`)
	reasoningEcho     = []string{"reasoning_content", "reasoning", "reasoning_details"}
)

var stripRules = []stripRule{
	{match: reMatch(`(?i)claude`), drop: []string{"temperature"}},
	{provider: "github", match: reMatch(`(?i)gpt-5\.4`), drop: []string{"temperature"}},
	{provider: "github", match: func(m string) bool { return reClaude.MatchString(m) && !reCopilotClaude46.MatchString(m) },
		drop: []string{"thinking", "reasoning_effort"}},
	{provider: "cloudflare-ai", flattenContent: true},
	// clampToModelMaxOutput needs the model capability table; the explicit cap applies.
	{provider: "volcengine-ark", match: reMatch(`(?i)kimi`), maxOutputCap: 32768},
	{provider: "groq", dropMessageFields: reasoningEcho},
	{provider: "mistral", drop: []string{"client_metadata"}, dropMessageFields: reasoningEcho},
	{provider: "cerebras", drop: []string{"client_metadata"}, dropMessageFields: reasoningEcho},
	{provider: "nvidia", drop: []string{"client_metadata", "prompt_cache_key", "service_tier", "anthropic_beta", "thinking_budget", "user_id", "custom_field"},
		renameMessageFields: [][2]string{{"reasoning", "reasoning_content"}}, coerceToolSchemaNums: true},
	{provider: "nvidia", match: reMatch(`(?i)minimax`), drop: []string{"thinking"}},
	{provider: "opencode-go", match: reMatch(`(?i)^deepseek`), drop: []string{"response_format"}},
	{provider: "opencode-go", match: reMatch(`(?i)^muse-ember-1\.1-free(?:\([^()]+\))?$`), drop: []string{"stop"}},
	{provider: "openai", renameParams: [][2]string{{"max_tokens", "max_completion_tokens"}}},
}

// StripUnsupportedParams removes request params a provider/model rejects
// upstream (stripUnsupportedParams). body is modified in place.
func StripUnsupportedParams(provider, model string, body map[string]any) map[string]any {
	if model == "" || body == nil {
		return body
	}
	for _, r := range stripRules {
		if r.provider != "" && r.provider != provider {
			continue
		}
		if r.match != nil && !r.match(model) {
			continue
		}
		for _, rn := range r.renameParams {
			v, ok := body[rn[0]]
			if !ok {
				continue
			}
			if _, has := body[rn[1]]; !has {
				body[rn[1]] = v
			}
			delete(body, rn[0])
		}
		for _, k := range r.drop {
			delete(body, k)
		}
		msgs, _ := body["messages"].([]any)
		if len(r.renameMessageFields) > 0 || len(r.dropMessageFields) > 0 {
			for _, m := range msgs {
				msg, _ := m.(map[string]any)
				if msg == nil || msg["role"] != "assistant" {
					continue
				}
				for _, rn := range r.renameMessageFields {
					v, ok := msg[rn[0]]
					if !ok {
						continue
					}
					ex, has := msg[rn[1]]
					s, isStr := ex.(string)
					if !has || ex == nil || (isStr && strings.TrimSpace(s) == "") {
						msg[rn[1]] = v
					}
					delete(msg, rn[0])
				}
				for _, k := range r.dropMessageFields {
					delete(msg, k)
				}
			}
		}
		if r.flattenContent {
			for _, m := range msgs {
				msg, _ := m.(map[string]any)
				parts, ok := msg["content"].([]any)
				if !ok {
					continue
				}
				var b strings.Builder
				for _, p := range parts {
					pm, _ := p.(map[string]any)
					if pm["type"] == "text" {
						if t, ok := pm["text"].(string); ok {
							b.WriteString(t)
						}
					}
				}
				msg["content"] = b.String()
			}
		}
		if r.maxOutputCap > 0 {
			for _, k := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
				if f, ok := body[k].(float64); ok && !math.IsInf(f, 0) && f > float64(r.maxOutputCap) {
					body[k] = float64(r.maxOutputCap)
				}
			}
		}
		if r.coerceToolSchemaNums {
			coerceSchemaNumbers(body["tools"])
		}
	}
	return body
}

var numericSchemaKeyword = regexp.MustCompile(`^(min|max)(imum|Length|Items|Properties)$|^multipleOf$`)

func coerceSchemaNumbers(node any) {
	switch n := node.(type) {
	case []any:
		for _, x := range n {
			coerceSchemaNumbers(x)
		}
	case map[string]any:
		for k, v := range n {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" && numericSchemaKeyword.MatchString(k) {
				if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
					n[k] = f
				}
			}
			coerceSchemaNumbers(v)
		}
	}
}
