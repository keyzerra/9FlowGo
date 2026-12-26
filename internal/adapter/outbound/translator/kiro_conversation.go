package translator

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Port of 9router open-sse/translator/concerns/kiroConversation.js: turn a
// translated conversation into the strict shape Kiro accepts — alternating
// turns, a user turn last, adjacent one-to-one tool use/result pairs, and tool
// specs only on the current message.

const (
	// KiroToolResultsPlaceholder fills a user turn that carries only tool
	// results. It must not read as an instruction: with "continue", models
	// answer the word itself and drop the task they were working on.
	KiroToolResultsPlaceholder = "Tool results provided."
	KiroEmptyUserPlaceholder   = "continue"

	kiroToolNameMax        = 64
	kiroToolDescriptionMax = 10237
	kiroToolIDMax          = 64
)

var (
	kiroToolIDRe   = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	kiroToolNameRe = regexp.MustCompile(`[^a-zA-Z0-9_-]`)
	kiroIDCleanRe  = regexp.MustCompile(`[^a-zA-Z0-9_-]`)
	kiroEdgeScores = regexp.MustCompile(`^_+|_+$`)
)

// KiroEmptyUserContent is the placeholder for a user turn with no text.
func KiroEmptyUserContent(hasToolResults bool) string {
	if hasToolResults {
		return KiroToolResultsPlaceholder
	}
	return KiroEmptyUserPlaceholder
}

// kiroText is the JS text(): a string stays itself, null becomes "", anything
// else is JSON.
func kiroText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// kiroAppendText appends extra to the message's content, blank line between.
func kiroAppendText(target map[string]any, extra string) {
	if extra == "" {
		return
	}
	if content := asString(target["content"]); content != "" {
		target["content"] = content + "\n\n" + extra
	} else {
		target["content"] = extra
	}
}

// kiroTrim cuts to n code points, as the JS spread-and-slice does.
func kiroTrim(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// kiroUniqueName sanitizes a tool name and keeps it unique within the request.
func kiroUniqueName(raw string, index int, used map[string]bool) string {
	cleaned := kiroEdgeScores.ReplaceAllString(kiroToolNameRe.ReplaceAllString(strings.TrimSpace(raw), "_"), "")
	if cleaned == "" {
		cleaned = "tool_" + strconv.Itoa(index+1)
	}
	base := kiroTrim(cleaned, kiroToolNameMax)
	candidate := base
	for suffix := 2; used[candidate]; suffix++ {
		tail := "_" + strconv.Itoa(suffix)
		candidate = kiroCut(base, kiroToolNameMax-len(tail)) + tail
	}
	used[candidate] = true
	return candidate
}

// kiroCut is String.slice(0, n) — UTF-16 units, as JS counts them.
func kiroCut(s string, n int) string {
	if n <= 0 {
		return ""
	}
	u := utf16Units(s)
	if len(u) <= n {
		return s
	}
	return utf16String(u[:n])
}

// kiroCleanSchema drops the keys Kiro rejects, recursively.
func kiroCleanSchema(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = kiroCleanSchema(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, child := range x {
			if k == "additionalProperties" {
				continue
			}
			if list, ok := child.([]any); k == "required" && ok && len(list) == 0 {
				continue
			}
			out[k] = kiroCleanSchema(child)
		}
		return out
	}
	return v
}

// kiroRootSchema normalizes a tool's input schema to the root shape Kiro wants.
func kiroRootSchema(schema any) map[string]any {
	cleaned, _ := kiroCleanSchema(deepCopyAny(schema)).(map[string]any)
	if cleaned == nil {
		cleaned = map[string]any{}
	}
	cleaned["type"] = "object"
	props, ok := cleaned["properties"].(map[string]any)
	if !ok {
		props = map[string]any{}
		cleaned["properties"] = props
	}
	if required, ok := cleaned["required"].([]any); ok {
		var kept []any
		seen := map[string]bool{}
		for _, name := range required {
			s, isString := name.(string)
			if !isString || seen[s] {
				continue
			}
			if _, has := props[s]; has {
				seen[s] = true
				kept = append(kept, s)
			}
		}
		if len(kept) == 0 {
			delete(cleaned, "required")
		} else {
			cleaned["required"] = kept
		}
	}
	return cleaned
}

// NormalizeKiroToolSpecs converts OpenAI- or Claude-shaped tools into Kiro tool
// specs and returns the original→sanitized name map.
func NormalizeKiroToolSpecs(tools []any) (specs []any, nameMap map[string]string) {
	specs, nameMap = []any{}, map[string]string{}
	used := map[string]bool{}
	for index, raw := range tools {
		tool := asMap(raw)
		if tool == nil {
			continue
		}
		fn := asMap(tool["function"])
		rawName := asString(firstSet(fn["name"], tool["name"]))
		if strings.TrimSpace(rawName) == "" {
			continue
		}
		// A repeated definition with the same source name is the same tool.
		if _, seen := nameMap[rawName]; seen {
			continue
		}
		name := kiroUniqueName(rawName, index, used)
		nameMap[rawName] = name

		description := asString(firstSet(fn["description"], tool["description"]))
		if description == "" {
			description = "Tool: " + rawName
		}
		schema := firstSet(fn["parameters"], tool["parameters"], tool["input_schema"])
		specs = append(specs, map[string]any{"toolSpecification": map[string]any{
			"name":        name,
			"description": kiroTrim(description, kiroToolDescriptionMax),
			"inputSchema": map[string]any{"json": kiroRootSchema(schema)},
		}})
	}
	return specs, nameMap
}

func kiroToolCallText(name string, input any) string {
	if name == "" {
		name = "unknown"
	}
	if input == nil {
		input = map[string]any{}
	}
	return "[Tool call: " + name + "(" + kiroText(input) + ")]"
}

func kiroToolResultText(result map[string]any) string {
	var content string
	if list, ok := result["content"].([]any); ok {
		var parts []string
		for _, p := range list {
			if s := kiroText(firstSet(asMap(p)["text"], p)); s != "" {
				parts = append(parts, s)
			}
		}
		content = strings.Join(parts, "\n")
	} else {
		content = kiroText(result["content"])
	}
	status := ""
	if result["status"] == "error" {
		status = " (error)"
	}
	return "[Tool result" + status + ": " + content + "]"
}

// kiroMergeUser folds a second user turn into the first.
func kiroMergeUser(target, source map[string]any) {
	kiroAppendText(target, asString(source["content"]))
	if images := asSlice(source["images"]); len(images) > 0 {
		target["images"] = append(asSlice(target["images"]), images...)
	}
	results := asSlice(asMap(source["userInputMessageContext"])["toolResults"])
	if len(results) == 0 {
		return
	}
	ctx := asMap(target["userInputMessageContext"])
	if ctx == nil {
		ctx = map[string]any{}
		target["userInputMessageContext"] = ctx
	}
	ctx["toolResults"] = append(asSlice(ctx["toolResults"]), results...)
}

func kiroMergeAssistant(target, source map[string]any) {
	kiroAppendText(target, asString(source["content"]))
	if uses := asSlice(source["toolUses"]); len(uses) > 0 {
		target["toolUses"] = append(asSlice(target["toolUses"]), uses...)
	}
}

// kiroNormalizeTurns merges same-role neighbours and guarantees a user turn
// first and last.
func kiroNormalizeTurns(history []any, current map[string]any, modelID string) []map[string]any {
	raw := append([]any{}, history...)
	if current != nil {
		raw = append(raw, current)
	}
	var turns []map[string]any
	for _, item := range raw {
		m := asMap(item)
		user, assistant := asMap(m["userInputMessage"]), asMap(m["assistantResponseMessage"])
		if (user != nil) == (assistant != nil) {
			continue
		}
		var turn map[string]any
		if user != nil {
			turn = map[string]any{"userInputMessage": deepCopyAny(user)}
		} else {
			turn = map[string]any{"assistantResponseMessage": deepCopyAny(assistant)}
		}
		var previous map[string]any
		if len(turns) > 0 {
			previous = turns[len(turns)-1]
		}
		switch {
		case turn["userInputMessage"] != nil && previous["userInputMessage"] != nil:
			kiroMergeUser(asMap(previous["userInputMessage"]), asMap(turn["userInputMessage"]))
		case turn["assistantResponseMessage"] != nil && previous["assistantResponseMessage"] != nil:
			kiroMergeAssistant(asMap(previous["assistantResponseMessage"]), asMap(turn["assistantResponseMessage"]))
		default:
			turns = append(turns, turn)
		}
	}

	filler := func() map[string]any {
		return map[string]any{"userInputMessage": map[string]any{"content": "continue", "modelId": modelID}}
	}
	if len(turns) > 0 && turns[0]["assistantResponseMessage"] != nil {
		turns = append([]map[string]any{filler()}, turns...)
	}
	if len(turns) == 0 || turns[len(turns)-1]["assistantResponseMessage"] != nil {
		turns = append(turns, filler())
	}

	for _, turn := range turns {
		if user := asMap(turn["userInputMessage"]); user != nil {
			content := strings.TrimSpace(kiroText(user["content"]))
			if content == "" {
				content = KiroEmptyUserContent(len(asSlice(asMap(user["userInputMessageContext"])["toolResults"])) > 0)
			}
			user["content"] = content
			if asString(user["modelId"]) == "" {
				user["modelId"] = modelID
			}
			if ctx := asMap(user["userInputMessageContext"]); ctx != nil {
				delete(ctx, "tools")
			}
			continue
		}
		assistant := asMap(turn["assistantResponseMessage"])
		if content := strings.TrimSpace(kiroText(assistant["content"])); content != "" {
			assistant["content"] = content
		} else {
			assistant["content"] = "..."
		}
	}
	return turns
}

// kiroReserveToolID keeps tool ids unique and within Kiro's character set.
func kiroReserveToolID(value string, turnIndex, callIndex int, name string, used map[string]bool) string {
	sanitized := kiroIDCleanRe.ReplaceAllString(value, "")
	if name == "" {
		name = "tool"
	}
	base := fmt.Sprintf("call_msg%d_tc%d_%s", turnIndex, callIndex, name)
	if sanitized != "" && kiroToolIDRe.MatchString(sanitized) {
		base = sanitized
	}
	base = kiroTrim(base, kiroToolIDMax)
	candidate := base
	for suffix := 2; used[candidate]; suffix++ {
		tail := "_" + strconv.Itoa(suffix)
		candidate = kiroCut(base, kiroToolIDMax-len(tail)) + tail
	}
	used[candidate] = true
	return candidate
}

// kiroToolInput normalizes a call's input; nil means "unusable".
func kiroToolInput(input any) any {
	switch x := input.(type) {
	case map[string]any:
		return deepCopyAny(x)
	case string:
		var parsed any
		if json.Unmarshal([]byte(x), &parsed) == nil {
			if m, ok := parsed.(map[string]any); ok {
				return m
			}
		}
		return nil
	case nil:
		return map[string]any{}
	}
	return nil
}

func kiroNormalizeToolResult(result map[string]any) map[string]any {
	var content []any
	if list, ok := result["content"].([]any); ok {
		for _, p := range list {
			content = append(content, map[string]any{"text": kiroText(firstSet(asMap(p)["text"], p))})
		}
	} else {
		content = []any{map[string]any{"text": kiroText(result["content"])}}
	}
	if len(content) == 0 {
		content = []any{map[string]any{"text": ""}}
	}
	status := "success"
	if result["status"] == "error" {
		status = "error"
	}
	return map[string]any{"toolUseId": asString(result["toolUseId"]), "status": status, "content": content}
}

func kiroFlattenResults(user map[string]any, results []map[string]any) {
	for _, r := range results {
		kiroAppendText(user, kiroToolResultText(r))
	}
}

func kiroCleanContext(user map[string]any) {
	ctx := asMap(user["userInputMessageContext"])
	if ctx == nil {
		return
	}
	if len(asSlice(ctx["toolResults"])) == 0 {
		delete(ctx, "toolResults")
	}
	if len(asSlice(ctx["tools"])) == 0 {
		delete(ctx, "tools")
	}
	if len(ctx) == 0 {
		delete(user, "userInputMessageContext")
	}
}

// kiroRepairs counts what canonicalization had to rewrite.
type kiroRepairs struct{ MissingResults, OrphanResults, InvalidToolUses int }

// kiroReconcilePair makes one assistant/user pair a one-to-one tool exchange;
// a call without a usable result (or without a spec) becomes plain text.
func kiroReconcilePair(assistant, user map[string]any, turnIndex int, nameMap map[string]string,
	specNames map[string]bool, usedIDs map[string]bool, repairs *kiroRepairs) {

	calls := asSlice(assistant["toolUses"])
	var results []map[string]any
	for _, r := range asSlice(asMap(user["userInputMessageContext"])["toolResults"]) {
		results = append(results, kiroNormalizeToolResult(asMap(r)))
	}
	if len(calls) == 0 {
		if len(results) > 0 {
			kiroFlattenResults(user, results)
			repairs.OrphanResults += len(results)
		}
		if ctx := asMap(user["userInputMessageContext"]); ctx != nil {
			delete(ctx, "toolResults")
		}
		kiroCleanContext(user)
		return
	}

	type record struct {
		call      map[string]any
		callIndex int
		key, name string
		input     any
		result    map[string]any
	}
	records := make([]*record, 0, len(calls))
	queues := map[string][]*record{}
	for i, raw := range calls {
		call := asMap(raw)
		name := asString(call["name"])
		if mapped, ok := nameMap[name]; ok {
			name = mapped
		}
		r := &record{call: call, callIndex: i, key: asString(call["toolUseId"]), name: name, input: kiroToolInput(call["input"])}
		records = append(records, r)
		queues[r.key] = append(queues[r.key], r)
	}

	var orphans []map[string]any
	for _, result := range results {
		matched := false
		for _, candidate := range queues[asString(result["toolUseId"])] {
			if candidate.result == nil {
				candidate.result, matched = result, true
				break
			}
		}
		if !matched {
			orphans = append(orphans, result)
		}
	}

	var keptCalls, keptResults []any
	for _, r := range records {
		hasSpec := specNames[r.name]
		if r.result == nil || !hasSpec || r.input == nil {
			kiroAppendText(assistant, kiroToolCallText(r.name, r.call["input"]))
			if r.result == nil {
				repairs.MissingResults++
			}
			if !hasSpec || r.input == nil {
				repairs.InvalidToolUses++
			}
			if r.result != nil {
				kiroFlattenResults(user, []map[string]any{r.result})
				repairs.OrphanResults++
			}
			continue
		}
		id := kiroReserveToolID(r.key, turnIndex, r.callIndex, r.name, usedIDs)
		keptCalls = append(keptCalls, map[string]any{"toolUseId": id, "name": r.name, "input": r.input})
		result := shallowCopyAny(r.result)
		result["toolUseId"] = id
		keptResults = append(keptResults, result)
	}

	if len(orphans) > 0 {
		kiroFlattenResults(user, orphans)
		repairs.OrphanResults += len(orphans)
	}
	if len(keptCalls) > 0 {
		assistant["toolUses"] = keptCalls
	} else {
		delete(assistant, "toolUses")
	}
	ctx := asMap(user["userInputMessageContext"])
	if ctx == nil {
		ctx = map[string]any{}
		user["userInputMessageContext"] = ctx
	}
	if len(keptResults) > 0 {
		ctx["toolResults"] = keptResults
	} else {
		delete(ctx, "toolResults")
	}
	kiroCleanContext(user)
}

// ValidateKiroConversation checks the wire conversation without changing it.
func ValidateKiroConversation(history []any, current map[string]any, toolSpecs []any) []string {
	var errs []string
	turns := append([]any{}, history...)
	if current != nil {
		turns = append(turns, current)
	}
	specNames := kiroSpecNames(toolSpecs)
	usedIDs := map[string]bool{}
	for index, raw := range turns {
		turn := asMap(raw)
		isUser := asMap(turn["userInputMessage"]) != nil
		if isUser != (index%2 == 0) {
			errs = append(errs, "role:"+strconv.Itoa(index))
		}
		if !isUser {
			calls := asSlice(asMap(turn["assistantResponseMessage"])["toolUses"])
			var next map[string]any
			if index+1 < len(turns) {
				next = asMap(turns[index+1])
			}
			results := asSlice(asMap(asMap(next["userInputMessage"])["userInputMessageContext"])["toolResults"])
			resultIDs := map[string]bool{}
			for _, r := range results {
				resultIDs[asString(asMap(r)["toolUseId"])] = true
			}
			missing := false
			for _, c := range calls {
				if !resultIDs[asString(asMap(c)["toolUseId"])] {
					missing = true
				}
			}
			if len(calls) != len(results) || missing {
				errs = append(errs, "pair:"+strconv.Itoa(index))
			}
			for _, raw := range calls {
				call := asMap(raw)
				id := asString(call["toolUseId"])
				if id == "" || usedIDs[id] {
					errs = append(errs, "id:"+strconv.Itoa(index))
				}
				usedIDs[id] = true
				if !specNames[asString(call["name"])] {
					errs = append(errs, "spec:"+strconv.Itoa(index))
				}
			}
			continue
		}
		if index == 0 && len(asSlice(asMap(asMap(turn["userInputMessage"])["userInputMessageContext"])["toolResults"])) > 0 {
			errs = append(errs, "orphan:0")
		}
	}
	if asString(asMap(current["userInputMessage"])["content"]) == "" {
		errs = append(errs, "current")
	}
	return errs
}

func kiroSpecNames(toolSpecs []any) map[string]bool {
	out := map[string]bool{}
	for _, spec := range toolSpecs {
		if name := asString(asMap(asMap(spec)["toolSpecification"])["name"]); name != "" {
			out[name] = true
		}
	}
	return out
}

// kiroFlattenAll is the second chance: every structured tool turn becomes text.
func kiroFlattenAll(turns []map[string]any, repairs *kiroRepairs) {
	for _, turn := range turns {
		if assistant := asMap(turn["assistantResponseMessage"]); assistant != nil {
			if calls := asSlice(assistant["toolUses"]); len(calls) > 0 {
				for _, raw := range calls {
					call := asMap(raw)
					kiroAppendText(assistant, kiroToolCallText(asString(call["name"]), call["input"]))
				}
				repairs.InvalidToolUses += len(calls)
				delete(assistant, "toolUses")
			}
		}
		user := asMap(turn["userInputMessage"])
		ctx := asMap(user["userInputMessageContext"])
		if results := asSlice(ctx["toolResults"]); len(results) > 0 {
			var normalized []map[string]any
			for _, r := range results {
				normalized = append(normalized, asMap(r))
			}
			kiroFlattenResults(user, normalized)
			repairs.OrphanResults += len(results)
			delete(ctx, "toolResults")
			kiroCleanContext(user)
		}
	}
}

// KiroConversation is the canonical result.
type KiroConversation struct {
	History []any
	Current map[string]any
	Repairs kiroRepairs
	Errors  []string
}

// Valid reports whether the conversation may be sent.
func (c KiroConversation) Valid() bool { return len(c.Errors) == 0 }

// CanonicalizeKiroConversation produces the strict Kiro conversation.
func CanonicalizeKiroConversation(history []any, current map[string]any, modelID string,
	toolSpecs []any, nameMap map[string]string) KiroConversation {

	turns := kiroNormalizeTurns(history, current, modelID)
	repairs := kiroRepairs{}
	specNames := kiroSpecNames(toolSpecs)
	usedIDs := map[string]bool{}

	for index := 0; index < len(turns); index += 2 {
		user := asMap(turns[index]["userInputMessage"])
		if index == 0 {
			ctx := asMap(user["userInputMessageContext"])
			if leading := asSlice(ctx["toolResults"]); len(leading) > 0 {
				var normalized []map[string]any
				for _, r := range leading {
					normalized = append(normalized, asMap(r))
				}
				kiroFlattenResults(user, normalized)
				repairs.OrphanResults += len(leading)
				delete(ctx, "toolResults")
				kiroCleanContext(user)
			}
		}
		if index+2 >= len(turns) {
			continue
		}
		assistant := asMap(turns[index+1]["assistantResponseMessage"])
		nextUser := asMap(turns[index+2]["userInputMessage"])
		if assistant != nil && nextUser != nil {
			kiroReconcilePair(assistant, nextUser, index+1, nameMap, specNames, usedIDs, &repairs)
		}
	}

	finalCurrent := turns[len(turns)-1]
	currentUser := asMap(finalCurrent["userInputMessage"])
	ctx := asMap(currentUser["userInputMessageContext"])
	if ctx == nil {
		ctx = map[string]any{}
		currentUser["userInputMessageContext"] = ctx
	}
	if len(toolSpecs) > 0 {
		ctx["tools"] = deepCopyAny(toolSpecs)
	}
	kiroCleanContext(currentUser)

	asAny := func(ts []map[string]any) []any {
		out := make([]any, len(ts))
		for i, t := range ts {
			out[i] = t
		}
		return out
	}
	finalHistory := asAny(turns[:len(turns)-1])
	errs := ValidateKiroConversation(finalHistory, finalCurrent, toolSpecs)
	if len(errs) > 0 {
		kiroFlattenAll(turns, &repairs)
		finalHistory = asAny(turns[:len(turns)-1])
		errs = ValidateKiroConversation(finalHistory, finalCurrent, toolSpecs)
	}
	return KiroConversation{History: finalHistory, Current: finalCurrent, Repairs: repairs, Errors: errs}
}
