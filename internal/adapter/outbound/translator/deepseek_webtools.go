// Port of 9router open-sse/translator/deepseekWebTools.js and
// deepseekWebToolBinding.js — DeepSeek-specific tool-call prompt serialization,
// markup/DSML parsing, nonce binding and schema validation.
package translator

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

// ── Stricter, compact tool-use prompt ───────────────────────────────────────

// SerializeDeepSeekToolPrompt mirrors serializeDeepSeekToolPrompt.
func SerializeDeepSeekToolPrompt(tools []any, nonce string) string {
	if len(tools) == 0 || nonce == "" {
		return ""
	}
	var lines []string
	for _, t := range tools {
		tm := toWebRecord(t)
		fn := toWebRecord(tm["function"])
		if fn == nil {
			continue
		}
		name, _ := fn["name"].(string)
		if name == "" {
			continue
		}
		desc := ""
		if d, ok := fn["description"].(string); ok && d != "" {
			desc = d
		}
		params := ""
		rawParams, hasParams := fn["parameters"]
		schema := toWebRecord(rawParams)
		if schema != nil {
			props := toWebRecord(schema["properties"])
			required := []string{}
			if reqArr, ok := schema["required"].([]any); ok {
				for _, v := range reqArr {
					if s, ok := v.(string); ok {
						required = append(required, s)
					}
				}
			}
			nonceBound := make(map[string]any, len(schema)+1)
			for k, v := range schema {
				nonceBound[k] = v
			}
			newProps := make(map[string]any)
			for k, v := range props {
				newProps[k] = v
			}
			newProps["_nonce"] = map[string]any{"type": "string", "const": nonce}
			nonceBound["properties"] = newProps
			seen := map[string]bool{}
			reqOut := make([]any, 0, len(required)+1)
			for _, r := range required {
				if !seen[r] {
					seen[r] = true
					reqOut = append(reqOut, r)
				}
			}
			if !seen["_nonce"] {
				reqOut = append(reqOut, "_nonce")
			}
			nonceBound["required"] = reqOut
			if jsTruthyWeb(nonceBound) {
				params = jsJSON(nonceBound)
			}
		} else if hasParams && jsTruthyWeb(rawParams) {
			params = jsJSON(rawParams)
		}
		line := "- " + name
		if desc != "" {
			line += ": " + desc
		}
		if params != "" {
			line += "\n  parameters: " + params
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	out := []string{
		"You can call tools. To call a tool, output ONLY this exact block (no markdown fence):",
		`<tool>{"name": "<tool_name>", "arguments": { ... }, "_nonce": "` + nonce + `"}</tool>`,
		"Rules:",
		"- Use exactly <tool>...</tool>. Do NOT use <tool:name>, <tool_call>, <name>, <parameter>, id=/name= attributes, <｜｜DSML｜｜> markers, or code fences.",
		`- Include the secret binding "_nonce": "` + nonce + `" exactly as shown.`,
		`- "name" must be one of the tools below; "arguments" must be a JSON object.`,
		"- When a tool is needed, emit the <tool> block instead of only describing the plan.",
		"- Emit one <tool> block per call; you may put several blocks back to back.",
		"- If your runtime forces DSML instead, every DSML invoke MUST include this exact binding:",
		`<｜｜DSML｜｜ parameter name="_nonce" string="true">` + nonce + `</｜｜DSML｜｜ parameter>`,
		"  A DSML invoke without that binding is invalid and will be rejected.",
		"- If no tool is needed, just answer normally without any <tool> block.",
		"",
		"Available tools:",
	}
	out = append(out, lines...)
	return strings.Join(out, "\n")
}

// ── Tool-aware conversation prompt ───────────────────────────────────────────

func dsExtractText(content any) string {
	if list, ok := content.([]any); ok {
		var parts []string
		for _, item := range list {
			m := toWebRecord(item)
			if m == nil || m["type"] != "text" {
				continue
			}
			v := m["text"]
			if v == nil {
				parts = append(parts, "")
			} else if s, ok := v.(string); ok {
				parts = append(parts, s)
			} else {
				parts = append(parts, jsAnyString(v))
			}
		}
		return strings.Join(parts, "\n")
	}
	if content == nil {
		return ""
	}
	if s, ok := content.(string); ok {
		return s
	}
	return jsAnyString(content)
}

// BuildToolConversationPrompt mirrors buildToolConversationPrompt.
func BuildToolConversationPrompt(messages []any, toolSystemPrompt string) string {
	var systemParts []string
	if toolSystemPrompt != "" {
		systemParts = append(systemParts, toolSystemPrompt)
	}
	var lines []string
	callNameByID := map[string]string{}
	sawToolActivity := false
	for _, raw := range messages {
		m := toWebRecord(raw)
		if m == nil {
			continue
		}
		role, _ := m["role"].(string)
		switch role {
		case "system":
			t := strings.TrimSpace(dsExtractText(m["content"]))
			if t != "" {
				systemParts = append(systemParts, t)
			}
		case "user":
			t := strings.TrimSpace(dsExtractText(m["content"]))
			if t != "" {
				lines = append(lines, "User: "+t)
			}
		case "assistant":
			t := strings.TrimSpace(dsExtractText(m["content"]))
			calls := arrWeb(m["tool_calls"])
			var parts []string
			if t != "" {
				parts = append(parts, t)
			}
			for _, c := range calls {
				cm := toWebRecord(c)
				fn := toWebRecord(cm["function"])
				name := ""
				if fn != nil {
					if s, ok := fn["name"].(string); ok {
						name = s
					}
				}
				var rawArgs any
				if fn != nil {
					rawArgs = fn["arguments"]
				}
				args := ""
				if s, ok := rawArgs.(string); ok && s != "" {
					args = s
				} else {
					if rawArgs == nil {
						args = "{}"
					} else {
						args = jsJSON(rawArgs)
					}
				}
				if id, ok := cm["id"].(string); ok && id != "" {
					callNameByID[id] = name
				}
				parts = append(parts, `<tool>{"name": `+jsJSON(name)+`, "arguments": `+args+`}</tool>`)
				sawToolActivity = true
			}
			if len(parts) > 0 {
				lines = append(lines, "Assistant: "+strings.Join(parts, "\n"))
			}
		case "tool":
			t := strings.TrimSpace(dsExtractText(m["content"]))
			name := ""
			if id, ok := m["tool_call_id"].(string); ok && id != "" {
				name = callNameByID[id]
			}
			if name == "" {
				if s, ok := m["name"].(string); ok {
					name = s
				}
			}
			if name == "" {
				name = "tool"
			}
			body := t
			if body == "" {
				body = "(no output)"
			}
			lines = append(lines, "Tool result ("+name+"): "+body)
			sawToolActivity = true
		}
	}
	var parts []string
	if len(systemParts) > 0 {
		parts = append(parts, strings.Join(systemParts, "\n\n"))
	}
	if len(lines) > 0 {
		parts = append(parts, strings.Join(lines, "\n\n"))
	}
	if sawToolActivity {
		parts = append(parts, "Continue the task using the tool results above. Do NOT repeat tool calls that already "+
			"succeeded; perform the next step or give the final answer.")
	}
	return reWebImageMarkdown.ReplaceAllString(strings.Join(parts, "\n\n"), "")
}

func arrWeb(v any) []any {
	a, _ := v.([]any)
	return a
}

// ── Tag tokenizer ────────────────────────────────────────────────────────────

var reDSTagToken = regexp.MustCompile(`<(\/?)(?:tool_call|tool)(:[A-Za-z0-9_.+-]+)?((?:\s[^>]*)?)\/?>`)

type dsToolTag struct {
	Start, End int
	Closing    bool
	Suffix     string
	Attrs      string
}

type dsToolBlock struct {
	Open, Close            dsToolTag
	InnerStart, InnerEnd   int
}

func tokenizeToolTags(text string) []dsToolTag {
	var tokens []dsToolTag
	locs := reDSTagToken.FindAllStringSubmatchIndex(text, -1)
	for _, loc := range locs {
		tok := dsToolTag{Start: loc[0], End: loc[1]}
		if loc[2] >= 0 && text[loc[2]:loc[3]] == "/" {
			tok.Closing = true
		}
		if loc[4] >= 0 {
			tok.Suffix = strings.TrimPrefix(text[loc[4]:loc[5]], ":")
		}
		if loc[6] >= 0 {
			tok.Attrs = text[loc[6]:loc[7]]
		}
		tokens = append(tokens, tok)
	}
	return tokens
}

func pairToolBlocks(tokens []dsToolTag, textLen int) []dsToolBlock {
	var blocks []dsToolBlock
	var stack []dsToolTag
	for _, tok := range tokens {
		if !tok.Closing {
			stack = append(stack, tok)
			continue
		}
		if len(stack) == 0 {
			continue
		}
		open := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		blocks = append(blocks, dsToolBlock{Open: open, Close: tok, InnerStart: open.End, InnerEnd: tok.Start})
	}
	for _, open := range stack {
		synthetic := dsToolTag{Start: textLen, End: textLen, Closing: true}
		blocks = append(blocks, dsToolBlock{Open: open, Close: synthetic, InnerStart: open.End, InnerEnd: textLen})
	}
	return blocks
}

// ── Attribute / XML-child helpers ────────────────────────────────────────────

// getDSAttr mirrors getAttr; ok=false stands for JS null.
func getDSAttr(attrs, name string) (string, bool) {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*=\s*("|')`)
	loc := re.FindStringSubmatchIndex(attrs)
	if loc == nil {
		return "", false
	}
	quote := attrs[loc[2]:loc[3]]
	j := loc[1]
	var out strings.Builder
	for j < len(attrs) {
		ch := attrs[j]
		if ch == '\\' {
			if j+1 < len(attrs) {
				out.WriteByte(attrs[j+1])
			}
			j += 2
			continue
		}
		if ch == quote[0] {
			break
		}
		out.WriteByte(ch)
		j++
	}
	return out.String(), true
}

func getXmlChild(inner, tag string) (string, bool) {
	re := regexp.MustCompile(`(?is)<` + tag + `\b[^>]*>(.*?)</` + tag + `>`)
	m := re.FindStringSubmatch(inner)
	if m == nil {
		return "", false
	}
	return strings.TrimSpace(m[1]), true
}

var (
	reDSParamOpen = regexp.MustCompile(`(?i)<parameter\b`)
	reDSParamClose = regexp.MustCompile(`(?i)</parameter>`)
)

// buildArgsFromParameters mirrors buildArgsFromParameters / PARAM_TAG_RE
// (manual scan because the JS regex uses a tempered negative lookahead).
func buildArgsFromParameters(inner string) map[string]any {
	out := map[string]any{}
	found := false
	pos := 0
	for pos < len(inner) {
		openLoc := reDSParamOpen.FindStringIndex(inner[pos:])
		if openLoc == nil {
			break
		}
		openStart := pos + openLoc[0]
		afterName := pos + openLoc[1]
		gt := strings.IndexByte(inner[afterName:], '>')
		if gt < 0 {
			break
		}
		gtAbs := afterName + gt
		attrs := inner[afterName:gtAbs]
		if strings.HasSuffix(attrs, "/") {
			attrs = strings.TrimSuffix(attrs, "/")
		}
		bodyStart := gtAbs + 1

		rest := inner[bodyStart:]
		openIdx := reDSParamOpen.FindStringIndex(rest)
		closeLoc := reDSParamClose.FindStringIndex(rest)
		hasClose := closeLoc != nil
		hasOpen := openIdx != nil
		body := ""
		matchEnd := bodyStart
		if hasOpen && (!hasClose || openIdx[0] < closeLoc[0]) {
			// another <parameter ...> before any close: optional body cannot match
			matchEnd = bodyStart
		} else if hasClose {
			body = inner[bodyStart : bodyStart+closeLoc[0]]
			matchEnd = bodyStart + closeLoc[1]
		} else {
			matchEnd = bodyStart
		}
		name, ok := getDSAttr(attrs, "name")
		if ok && name != "" {
			value, hasContent := getDSAttr(attrs, "content")
			if !hasContent {
				value = strings.TrimSpace(body)
			}
			out[name] = value
			found = true
		}
		if matchEnd <= openStart {
			pos = openStart + 1
		} else {
			pos = matchEnd
		}
	}
	if !found {
		return nil
	}
	return out
}

// ── Single-block extraction ──────────────────────────────────────────────────

func dsAsString(v any) string {
	if s, ok := v.(string); ok && len(s) > 0 {
		return s
	}
	return ""
}

func buildSchemaParamMap(requestedTools []any) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, raw := range requestedTools {
		t := toWebRecord(raw)
		fn := toWebRecord(t["function"])
		if fn == nil {
			continue
		}
		name, _ := fn["name"].(string)
		if name == "" {
			continue
		}
		params := toWebRecord(fn["parameters"])
		props := toWebRecord(params["properties"])
		keys := map[string]bool{}
		if props != nil {
			for k := range props {
				keys[k] = true
			}
		}
		out[name] = keys
	}
	return out
}

func salvageLeadingJsonObject(text string) string {
	start := strings.IndexByte(text, '{')
	if start == -1 {
		return ""
	}
	depth := 0
	quote := byte(0)
	escaped := false
	for i := start; i < len(text); i++ {
		ch := text[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if ch == '\\' {
				escaped = true
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '{' {
			depth++
			continue
		}
		if ch == '}' {
			depth--
			if depth == 0 {
				return text[start : i+1]
			}
		}
	}
	return ""
}

type dsExtractedCall struct {
	Name      string
	Arguments string
}

func extractCall(tagName, innerRaw string, requested []WebToolName, schemaMap map[string]map[string]bool) *dsExtractedCall {
	inner := strings.TrimSpace(innerRaw)

	nameChild, nameChildOK := getXmlChild(inner, "name")
	nameChildTruthy := nameChildOK && nameChild != ""
	argsChild, argsOK := getXmlChild(inner, "arguments")
	if !argsOK {
		argsChild, argsOK = getXmlChild(inner, "parameters")
	}
	argsChildTruthy := argsOK && argsChild != ""
	var paramObj map[string]any
	if !argsChildTruthy {
		paramObj = buildArgsFromParameters(inner)
	}
	hasXmlChildren := nameChildTruthy || argsChildTruthy || paramObj != nil

	var parsed map[string]any
	if !hasXmlChildren {
		parsed = ParseLooseJsonObject(inner)
		if parsed == nil {
			if salvaged := salvageLeadingJsonObject(inner); salvaged != "" {
				parsed = ParseLooseJsonObject(salvaged)
			}
		}
	}
	jsonName := ""
	if parsed != nil {
		jsonName = dsAsString(parsed["name"])
		if jsonName == "" {
			jsonName = dsAsString(parsed["type"])
		}
	}

	childResolved := ""
	if nameChildTruthy {
		childResolved = ResolveRequestedToolName(nameChild, requested)
	}
	jsonResolved := ""
	if jsonName != "" {
		jsonResolved = ResolveRequestedToolName(jsonName, requested)
	}
	tagResolved := ""
	if tagName != "" {
		tagResolved = ResolveRequestedToolName(tagName, requested)
	}

	name := ""
	nameFromTag := false
	pick := func(val string, fromTag bool) {
		if name == "" && val != "" {
			name = val
			nameFromTag = fromTag
		}
	}
	pick(childResolved, false)
	pick(jsonResolved, false)
	pick(tagResolved, true)
	pick(nameChild, false)
	pick(jsonName, false)
	pick(tagName, true)

	if name == "" && tagName == "" && parsed != nil {
		command := dsAsString(parsed["command"])
		if command != "" {
			if resolved := ResolveRequestedToolName(command, requested); resolved != "" {
				name = resolved
				nameFromTag = false
			}
		}
	}

	if name == "" && paramObj != nil && len(schemaMap) > 0 {
		extractedKeys := make([]string, 0, len(paramObj))
		for k := range paramObj {
			extractedKeys = append(extractedKeys, k)
		}
		if len(extractedKeys) > 0 {
			var candidates []string
			for toolName, schemaKeys := range schemaMap {
				if len(schemaKeys) == 0 {
					continue
				}
				all := true
				for _, k := range extractedKeys {
					if !schemaKeys[k] {
						all = false
						break
					}
				}
				if all {
					candidates = append(candidates, toolName)
				}
			}
			if len(candidates) == 1 {
				name = candidates[0]
				nameFromTag = false
			}
		}
	}
	if name == "" {
		return nil
	}

	var argsValue any = map[string]any{}
	present := false
	if argsChildTruthy {
		if parsedArgs := ParseLooseJsonObject(argsChild); parsedArgs != nil {
			argsValue = parsedArgs
		} else {
			argsValue = argsChild
		}
		present = true
	} else if paramObj != nil {
		argsValue = paramObj
		present = true
	} else if parsed != nil {
		if v, ok := parsed["arguments"]; ok {
			argsValue = v
			present = true
		} else if v, ok := parsed["params"]; ok {
			argsValue = v
			present = true
		} else if nameFromTag {
			argsValue = parsed
			present = true
		} else {
			rest := map[string]any{}
			for k, v := range parsed {
				switch k {
				case "name", "type", "id", "command", "arguments", "params":
					continue
				}
				rest[k] = v
			}
			argsValue = rest
			present = true
		}
	} else {
		present = true
	}
	return &dsExtractedCall{Name: name, Arguments: toArgumentsStringPresent(argsValue, present)}
}

// ── DeepSeek native DSML dialect ─────────────────────────────────────────────

const dsMark = `[｜|]{2}DSML[｜|]{2}`

var (
	reDSMLHasTags      = regexp.MustCompile(`(?i)</?` + dsMark + `\s*(?:calls|invoke|parameter)\b`)
	reDSMLAnyTag       = regexp.MustCompile(`(?i)</?` + dsMark + `\s*(?:calls|invoke|parameter)\b[^>]*>|<` + dsMark + `\s*/\s*(?:calls|invoke|parameter)\s*>`)
	reDSMLKindInvoke   = regexp.MustCompile(`(?i)(?:</?` + dsMark + `\s*invoke\b([^>]*)>|<` + dsMark + `\s*/\s*invoke\s*>)`)
	reDSMLKindParam    = regexp.MustCompile(`(?i)(?:</?` + dsMark + `\s*parameter\b([^>]*)>|<` + dsMark + `\s*/\s*parameter\s*>)`)
	reDSMLCallsBlock   = regexp.MustCompile(`(?i)<` + dsMark + `\s*calls\s*>([\s\S]*?)(?:</` + dsMark + `\s*calls\s*>|<` + dsMark + `\s*/\s*calls\s*>)`)
	reDSMLCallsClose   = regexp.MustCompile(`(?i)(?:</` + dsMark + `\s*calls\s*>|<` + dsMark + `\s*/\s*calls\s*>)\s*$`)
)

type dsDsmTag struct {
	Start, End int
	Attrs      string
}

func hasDsmlTags(text string) bool { return reDSMLHasTags.MatchString(text) }

func collectDsmlTags(source, kind string, base int) []dsDsmTag {
	var re *regexp.Regexp
	switch kind {
	case "invoke":
		re = reDSMLKindInvoke
	case "calls":
		re = regexp.MustCompile(`(?i)(?:</?` + dsMark + `\s*calls\b([^>]*)>|<` + dsMark + `\s*/\s*calls\s*>)`)
	default:
		re = reDSMLKindParam
	}
	var out []dsDsmTag
	for _, loc := range re.FindAllStringSubmatchIndex(source, -1) {
		attrs := ""
		if loc[2] >= 0 {
			attrs = source[loc[2]:loc[3]]
		}
		out = append(out, dsDsmTag{Start: base + loc[0], End: base + loc[1], Attrs: attrs})
	}
	return out
}

type dsDsmCall struct {
	Start, End int
	Name       string
	Args       map[string]string
}

func buildDsmlCall(open dsDsmTag, closeTag *dsDsmTag, text string, textEnd int, requested []WebToolName) *dsDsmCall {
	rawName, ok := getDSAttr(open.Attrs, "name")
	if !ok || rawName == "" {
		return nil
	}
	innerEnd := textEnd
	if closeTag != nil {
		innerEnd = closeTag.Start
	}
	inner := text[open.End:innerEnd]
	ptags := collectDsmlTags(inner, "parameter", open.End)
	args := map[string]string{}
	consumedEnd := open.End
	for k := 0; k < len(ptags); k++ {
		pOpen := ptags[k]
		pName, ok := getDSAttr(pOpen.Attrs, "name")
		if !ok || pName == "" {
			continue
		}
		var pClose *dsDsmTag
		if k+1 < len(ptags) {
			pClose = &ptags[k+1]
		}
		bodyEnd := innerEnd
		if pClose != nil {
			bodyEnd = pClose.Start
		}
		rawBody := strings.TrimSpace(text[pOpen.End:bodyEnd])
		if rawBody != "" {
			args[pName] = rawBody
		} else {
			content, _ := getDSAttr(pOpen.Attrs, "content")
			args[pName] = content
		}
		if pClose != nil {
			consumedEnd = pClose.End
		} else {
			consumedEnd = innerEnd
		}
	}
	hasValue := false
	for _, v := range args {
		if v != "" {
			hasValue = true
			break
		}
	}
	if !hasValue {
		return nil
	}
	name := ResolveRequestedToolName(rawName, requested)
	if name == "" {
		name = rawName
	}
	end := consumedEnd
	if closeTag != nil {
		end = closeTag.End
	}
	return &dsDsmCall{Start: open.Start, End: end, Name: name, Args: args}
}

func parseDsmlBlocks(text string, requested []WebToolName) ([]dsDsmCall, []WebRange) {
	var out []dsDsmCall
	var strip []WebRange
	var envelopeRanges []WebRange
	for _, cm := range reDSMLCallsBlock.FindAllStringSubmatchIndex(text, -1) {
		matchStart, matchEnd := cm[0], cm[1]
		bodyStart, bodyEnd := cm[2], cm[3]
		body := text[bodyStart:bodyEnd]
		matched := text[matchStart:matchEnd]
		envelopeRanges = append(envelopeRanges, WebRange{Start: matchStart, End: matchEnd})
		bodyBase := matchStart + strings.Index(matched, body)
		closeM := reDSMLCallsClose.FindStringIndex(matched)
		closeStartRel := len(matched)
		if closeM != nil {
			closeStartRel = closeM[0]
		}
		strip = append(strip, WebRange{Start: matchStart, End: bodyBase})
		strip = append(strip, WebRange{Start: matchStart + closeStartRel, End: matchEnd})
		tags := collectDsmlTags(body, "invoke", bodyBase)
		for i := 0; i < len(tags); i++ {
			name, ok := getDSAttr(tags[i].Attrs, "name")
			if !ok || name == "" {
				continue
			}
			var next *dsDsmTag
			if i+1 < len(tags) {
				next = &tags[i+1]
			}
			if call := buildDsmlCall(tags[i], next, text, bodyBase+len(body), requested); call != nil {
				out = append(out, *call)
			}
			if i+1 < len(tags) {
				i++
			}
		}
	}
	rootTags := collectDsmlTags(text, "invoke", 0)
	filtered := rootTags[:0]
	for _, t := range rootTags {
		inside := false
		for _, r := range envelopeRanges {
			if t.Start >= r.Start && t.End <= r.End {
				inside = true
				break
			}
		}
		if !inside {
			filtered = append(filtered, t)
		}
	}
	for i := 0; i < len(filtered); i++ {
		name, ok := getDSAttr(filtered[i].Attrs, "name")
		if !ok || name == "" {
			continue
		}
		var next *dsDsmTag
		if i+1 < len(filtered) {
			next = &filtered[i+1]
		}
		if call := buildDsmlCall(filtered[i], next, text, len(text), requested); call != nil {
			out = append(out, *call)
		}
		if i+1 < len(filtered) {
			i++
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out, strip
}

// ── DSML invoke-markup normalization ────────────────────────────────────────

var (
	reDSMLInvokeOpenRe  = regexp.MustCompile(`(?i)<[｜|]{1,2}DSML[｜|]{1,2}\s+(calls|invoke|parameter)([^>]*)>`)
	reDSMLInvokeCloseRe = regexp.MustCompile(`(?i)</[｜|]{1,2}DSML[｜|]{1,2}\s+(calls|invoke|parameter)\s*>`)
)

func normalizeDsmlInvokeMarkup(text string) string {
	if !strings.Contains(text, "DSML") {
		return text
	}
	withOpens := reDSMLInvokeOpenRe.ReplaceAllStringFunc(text, func(full string) string {
		m := reDSMLInvokeOpenRe.FindStringSubmatch(full)
		if len(m) < 3 {
			return full
		}
		tag := strings.ToLower(m[1])
		if tag == "calls" {
			return ""
		}
		name, ok := getDSAttr(m[2], "name")
		nameAttr := ""
		if ok {
			nameAttr = ` name="` + name + `"`
		}
		if tag == "invoke" {
			return `<tool` + nameAttr + `>`
		}
		return `<parameter` + nameAttr + `>`
	})
	return reDSMLInvokeCloseRe.ReplaceAllStringFunc(withOpens, func(full string) string {
		m := reDSMLInvokeCloseRe.FindStringSubmatch(full)
		if len(m) < 2 {
			return full
		}
		tag := strings.ToLower(m[1])
		if tag == "calls" {
			return ""
		}
		if tag == "invoke" {
			return "</tool>"
		}
		return "</parameter>"
	})
}

var (
	reDSMarkupPresence1 = regexp.MustCompile(`(?i)[｜|]{1,2}DSML[｜|]{1,2}`)
	reDSParamAny        = regexp.MustCompile(`(?i)<parameter\b`)
	reDSCloseAny        = regexp.MustCompile(`(?i)</(?:parameter|invoke|arguments|calls|tool_calls|function_calls)>`)
	reDSDisclaimer      = regexp.MustCompile(`(?i)\s*This response is AI-generated, for reference only\.\s*$`)
	reDSCallsTags       = regexp.MustCompile(`(?i)</?(?:[｜|]{1,2})DSML(?:[｜|]{1,2})\s*(?:calls|tool_calls|function_calls)>`)
	reDSInvokeRename    = regexp.MustCompile(`(?i)<(/?)` + `(?:(?:[｜|]{1,2})DSML(?:[｜|]{1,2})\s*)?invoke\b`)
	reDSParamRename     = regexp.MustCompile(`(?i)<(/?)` + `(?:(?:[｜|]{1,2})DSML(?:[｜|]{1,2})\s*)?parameter\b`)
	reDSCloseAfterJSON  = regexp.MustCompile(`(?i)(}\s*)</(?:parameter|invoke|calls|tool_calls|function_calls)>`)
	reDSBareParamRun    = regexp.MustCompile(`(?i)((?:<parameter\b[\s\S]*?</parameter>\s*)+)`)
	reDSToolAny         = regexp.MustCompile(`(?i)<tool\b`)
)

func normalizeDeepSeekMarkup(text string) string {
	text = normalizeDsmlInvokeMarkup(text)
	if reDSMarkupPresence1.MatchString(text) || reDSParamAny.MatchString(text) ||
		reDSCloseAny.MatchString(text) || strings.Contains(text, "This response is AI-generated, for reference only.") {
		text = reDSDisclaimer.ReplaceAllString(text, "")
		text = reDSCallsTags.ReplaceAllString(text, "")
		text = reDSInvokeRename.ReplaceAllString(text, `<${1}tool`)
		text = reDSParamRename.ReplaceAllString(text, `<${1}parameter`)
		text = reDSCloseAfterJSON.ReplaceAllString(text, `${1}`)
		if reDSParamAny.MatchString(text) && !reDSToolAny.MatchString(text) {
			text = reDSBareParamRun.ReplaceAllString(text, `<tool>${1}</tool>`)
		}
	}
	return text
}

// ── Native DeepSeek tool token dialects ─────────────────────────────────────

var (
	reDSMLInvokeNative = regexp.MustCompile(`(?i)<(?:(?:\|DSML\|)|(?:｜｜DSML｜｜))invoke\b([^>]*)>([\s\S]*?)<\/(?:(?:\|DSML\|)|(?:｜｜DSML｜｜))invoke\s*>`)
	reDSMLParamNative  = regexp.MustCompile(`(?i)<(?:(?:\|DSML\|)|(?:｜｜DSML｜｜))parameter\b([^>]*)>([\s\S]*?)(?:<\/(?:(?:\|DSML\|)|(?:｜｜DSML｜｜))parameter\s*>|<(?:(?:\|DSML\|)|(?:｜｜DSML｜｜))parameter\s*>)`)
	reDSMLToken        = regexp.MustCompile(`(?is)<(?:(?:\|DSML\|)|(?:｜｜DSML｜｜))(?:calls|call|invoke|parameter)\b[^>]*>[\s\S]*?<\/(?:(?:\|DSML\|)|(?:｜｜DSML｜｜))(?:calls|call|invoke|parameter)\s*>`)
	reDSNativeRecog    = regexp.MustCompile(`<(?:(?:\|tool_call_)|(?:｜tool▁call▁))`)
	reDSNativeToolCall = regexp.MustCompile(`(?:<\|tool_call_begin\|>|<｜tool▁call▁begin｜>)[\s\n]*([^<\s]+)[\s\n]*(?:<\|tool_call_argument_begin\|>|<｜tool▁call▁argument▁begin｜>)([\s\S]*?)(?:<\|tool_call_argument_end\|>|<｜tool▁call▁argument▁end｜>)[\s\n]*(?:<\|tool_call_end\|>|<｜tool▁call▁end｜>)`)
	reDSMLWrapper      = regexp.MustCompile(`(?i)<(?:(?:\|DSML\|)|(?:｜｜DSML｜｜))calls\s*>[\s\S]*?<\/(?:(?:\|DSML\|)|(?:｜｜DSML｜｜))calls\s*>`)
)

func parseJsonOrNil(raw string) (any, bool) {
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, false
	}
	return v, true
}

func normalizeDeepSeekNativeArguments(args map[string]any, name string, tools []any) map[string]any {
	var tool map[string]any
	for _, raw := range tools {
		tm := toWebRecord(raw)
		if tm == nil {
			continue
		}
		fn := toWebRecord(tm["function"])
		if fn != nil && fn["name"] == name {
			tool = tm
			break
		}
	}
	if tool == nil {
		return args
	}
	fn := toWebRecord(tool["function"])
	params := toWebRecord(fn["parameters"])
	properties := toWebRecord(params["properties"])
	if properties == nil {
		return args
	}
	for key, value := range args {
		prop := toWebRecord(properties[key])
		if prop == nil {
			continue
		}
		if prop["type"] == "string" {
			if _, isStr := value.(string); !isStr {
				args[key] = jsJSON(value)
			}
		}
	}
	return args
}

func collectNativeToolCallTokens(text, idSeed string, requested []WebToolName, requestedTools []any, calls *[]map[string]any, ranges *[]WebRange) {
	for _, loc := range reDSNativeToolCall.FindAllStringSubmatchIndex(text, -1) {
		name := text[loc[2]:loc[3]]
		resolved := ResolveRequestedToolName(name, requested)
		body := strings.TrimSpace(text[loc[4]:loc[5]])
		parsed, ok := parseJsonOrNil(body)
		parsedMap, isObj := parsed.(map[string]any)
		if resolved == "" || !ok || !isObj {
			continue
		}
		normalized := normalizeDeepSeekNativeArguments(parsedMap, resolved, requestedTools)
		*calls = append(*calls, webToolCall(fmt.Sprintf("%s_%d", idSeed, len(*calls)), resolved, jsJSON(normalized)))
		*ranges = append(*ranges, WebRange{Start: loc[0], End: loc[1]})
	}
}

func collectDsmlInvokeParameters(body string) (map[string]any, bool) {
	args := map[string]any{}
	found := false
	for _, m := range reDSMLParamNative.FindAllStringSubmatchIndex(body, -1) {
		attrs := ""
		if m[2] >= 0 {
			attrs = body[m[2]:m[3]]
		}
		name, ok := getDSAttr(attrs, "name")
		if !ok || name == "" {
			continue
		}
		raw := strings.TrimSpace(body[m[4]:m[5]])
		if parsed, ok := parseJsonOrNil(raw); ok && parsed != nil {
			args[name] = parsed
		} else {
			args[name] = raw
		}
		found = true
	}
	return args, found
}

func collectDsmlInvokeCalls(text, idSeed string, requested []WebToolName, requestedTools []any, calls *[]map[string]any, ranges *[]WebRange) {
	for _, m := range reDSMLInvokeNative.FindAllStringSubmatchIndex(text, -1) {
		attrs := ""
		if m[2] >= 0 {
			attrs = text[m[2]:m[3]]
		}
		body := text[m[4]:m[5]]
		name, ok := getDSAttr(attrs, "name")
		resolved := ""
		if ok && name != "" {
			resolved = ResolveRequestedToolName(name, requested)
		}
		if resolved == "" {
			continue
		}
		args, found := collectDsmlInvokeParameters(body)
		if !found && strings.TrimSpace(body) != "" {
			continue
		}
		normalized := normalizeDeepSeekNativeArguments(args, resolved, requestedTools)
		*calls = append(*calls, webToolCall(fmt.Sprintf("%s_%d", idSeed, len(*calls)), resolved, jsJSON(normalized)))
		*ranges = append(*ranges, WebRange{Start: m[0], End: m[1]})
	}
}

func extendRangesForDsmlWrapper(text string, ranges *[]WebRange) {
	for _, loc := range reDSMLWrapper.FindAllStringIndex(text, -1) {
		start, end := loc[0], loc[1]
		inside := false
		for _, r := range *ranges {
			if r.Start >= start && r.End <= end {
				inside = true
				break
			}
		}
		if inside {
			*ranges = append(*ranges, WebRange{Start: start, End: end})
		}
	}
}

type dsParsedResult struct {
	content    string
	toolCalls  []map[string]any
	recognized bool
}

func parseNativeDeepSeekCalls(text, idSeed string, requestedTools []any) dsParsedResult {
	requested := GetRequestedToolNames(requestedTools)
	var calls []map[string]any
	var ranges []WebRange
	collectNativeToolCallTokens(text, idSeed, requested, requestedTools, &calls, &ranges)
	collectDsmlInvokeCalls(text, idSeed, requested, requestedTools, &calls, &ranges)
	if len(calls) > 0 {
		extendRangesForDsmlWrapper(text, &ranges)
	}
	recognized := reDSMLToken.MatchString(text) || reDSNativeRecog.MatchString(text)
	if len(calls) == 0 {
		return dsParsedResult{content: text, toolCalls: nil, recognized: recognized}
	}
	return dsParsedResult{content: StripRanges(text, ranges), toolCalls: calls, recognized: recognized}
}

// ── Public parser ────────────────────────────────────────────────────────────

var reDSTrailingDisclaimer = regexp.MustCompile(`(?i)\s*This response is AI-generated, for reference only\.\s*$`)

// ParseDeepSeekToolCalls mirrors parseDeepSeekToolCalls. toolCalls is nil when
// none were parsed.
func ParseDeepSeekToolCalls(text, idSeed string, requestedTools []any, nonce string) (string, []map[string]any) {
	if text == "" {
		return text, nil
	}
	text = reDSTrailingDisclaimer.ReplaceAllString(text, "")
	requested := GetRequestedToolNames(requestedTools)

	var dsmlCalls []dsDsmCall
	var dsmlStrip []WebRange
	hasDSML := false
	if hasDsmlTags(text) {
		calls, strip := parseDsmlBlocks(text, requested)
		if len(calls) > 0 {
			dsmlCalls = calls
			dsmlStrip = strip
			hasDSML = true
		}
	}
	if !hasDSML {
		hasTagBlock := reWebToolBlockHint.MatchString(text)
		claims := func(r dsParsedResult) bool { return len(r.toolCalls) > 0 || !hasTagBlock }

		forkDsml := parseFullWidthDsmlCalls(text, idSeed, requestedTools, nonce)
		if forkDsml.recognized && claims(forkDsml) {
			return FinalizeParsedToolCalls(text, forkDsml.content, forkDsml.toolCalls, requestedTools, nonce)
		}
		native := parseNativeDeepSeekCalls(text, idSeed, requestedTools)
		if native.recognized && claims(native) {
			return FinalizeParsedToolCalls(text, native.content, native.toolCalls, requestedTools, nonce)
		}
		text = normalizeDeepSeekMarkup(text)
	}

	tokens := tokenizeToolTags(text)
	if len(tokens) == 0 && !hasDSML {
		content, calls := ParseToolCallsFromText(text, idSeed, requestedTools, nonce)
		return FinalizeParsedToolCalls(text, content, calls, requestedTools, nonce)
	}

	schemaMap := buildSchemaParamMap(requestedTools)
	blocks := pairToolBlocks(tokens, len(text))

	isLeaf := func(i int) bool {
		b := blocks[i]
		for j, o := range blocks {
			if j == i {
				continue
			}
			if o.Open.Start >= b.InnerStart && o.Close.End <= b.InnerEnd {
				return false
			}
		}
		return true
	}
	var leafIndices []int
	for i := range blocks {
		if isLeaf(i) {
			leafIndices = append(leafIndices, i)
		}
	}
	sort.SliceStable(leafIndices, func(a, b int) bool {
		return blocks[leafIndices[a]].Open.Start < blocks[leafIndices[b]].Open.Start
	})

	type foundItem struct {
		start, end int
		call       *dsExtractedCall
	}
	var found []foundItem
	for _, bi := range leafIndices {
		block := blocks[bi]
		tagName := block.Open.Suffix
		if tagName == "" {
			if s, ok := getDSAttr(block.Open.Attrs, "name"); ok && s != "" {
				tagName = s
			}
		}
		if tagName == "" {
			if s, ok := getDSAttr(block.Open.Attrs, "id"); ok && s != "" {
				tagName = s
			}
		}
		inner := reDSMLAnyTag.ReplaceAllString(text[block.InnerStart:block.InnerEnd], "")
		call := extractCall(tagName, inner, requested, schemaMap)
		if call == nil {
			continue
		}
		if nonce != "" {
			parsed := ParseLooseJsonObject(inner)
			if parsed != nil {
				if _, ok := parsed["name"].(string); ok {
					if v, has := parsed["_nonce"]; has {
						s, isStr := v.(string)
						if !isStr || s != nonce {
							continue
						}
					}
				}
			}
		}
		found = append(found, foundItem{start: block.Open.Start, end: block.Close.End, call: call})
	}

	if hasDSML {
		for _, d := range dsmlCalls {
			argsJSON := jsJSON(d.Args)
			found = append(found, foundItem{start: d.Start, end: d.End, call: &dsExtractedCall{Name: d.Name, Arguments: argsJSON}})
		}
	}
	if len(found) == 0 {
		return text, nil
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].start < found[j].start })

	var toolCalls []map[string]any
	var acceptedRanges []WebRange
	for _, f := range found {
		toolCalls = append(toolCalls, webToolCall(fmt.Sprintf("%s_%d", idSeed, len(toolCalls)), f.call.Name, f.call.Arguments))
		acceptedRanges = append(acceptedRanges, WebRange{Start: f.start, End: f.end})
	}

	within := func(tok dsToolTag) bool {
		for _, r := range acceptedRanges {
			if tok.Start >= r.Start && tok.End <= r.End {
				return true
			}
		}
		return false
	}
	ranges := append([]WebRange(nil), acceptedRanges...)
	ranges = append(ranges, dsmlStrip...)
	for _, t := range tokens {
		if !within(t) {
			ranges = append(ranges, WebRange{Start: t.Start, End: t.End})
		}
	}
	content := StripRanges(text, ranges)
	if len(toolCalls) > 0 {
		content = reDSParameterDump.ReplaceAllString(content, "")
		content = reDSToolTagStrip.ReplaceAllString(content, "")
		content = reWebMultiNL.ReplaceAllString(content, "\n\n")
		content = strings.TrimSpace(content)
	}
	return FinalizeBoundCalls(text, content, toolCalls, requestedTools, nonce)
}

var (
	reDSParameterDump = regexp.MustCompile(`(?i)<parameter\b[^>]*>[\s\S]*?(?:</parameter>|$)`)
	reDSToolTagStrip  = regexp.MustCompile(`(?i)</?(?:parameter|invoke|tool|calls|tool_calls|function_calls)\b[^>]*>`)
)

// ── Full-width DSML envelope ─────────────────────────────────────────────────

var dsFullWidthInvokeRes = []*regexp.Regexp{
	regexp.MustCompile(`<` + regexp.QuoteMeta(dsmlFullMarker) + `\s*invoke\s+name=["']([^"']+)["']\s*>([\s\S]*?)</` + regexp.QuoteMeta(dsmlFullMarker) + `\s*invoke\s*>`),
	regexp.MustCompile(`<` + regexp.QuoteMeta(dsmlAsciiMarker) + `\s*invoke\s+name=["']([^"']+)["']\s*>([\s\S]*?)</` + regexp.QuoteMeta(dsmlAsciiMarker) + `\s*invoke\s*>`),
}

var (
	reDSFullMarker    = regexp.MustCompile(`<(?:(?:｜｜DSML｜｜)|(?:\|DSML\|))`)
	reDSCallsEnvelope = regexp.MustCompile(`</?(?:｜｜DSML｜｜|\|DSML\|)\s*calls\s*>`)
)

func extractFullWidthDsmlArgs(body string) map[string]any {
	args := dsmlParamValues(body, false)
	// dsmlParamValues already falls back to bare JSON when no <parameter> children exist.
	return args
}

type dsInvokeMatch struct {
	start, end int
	name, body string
}

func parseFullWidthDsmlCalls(text, idSeed string, requestedTools []any, nonce string) dsParsedResult {
	if !reDSFullMarker.MatchString(text) {
		return dsParsedResult{content: text, toolCalls: nil, recognized: false}
	}
	requested := GetRequestedToolNames(requestedTools)
	var matches []dsInvokeMatch
	for _, re := range dsFullWidthInvokeRes {
		for _, loc := range re.FindAllStringSubmatchIndex(text, -1) {
			matches = append(matches, dsInvokeMatch{start: loc[0], end: loc[1], name: text[loc[2]:loc[3]], body: text[loc[4]:loc[5]]})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].start < matches[j].start })

	var calls []map[string]any
	var ranges []WebRange
	sawInvokeTag := false
	rejectedInvoke := false
	for _, match := range matches {
		sawInvokeTag = true
		resolvedName := ResolveRequestedToolName(match.name, requested)
		if nonce == "" || resolvedName == "" {
			rejectedInvoke = true
			continue
		}
		parsedArgs := extractFullWidthDsmlArgs(match.body)
		nestedArgs := toWebRecord(parsedArgs["arguments"])
		var emittedNonce any
		if v, ok := parsedArgs["_nonce"]; ok && v != nil {
			emittedNonce = v
		} else if nestedArgs != nil {
			emittedNonce = nestedArgs["_nonce"]
		}
		s, isStr := emittedNonce.(string)
		if !isStr || s != nonce {
			rejectedInvoke = true
			continue
		}
		var args map[string]any
		if nestedArgs != nil {
			args = make(map[string]any, len(nestedArgs))
			for k, v := range nestedArgs {
				if k == "_nonce" {
					continue
				}
				args[k] = v
			}
		} else {
			args = make(map[string]any, len(parsedArgs))
			for k, v := range parsedArgs {
				if k == "_nonce" || k == "name" {
					continue
				}
				args[k] = v
			}
		}
		if !validateToolArguments(requestedTools, resolvedName, args) {
			rejectedInvoke = true
			continue
		}
		calls = append(calls, webToolCall(fmt.Sprintf("%s_%d", idSeed, len(calls)), resolvedName, jsJSON(args)))
		ranges = append(ranges, WebRange{Start: match.start, End: match.end})
	}
	if rejectedInvoke || len(calls) == 0 {
		return dsParsedResult{content: text, toolCalls: nil, recognized: sawInvokeTag}
	}
	for _, loc := range reDSCallsEnvelope.FindAllStringIndex(text, -1) {
		ranges = append(ranges, WebRange{Start: loc[0], End: loc[1]})
	}
	return dsParsedResult{content: StripRanges(text, ranges), toolCalls: calls, recognized: true}
}

// ── Nonce binding, schema validation, malformed detection ────────────────────

// ValidateToolArguments mirrors validateToolArguments (Ajv2020 subset).
func ValidateToolArguments(requestedTools []any, name string, args map[string]any) bool {
	var definition map[string]any
	for _, raw := range requestedTools {
		tm := toWebRecord(raw)
		if tm == nil {
			continue
		}
		fn := toWebRecord(tm["function"])
		if fn != nil && fn["name"] == name {
			definition = tm
			break
		}
	}
	if definition == nil {
		return false
	}
	fn := toWebRecord(definition["function"])
	if fn == nil {
		return false
	}
	schema, hasSchema := fn["parameters"]
	if !hasSchema {
		return true
	}
	switch schema.(type) {
	case bool, map[string]any:
	default:
		return false
	}
	return validateJSONSchema(schema, schema, args)
}

func validateToolArguments(requestedTools []any, name string, args map[string]any) bool {
	return ValidateToolArguments(requestedTools, name, args)
}

// FinalizeBoundCalls mirrors finalizeBoundCalls.
func FinalizeBoundCalls(rawText, content string, toolCalls []map[string]any, requestedTools []any, nonce string) (string, []map[string]any) {
	if toolCalls == nil {
		return content, nil
	}
	var cleaned []map[string]any
	for _, call := range toolCalls {
		fn := toWebRecord(call["function"])
		argsStr, _ := fn["arguments"].(string)
		args := ParseLooseJsonObject(argsStr)
		if args == nil {
			return rawText, nil
		}
		v, hasNonce := args["_nonce"]
		if !hasNonce {
			cleaned = append(cleaned, call)
			continue
		}
		s, isStr := v.(string)
		if !isStr || s != nonce {
			return rawText, nil
		}
		rest := make(map[string]any, len(args))
		for k, val := range args {
			if k == "_nonce" {
				continue
			}
			rest[k] = val
		}
		name, _ := fn["name"].(string)
		if !validateToolArguments(requestedTools, name, rest) {
			return rawText, nil
		}
		newFn := make(map[string]any, len(fn))
		for k, val := range fn {
			newFn[k] = val
		}
		newFn["arguments"] = jsJSON(rest)
		newCall := make(map[string]any, len(call))
		for k, val := range call {
			newCall[k] = val
		}
		newCall["function"] = newFn
		cleaned = append(cleaned, newCall)
	}
	return content, cleaned
}

// FinalizeParsedToolCalls mirrors finalizeParsedToolCalls.
func FinalizeParsedToolCalls(rawText, content string, toolCalls []map[string]any, requestedTools []any, nonce string) (string, []map[string]any) {
	if toolCalls == nil {
		return content, nil
	}
	var cleaned []map[string]any
	for _, call := range toolCalls {
		fn := toWebRecord(call["function"])
		argsStr, _ := fn["arguments"].(string)
		args := ParseLooseJsonObject(argsStr)
		if args == nil {
			return rawText, nil
		}
		if nestedNonce, has := args["_nonce"]; has {
			s, isStr := nestedNonce.(string)
			if !isStr || s != nonce {
				return rawText, nil
			}
		}
		cleanArgs := make(map[string]any, len(args))
		for k, v := range args {
			if k == "_nonce" {
				continue
			}
			cleanArgs[k] = v
		}
		name, _ := fn["name"].(string)
		if !validateToolArguments(requestedTools, name, cleanArgs) {
			return rawText, nil
		}
		newFn := make(map[string]any, len(fn))
		for k, v := range fn {
			newFn[k] = v
		}
		newFn["arguments"] = jsJSON(cleanArgs)
		newCall := make(map[string]any, len(call))
		for k, v := range call {
			newCall[k] = v
		}
		newCall["function"] = newFn
		cleaned = append(cleaned, newCall)
	}
	return content, cleaned
}

var (
	reDSMalformedMarkup = regexp.MustCompile(`(?i)</?(?:｜｜|\|\|?)DSML(?:｜｜|\|\|?)\s*(?:calls|invoke|parameter)\b`)
	reDSMalformedTag    = regexp.MustCompile(`(?i)</?(?:tool|tool_call)(?::|\s|>)`)
)

// HasMalformedDeepSeekToolMarkup mirrors hasMalformedDeepSeekToolMarkup.
func HasMalformedDeepSeekToolMarkup(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	return reDSMalformedMarkup.MatchString(text) || reDSMalformedTag.MatchString(text)
}

// HasMalformedDeepSeekToolIntent mirrors hasMalformedDeepSeekToolIntent.
func HasMalformedDeepSeekToolIntent(text string, requestedTools []any) bool {
	if HasMalformedDeepSeekToolMarkup(text) {
		return true
	}
	if strings.TrimSpace(text) == "" {
		return false
	}
	parsed := ParseLooseJsonObject(text)
	if parsed == nil {
		return false
	}
	if _, hasArgs := parsed["arguments"]; !hasArgs {
		return false
	}
	emittedName := ""
	if s, ok := parsed["name"].(string); ok && s != "" {
		emittedName = s
	} else if s, ok := parsed["command"].(string); ok && s != "" {
		emittedName = s
	}
	if emittedName == "" {
		return false
	}
	return ResolveRequestedToolName(emittedName, GetRequestedToolNames(requestedTools)) != ""
}

// ── Minimal JSON Schema validator (Ajv2020 subset) ───────────────────────────

func schemaNumberVal(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case int32:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

func deepEqualJSON(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if af, ok := schemaNumberVal(a); ok {
		if bf, ok := schemaNumberVal(b); ok {
			return af == bf
		}
		return false
	}
	switch av := a.(type) {
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !deepEqualJSON(av[i], bv[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, v := range av {
			other, exists := bv[k]
			if !exists || !deepEqualJSON(v, other) {
				return false
			}
		}
		return true
	}
	if bf, ok := schemaNumberVal(b); ok {
		_ = bf
		return false
	}
	return false
}

func schemaTypeMatch(typ string, value any) bool {
	switch typ {
	case "null":
		return value == nil
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "number":
		_, ok := schemaNumberVal(value)
		return ok
	case "integer":
		f, ok := schemaNumberVal(value)
		return ok && !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f
	}
	return false
}

func resolveSchemaRef(root any, ref string) (any, bool) {
	if ref == "#" {
		return root, true
	}
	if !strings.HasPrefix(ref, "#/") {
		return nil, false
	}
	cur := root
	for _, rawPart := range strings.Split(ref[2:], "/") {
		part := strings.ReplaceAll(strings.ReplaceAll(rawPart, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[part]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

func validateJSONSchema(root, schema, value any) bool {
	switch s := schema.(type) {
	case bool:
		return s
	case map[string]any:
		// $ref
		if refVal, hasRef := s["$ref"]; hasRef {
			ref, ok := refVal.(string)
			if !ok {
				return false
			}
			resolved, found := resolveSchemaRef(root, ref)
			if !found || !validateJSONSchema(root, resolved, value) {
				return false
			}
		}
		if typeVal, hasType := s["type"]; hasType {
			switch t := typeVal.(type) {
			case string:
				if !schemaTypeMatch(t, value) {
					return false
				}
			case []any:
				matched := false
				for _, item := range t {
					ts, ok := item.(string)
					if ok && schemaTypeMatch(ts, value) {
						matched = true
						break
					}
				}
				if !matched {
					return false
				}
			default:
				return false
			}
		}
		if c, ok := s["const"]; ok {
			if !deepEqualJSON(c, value) {
				return false
			}
		}
		if enumVal, ok := s["enum"]; ok {
			list, ok := enumVal.([]any)
			if !ok {
				return false
			}
			found := false
			for _, item := range list {
				if deepEqualJSON(item, value) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		if allOf, ok := s["allOf"].([]any); ok {
			for _, sub := range allOf {
				if !validateJSONSchema(root, sub, value) {
					return false
				}
			}
		}
		if anyOf, ok := s["anyOf"].([]any); ok {
			matched := false
			for _, sub := range anyOf {
				if validateJSONSchema(root, sub, value) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
		if oneOf, ok := s["oneOf"].([]any); ok {
			count := 0
			for _, sub := range oneOf {
				if validateJSONSchema(root, sub, value) {
					count++
				}
			}
			if count != 1 {
				return false
			}
		}
		if notVal, ok := s["not"]; ok {
			if validateJSONSchema(root, notVal, value) {
				return false
			}
		}
		if ifVal, ok := s["if"]; ok {
			if validateJSONSchema(root, ifVal, value) {
				if thenVal, ok := s["then"]; ok && !validateJSONSchema(root, thenVal, value) {
					return false
				}
			} else if elseVal, ok := s["else"]; ok && !validateJSONSchema(root, elseVal, value) {
				return false
			}
		}

		if objVal, ok := value.(map[string]any); ok {
			if reqVal, exists := s["required"]; exists {
				list, ok := reqVal.([]any)
				if !ok {
					return false
				}
				for _, item := range list {
					key, ok := item.(string)
					if !ok {
						return false
					}
					if _, present := objVal[key]; !present {
						return false
					}
				}
			}
			if n, ok := schemaNumberVal(s["minProperties"]); ok && float64(len(objVal)) < n {
				return false
			}
			if n, ok := schemaNumberVal(s["maxProperties"]); ok && float64(len(objVal)) > n {
				return false
			}
			props, _ := s["properties"].(map[string]any)
			for key, sub := range props {
				if v, present := objVal[key]; present {
					if !validateJSONSchema(root, sub, v) {
						return false
					}
				}
			}
			var patternProps map[string]any
			if pp, ok := s["patternProperties"].(map[string]any); ok {
				patternProps = pp
				for pattern, sub := range pp {
					re, err := regexp.Compile(pattern)
					if err != nil {
						return false
					}
					for key, v := range objVal {
						if re.MatchString(key) && !validateJSONSchema(root, sub, v) {
							return false
						}
					}
				}
			}
			if ap, exists := s["additionalProperties"]; exists {
				for key, v := range objVal {
					if _, inProps := props[key]; inProps {
						continue
					}
					matchedPattern := false
					for pattern := range patternProps {
						if re, err := regexp.Compile(pattern); err == nil && re.MatchString(key) {
							matchedPattern = true
							break
						}
					}
					if matchedPattern {
						continue
					}
					switch x := ap.(type) {
					case bool:
						if !x {
							return false
						}
					default:
						if !validateJSONSchema(root, ap, v) {
							return false
						}
					}
				}
			}
			if pn, ok := s["propertyNames"]; ok {
				for key := range objVal {
					if !validateJSONSchema(root, pn, key) {
						return false
					}
				}
			}
			if depReq, ok := s["dependentRequired"].(map[string]any); ok {
				for key, reqVal := range depReq {
					if _, present := objVal[key]; !present {
						continue
					}
					list, _ := reqVal.([]any)
					for _, item := range list {
						k, _ := item.(string)
						if _, ok := objVal[k]; !ok {
							return false
						}
					}
				}
			}
			if depSchemas, ok := s["dependentSchemas"].(map[string]any); ok {
				for key, sub := range depSchemas {
					if _, present := objVal[key]; present {
						if !validateJSONSchema(root, sub, objVal) {
							return false
						}
					}
				}
			}
		}

		if arrVal, ok := value.([]any); ok {
			covered := 0
			if prefix, ok := s["prefixItems"].([]any); ok {
				for i, sub := range prefix {
					if i >= len(arrVal) {
						break
					}
					if !validateJSONSchema(root, sub, arrVal[i]) {
						return false
					}
				}
				covered = len(prefix)
			}
			tupleItems := false
			if itemsVal, exists := s["items"]; exists {
				switch items := itemsVal.(type) {
				case []any:
					tupleItems = true
					for i, sub := range items {
						if i >= len(arrVal) {
							break
						}
						if !validateJSONSchema(root, sub, arrVal[i]) {
							return false
						}
					}
					if covered < len(items) {
						covered = len(items)
					}
				default:
					for i := covered; i < len(arrVal); i++ {
						if !validateJSONSchema(root, itemsVal, arrVal[i]) {
							return false
						}
					}
					covered = len(arrVal)
				}
			}
			if tupleItems {
				if ai, exists := s["additionalItems"]; exists {
					for i := covered; i < len(arrVal); i++ {
						if !validateJSONSchema(root, ai, arrVal[i]) {
							return false
						}
					}
				}
			}
			if n, ok := schemaNumberVal(s["minItems"]); ok && float64(len(arrVal)) < n {
				return false
			}
			if n, ok := schemaNumberVal(s["maxItems"]); ok && float64(len(arrVal)) > n {
				return false
			}
			if u, ok := s["uniqueItems"].(bool); ok && u {
				for i := 0; i < len(arrVal); i++ {
					for j := i + 1; j < len(arrVal); j++ {
						if deepEqualJSON(arrVal[i], arrVal[j]) {
							return false
						}
					}
				}
			}
			if contains, exists := s["contains"]; exists {
				count := 0
				for _, item := range arrVal {
					if validateJSONSchema(root, contains, item) {
						count++
					}
				}
				minContains := 1.0
				if n, ok := schemaNumberVal(s["minContains"]); ok {
					minContains = n
				}
				if float64(count) < minContains {
					return false
				}
				if n, ok := schemaNumberVal(s["maxContains"]); ok && float64(count) > n {
					return false
				}
			}
		}

		if strVal, ok := value.(string); ok {
			length := float64(len([]rune(strVal)))
			if n, ok := schemaNumberVal(s["minLength"]); ok && length < n {
				return false
			}
			if n, ok := schemaNumberVal(s["maxLength"]); ok && length > n {
				return false
			}
			if patVal, exists := s["pattern"]; exists {
				pat, ok := patVal.(string)
				if !ok {
					return false
				}
				re, err := regexp.Compile(pat)
				if err != nil || !re.MatchString(strVal) {
					return false
				}
			}
		}

		if numVal, ok := schemaNumberVal(value); ok {
			if n, ok := schemaNumberVal(s["minimum"]); ok && numVal < n {
				return false
			}
			if n, ok := schemaNumberVal(s["maximum"]); ok && numVal > n {
				return false
			}
			if n, ok := schemaNumberVal(s["exclusiveMinimum"]); ok && numVal <= n {
				return false
			}
			if n, ok := schemaNumberVal(s["exclusiveMaximum"]); ok && numVal >= n {
				return false
			}
			if n, ok := schemaNumberVal(s["multipleOf"]); ok {
				if n <= 0 {
					return false
				}
				q := numVal / n
				if math.Abs(q-math.Round(q)) > 1e-9 {
					return false
				}
			}
		}
		return true
	}
	return false
}
