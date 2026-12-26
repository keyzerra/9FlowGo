package translator

import (
	"regexp"
	"strings"
)

// Thinking intent across dialects (9router translator/concerns/thinking.js and
// thinkingUnified.js). The OpenAI pivot carries it as reasoning_effort:
//
//	Claude  thinking{type:enabled,budget_tokens} | {type:adaptive}+output_config.effort
//	Gemini  generationConfig.thinkingConfig{thinkingBudget|thinkingLevel}
//	OpenAI  reasoning_effort (none|minimal|low|medium|high|xhigh|max)

// levelBudget is the web-standard level → budget_tokens table.
var levelBudget = map[string]int{
	"minimal": 512, "low": 1024, "medium": 8192, "high": 24576, "xhigh": 32768, "max": 128000,
}

// budgetLevel maps a numeric budget to the nearest level ("" for none).
func budgetLevel(b int) string {
	switch {
	case b <= 0:
		return ""
	case b <= 768:
		return "minimal"
	case b <= 4096:
		return "low"
	case b <= 16384:
		return "medium"
	case b <= 28672:
		return "high"
	case b <= 80384:
		return "xhigh"
	}
	return "max"
}

func normEffort(e string) string {
	e = strings.ToLower(strings.TrimSpace(e))
	switch e {
	case "off", "disabled":
		return "none"
	case "ultra":
		return "max"
	case "auto":
		return "high"
	}
	if e == "none" {
		return e
	}
	if _, ok := levelBudget[e]; ok {
		return e
	}
	return ""
}

// ---- Claude ----

// claudeThinkingToEffort reads Claude thinking settings as an effort level.
func claudeThinkingToEffort(body map[string]any) string {
	if e := normEffort(asString(asMap(body["output_config"])["effort"])); e != "" {
		return e
	}
	t := asMap(body["thinking"])
	switch asString(t["type"]) {
	case "enabled":
		if l := budgetLevel(int(asInt(t["budget_tokens"]))); l != "" {
			return l
		}
		return "medium"
	case "adaptive":
		return "high"
	case "disabled":
		return "none"
	}
	return ""
}

// Claude models before 4.6 take a token budget; later ones use adaptive
// thinking with an effort level.
var claudeBudgetModel = regexp.MustCompile(`(?i)claude-(3|instant|2)|claude-(opus|sonnet|haiku)-4-[0-5]\b|claude-(opus|sonnet|haiku)-4(-\d{8})?$|claude-[0-9.]+-(opus|sonnet|haiku)`)

// applyClaudeThinking writes effort into a Claude request.
func applyClaudeThinking(model string, out map[string]any, effort string) {
	effort = normEffort(effort)
	if effort == "" {
		return
	}
	if effort == "none" {
		out["thinking"] = map[string]any{"type": "disabled"}
		return
	}
	if claudeBudgetModel.MatchString(model) {
		budget := levelBudget[effort]
		if budget < 1024 {
			budget = 1024
		}
		if budget > 64000 {
			budget = 64000
		}
		if mt := int(asInt(out["max_tokens"])); mt <= budget {
			out["max_tokens"] = budget + DefaultMaxTokens
		}
		out["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
	} else {
		level := effort
		switch effort {
		case "minimal":
			level = "low"
		case "xhigh":
			level = "max"
		}
		out["thinking"] = map[string]any{"type": "adaptive"}
		out["output_config"] = map[string]any{"effort": level}
	}
	// Claude rejects a custom temperature/top_p while thinking.
	delete(out, "temperature")
	delete(out, "top_p")
}

func claudeThinkingOn(out map[string]any) bool {
	switch asString(asMap(out["thinking"])["type"]) {
	case "enabled", "adaptive":
		return true
	}
	return false
}

// ---- Gemini ----

func geminiThinkingToEffort(gc map[string]any) string {
	tc := asMap(gc["thinkingConfig"])
	if tc == nil {
		return ""
	}
	if l := normEffort(asString(tc["thinkingLevel"])); l != "" {
		return l
	}
	if v, ok := tc["thinkingBudget"]; ok {
		b := asInt(v)
		switch {
		case b == 0:
			return "none"
		case b < 0:
			return "high"
		}
		return budgetLevel(int(b))
	}
	return ""
}

// applyGeminiThinking writes effort into generationConfig.
func applyGeminiThinking(model string, gc map[string]any, effort string) {
	effort = normEffort(effort)
	if effort == "" {
		return
	}
	tc := map[string]any{}
	if isGemini3(model) {
		level := effort
		switch effort {
		case "none":
			level = "minimal" // Gemini 3 cannot disable thinking
		case "xhigh", "max":
			level = "high"
		}
		tc["thinkingLevel"] = level
		tc["includeThoughts"] = true
	} else if effort == "none" {
		tc["thinkingBudget"] = 0
	} else {
		budget := levelBudget[effort]
		if budget > 32768 {
			budget = 32768
		}
		tc["thinkingBudget"] = budget
		tc["includeThoughts"] = true
	}
	gc["thinkingConfig"] = tc
}
