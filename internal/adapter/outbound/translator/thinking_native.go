package translator

import (
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Thinking in each provider's own fields, from the client's intent and the
// model's capabilities (9router translator/concerns/thinkingUnified.js).

// ThinkingTarget describes the model a request goes to.
type ThinkingTarget struct {
	Format shared.Format // wire format
	Model  string        // without a "(level)" suffix
	// Declared is the thinking format the provider declares ("" = the model's).
	Declared string
	Caps     map[string]any
	Levels   []string // levels the model accepts
	// BudgetPassthrough keeps an explicit token budget on DeepSeek-format
	// models (self-hosted gateways validate it).
	BudgetPassthrough bool
	// Override is the "(level)" suffix of the requested model; it wins over
	// the request's own fields.
	Override string
}

// SplitThinkingSuffix splits "model(high)" / "model(8192)"; ok is false when
// the name has no such suffix.
func SplitThinkingSuffix(model string) (clean, level string, ok bool) {
	m := thinkingSuffix.FindStringSubmatch(model)
	if m == nil {
		return model, "", false
	}
	return strings.TrimSpace(m[1]), strings.ToLower(strings.TrimSpace(m[2])), true
}

// SetThinkingLevel makes a suffix level the client's own request: it replaces
// whatever thinking fields the body (in format f) carries. Unknown levels are
// ignored.
func SetThinkingLevel(f shared.Format, body map[string]any, level string) {
	_, i := parseThinkingSuffix("m(" + level + ")")
	if i == nil {
		return
	}
	stripThinking(body)
	effort := i.level
	switch i.mode {
	case "none", "auto":
		effort = i.mode
	case "budget":
		if f == shared.FormatClaude {
			body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": i.budget}
			return
		}
		if f == shared.FormatGemini {
			break
		}
		if effort = budgetLevel(i.budget); effort == "" {
			effort = "none"
		}
	}
	switch f {
	case shared.FormatClaude:
		if effort == "none" {
			body["thinking"] = map[string]any{"type": "disabled"}
			return
		}
		body["output_config"] = map[string]any{"effort": effort}
	case shared.FormatOpenAIResponses:
		body["reasoning"] = map[string]any{"effort": effort}
	case shared.FormatGemini:
		gc := map[string]any{}
		for k, v := range asMap(body["generationConfig"]) {
			gc[k] = v
		}
		switch {
		case i.mode == "budget":
			gc["thinkingConfig"] = map[string]any{"thinkingBudget": i.budget}
		case effort == "none":
			gc["thinkingConfig"] = map[string]any{"thinkingBudget": 0}
		case effort == "auto":
			gc["thinkingConfig"] = map[string]any{"thinkingBudget": -1}
		default:
			gc["thinkingConfig"] = map[string]any{"thinkingLevel": effort}
		}
		body["generationConfig"] = gc
	default:
		body["reasoning_effort"] = effort
	}
}

var thinkingKeys = []string{"thinking", "reasoning_effort", "reasoning", "thinkingConfig", "enable_thinking", "thinking_budget", "output_config"}

func stripThinking(body map[string]any) {
	for _, k := range thinkingKeys {
		delete(body, k)
	}
	if gc := asMap(body["generationConfig"]); gc["thinkingConfig"] != nil {
		cp := make(map[string]any, len(gc))
		for k, v := range gc {
			if k != "thinkingConfig" {
				cp[k] = v
			}
		}
		body["generationConfig"] = cp
	}
}

// nativeOnly are thinking formats that do not fit an OpenAI-shaped request.
var nativeOnly = map[string]bool{"gemini-level": true, "gemini-budget": true, "claude-budget": true, "claude-adaptive": true, "kiro": true}

func (t ThinkingTarget) format() string {
	if t.Declared != "" {
		return t.Declared
	}
	own, _ := t.Caps["thinkingFormat"].(string)
	switch t.Format {
	case shared.FormatOpenAIResponses:
		return "responses"
	case shared.FormatOpenAI:
		if own == "" || nativeOnly[own] {
			return "openai"
		}
		return own
	case shared.FormatClaude:
		if own == "" {
			return "claude-budget"
		}
		return own
	case shared.FormatGemini:
		if own == "" {
			return "gemini-budget"
		}
		return own
	}
	return own
}

// NormalizeThinking rewrites body's thinking fields for t. client is the
// request as the client sent it. A model that cannot reason gets none.
func NormalizeThinking(t ThinkingTarget, client, body map[string]any) {
	if t.Caps["reasoning"] != true {
		stripThinking(body)
		return
	}
	intent := extractThinking(client)
	if intent != nil && client["thinking"] != nil && !endsWithUserTurn(client) {
		// Thinking cannot start in the middle of an assistant turn.
		if client["reasoning_effort"] == nil && client["output_config"] == nil && client["reasoning"] == nil {
			intent = nil
		}
		delete(body, "thinking")
	}
	_, override := parseThinkingSuffix("m(" + t.Override + ")")
	if intent == nil && override == nil {
		if intent = extractThinking(body); intent == nil {
			return
		}
	}
	display, _ := asMap(body["thinking"])["display"].(string)
	if display == "" && override == nil && intent.mode != "none" {
		if r := asMap(client["reasoning"]); r != nil {
			if s := asString(r["summary"]); s != "" && s != "none" {
				display = "summarized"
			}
		} else if _, ok := client["reasoning_effort"].(string); ok {
			display = "summarized"
		}
	}
	if override != nil {
		intent = override
	}
	reasoning := asMap(body["reasoning"])
	stripThinking(body)
	t.apply(body, *intent, reasoning, display)
}

func endsWithUserTurn(body map[string]any) bool {
	msgs := asSlice(body["messages"])
	if len(msgs) == 0 {
		return true
	}
	role := asMap(msgs[len(msgs)-1])["role"]
	return role == "user" || role == "tool"
}

// levelOf names the intent as an effort level ("auto" allowed).
func levelOf(i thinkingIntent) string {
	switch i.mode {
	case "level":
		return strings.ToLower(i.level)
	case "budget":
		if l := budgetLevel(i.budget); l != "" {
			return l
		}
		return "medium"
	case "auto":
		return "auto"
	}
	return ""
}

// budgetOf is the intent in tokens, -1 for "let the model decide", 0 when unknown.
func (t ThinkingTarget) budgetOf(i thinkingIntent) int {
	b := 0
	switch i.mode {
	case "auto":
		return -1
	case "budget":
		b = i.budget
	case "level":
		l := strings.ToLower(i.level)
		if l == "ultra" {
			l = "max"
		}
		if b = levelBudget[l]; b == 0 {
			return 0
		}
	}
	if r := asMap(t.Caps["thinkingRange"]); r != nil {
		if lo := int(asInt(r["min"])); r["min"] != nil && b < lo {
			b = lo
		}
		if hi := int(asInt(r["max"])); r["max"] != nil && b > hi {
			b = hi
		}
	}
	return b
}

func (t ThinkingTarget) has(level string) bool { return slices.Contains(t.Levels, level) }

// openAILevel keeps max/ultra only where the model lists them.
func (t ThinkingTarget) openAILevel(l string) string {
	switch {
	case (l != "max" && l != "ultra") || t.has(l):
		return l
	case l == "ultra" && t.has("max"):
		return "max"
	}
	return "xhigh"
}

var claudeName = regexp.MustCompile(`(?i)claude`)

func (t ThinkingTarget) apply(body map[string]any, in thinkingIntent, reasoning map[string]any, display string) {
	canDisable := t.Caps["thinkingCanDisable"] != false
	off := in.mode == "none" && canDisable
	if in.mode == "none" && !canDisable {
		in = thinkingIntent{mode: "level", level: "minimal"}
	}
	if t.Caps["thinkingLevels"] != nil && len(t.Levels) > 0 && in.mode != "none" {
		if l := levelOf(in); !t.has(l) {
			to := "high"
			switch l {
			case "minimal":
				to = "low"
			case "xhigh", "max", "ultra":
				to = t.Levels[len(t.Levels)-1]
			}
			in = thinkingIntent{mode: "level", level: to}
		}
	}
	level := levelOf(in)
	typed := func(kind string) map[string]any {
		m := map[string]any{"type": kind}
		if display != "" && kind != "disabled" {
			m["display"] = display
		}
		return m
	}
	switch f := t.format(); f {
	case "responses", "openai-responses":
		r := map[string]any{}
		for k, v := range reasoning {
			r[k] = v
		}
		switch {
		case off && f == "openai-responses":
			return // such upstreams express "none" by leaving the field out
		case off:
			r["effort"] = "none"
		case level == "auto":
			delete(r, "effort") // the API has no "auto"
		default:
			r["effort"] = t.openAILevel(level)
		}
		if f == "openai-responses" && r["summary"] == nil {
			r["summary"] = "auto"
		}
		if len(r) > 0 {
			body["reasoning"] = r
		}
	case "openai":
		if off {
			body["reasoning_effort"] = "none"
		} else if level != "" {
			body["reasoning_effort"] = t.openAILevel(level)
		}
	case "claude-adaptive":
		if off {
			body["thinking"] = typed("disabled")
			return
		}
		if canDisable || (display != "" && level != "minimal" && claudeName.MatchString(t.Model)) {
			body["thinking"] = typed("adaptive")
		}
		switch {
		case level == "auto", level == "xhigh" && !t.has("xhigh"):
			level = "high"
		case level == "minimal":
			level = "low"
		case level == "ultra":
			level = "max"
		}
		body["output_config"] = map[string]any{"effort": level}
	case "claude-budget", "hunyuan":
		if off {
			body["thinking"] = typed("disabled")
			return
		}
		if f == "hunyuan" {
			display = ""
		}
		th := typed("enabled")
		if b := t.budgetOf(in); b != -1 {
			if b <= 0 {
				b = 8192
			}
			th["budget_tokens"] = b
		}
		body["thinking"] = th
	case "gemini-level":
		l := "minimal"
		if !off {
			l = t.geminiLevel(level)
		}
		if len(t.Levels) > 0 && !t.has(l) {
			for _, x := range t.Levels {
				if x != "none" {
					l = x
					break
				}
			}
		}
		floor := map[string]int{"minimal": 4096, "low": 8192, "medium": 16384}[l]
		if floor == 0 {
			floor = 65535
		}
		t.setGemini(body, map[string]any{"thinkingLevel": l, "includeThoughts": l != "minimal"}, floor)
	case "gemini-budget":
		if off {
			t.setGemini(body, map[string]any{"thinkingBudget": 0, "includeThoughts": false}, 0)
			return
		}
		b := t.budgetOf(in)
		if b == 0 {
			b = -1
		}
		floor := 65535
		switch {
		case b == -1:
			floor = 32768
		case b <= 1024:
			floor = 8192
		case b <= 8192:
			floor = 16384
		case b <= 24576:
			floor = 32768
		}
		t.setGemini(body, map[string]any{"thinkingBudget": b, "includeThoughts": true}, floor)
	case "zai":
		if off { // Z.ai ignores thinking.disabled
			body["enable_thinking"] = false
			return
		}
		body["thinking"] = map[string]any{"type": "enabled"}
		if t.Caps["thinkingEffortSupported"] == true {
			switch level {
			case "low", "minimal":
				level = "low"
			case "high", "medium":
				level = "high"
			default:
				level = "max"
			}
			body["reasoning_effort"] = level
		}
	case "qwen":
		body["enable_thinking"] = !off
		if b := t.budgetOf(in); !off && b > 0 {
			body["thinking_budget"] = b
		}
	case "deepseek":
		if off {
			body["thinking"] = map[string]any{"type": "disabled"}
			return
		}
		th := map[string]any{"type": "enabled"}
		if t.BudgetPassthrough && in.mode == "budget" && in.budget > 0 {
			th["budget_tokens"] = in.budget
		}
		body["thinking"] = th
		want := "high"
		switch {
		case (level == "xhigh" || level == "max") && (len(t.Levels) == 0 || t.has("max")):
			want = "max"
		case (level == "low" || level == "minimal") && t.has("low"):
			want = "low"
		}
		body["reasoning_effort"] = want
	case "kimi":
		if off {
			body["thinking"] = map[string]any{"type": "disabled"}
			return
		}
		if e := map[string]string{"auto": "high", "minimal": "low", "low": "low", "medium": "medium", "high": "high",
			"xhigh": "max", "max": "max"}[level]; e != "" {
			body["reasoning_effort"] = e
		}
	case "minimax":
		kind := "adaptive"
		if off {
			kind = "disabled"
		}
		body["thinking"] = map[string]any{"type": kind}
	case "step":
		if !off && level != "" {
			if level == "xhigh" || level == "max" {
				level = "high"
			}
			body["reasoning_effort"] = level
		}
	case "nous":
		if !off {
			if level == "auto" {
				level = "medium"
			}
			body["reasoning"] = map[string]any{"enabled": true, "effort": level}
		}
	case "tokenrouter": // rejects "none" and "auto"
		if !off && level != "auto" && level != "" {
			body["reasoning_effort"] = level
		}
	}
}

func (t ThinkingTarget) geminiLevel(l string) string {
	switch l {
	case "auto":
		l = "high"
	case "ultra":
		l = "max"
	}
	if t.has(l) {
		return l
	}
	switch l {
	case "max", "xhigh":
		if t.has("xhigh") {
			return "xhigh"
		}
		return "high"
	case "minimal", "low", "medium", "high":
		return l
	}
	return "high"
}

// setGemini writes thinkingConfig and leaves room for the answer: thoughts
// count against maxOutputTokens.
func (t ThinkingTarget) setGemini(body, tc map[string]any, floor int) {
	gc := map[string]any{}
	for k, v := range asMap(body["generationConfig"]) {
		gc[k] = v
	}
	gc["thinkingConfig"] = tc
	if hi := int(asInt(t.Caps["maxOutput"])); hi > 0 {
		floor = int(math.Min(float64(floor), float64(hi)))
	}
	if floor > 0 && int(asInt(gc["maxOutputTokens"])) < floor {
		gc["maxOutputTokens"] = floor
	}
	body["generationConfig"] = gc
}
