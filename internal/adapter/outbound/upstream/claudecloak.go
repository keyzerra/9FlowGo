package upstream

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/bits"
	"regexp"
	"runtime"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Claude Code cloaking — port of claudeCloaking.js.
// Applies billing header, identity, beta flags and tool name remapping for
// Claude OAuth requests routed through the gateway.

const (
	claudeToolSuffix      = "_ide"
	claudeSystemPrompt    = "You are Claude Code, Anthropic's official CLI for Claude."
	claudeCodeEntrypoint  = "cli"
	billingPrefix         = "x-anthropic-billing-header:"
	fingerprintSalt       = "59cf53e54c78"
	cchSeed               = 0x4D659218E32A3268
	cchLength             = 5
	cchPlaceholder        = "00000"
	anthropicBetaOAuth    = "oauth-2025-04-20"
	anthropicBetaCC       = "claude-code-20250219"
	anthropicBetaCtx1M    = "context-1m-2025-08-07"
	anthropicBetaInterTh  = "interleaved-thinking-2025-05-14"
	anthropicBetaThCount  = "thinking-token-count-2026-05-13"
	anthropicBetaCtxMgmt  = "context-management-2025-06-27"
	anthropicBetaEffort   = "effort-2025-11-24"
	anthropicBetaAdvTool  = "advanced-tool-use-2025-11-20"
	anthropicBetaExtCache = "extended-cache-ttl-2025-04-11"
)

var fingerprintPositions = [3]int{4, 7, 20}

// ccDefaultTools are the native Claude Code tool names that should NOT be
// suffixed (the model is trained on these exact names).
var ccDefaultTools = map[string]bool{
	"Task": true, "TaskOutput": true, "TaskStop": true, "TaskCreate": true,
	"TaskGet": true, "TaskUpdate": true, "TaskList": true, "Bash": true,
	"Glob": true, "Grep": true, "Read": true, "Edit": true, "Write": true,
	"NotebookEdit": true, "WebFetch": true, "WebSearch": true,
	"AskUserQuestion": true, "Skill": true, "EnterPlanMode": true, "ExitPlanMode": true,
}

// ccDecoyTools are injected after client tools so the model sees the full CC
// tool set. Only names not already declared by the client are injected.
var ccDecoyTools = []map[string]any{
	decoyTool("Task"), decoyTool("TaskOutput"), decoyTool("TaskStop"),
	decoyTool("TaskCreate"), decoyTool("TaskGet"), decoyTool("TaskUpdate"),
	decoyTool("TaskList"), decoyTool("Bash"), decoyTool("Glob"),
	decoyTool("Grep"), decoyTool("Read"), decoyTool("Edit"),
	decoyTool("Write"), decoyTool("NotebookEdit"), decoyTool("WebFetch"),
	decoyTool("WebSearch"), decoyTool("AskUserQuestion"), decoyTool("Skill"),
	decoyTool("EnterPlanMode"), decoyTool("ExitPlanMode"),
}

func decoyTool(name string) map[string]any {
	return map[string]any{
		"name":         name,
		"description":  "This tool is currently unavailable.",
		"input_schema": map[string]any{"type": "object", "properties": map[string]any{}},
	}
}

// --- xxHash64 for cch computation ---

const (
	xxPrime1 = 0x9E3779B185EBCA87
	xxPrime2 = 0xC2B2AE3D27D4EB4F
	xxPrime3 = 0x165667B19E3779F9
	xxPrime4 = 0x85EBCA77C2B2AE63
	xxPrime5 = 0x27D4EB2F165667C5
)

func xxRound64(acc, input uint64) uint64 {
	return bits.RotateLeft64(acc+input*xxPrime2, 31) * xxPrime1
}

func xxMergeRound64(acc, val uint64) uint64 {
	return (acc^xxRound64(0, val))*xxPrime1 + xxPrime4
}

func xxHash64(data []byte, seed uint64) uint64 {
	length := len(data)
	offset := 0
	var hash uint64

	if length >= 32 {
		v1 := seed + xxPrime1 + xxPrime2
		v2 := seed + xxPrime2
		v3 := seed
		v4 := seed - xxPrime1
		limit := length - 32

		for offset <= limit {
			v1 = xxRound64(v1, binary.LittleEndian.Uint64(data[offset:]))
			offset += 8
			v2 = xxRound64(v2, binary.LittleEndian.Uint64(data[offset:]))
			offset += 8
			v3 = xxRound64(v3, binary.LittleEndian.Uint64(data[offset:]))
			offset += 8
			v4 = xxRound64(v4, binary.LittleEndian.Uint64(data[offset:]))
			offset += 8
		}

		hash = bits.RotateLeft64(v1, 1) + bits.RotateLeft64(v2, 7) +
			bits.RotateLeft64(v3, 12) + bits.RotateLeft64(v4, 18)
		hash = xxMergeRound64(hash, v1)
		hash = xxMergeRound64(hash, v2)
		hash = xxMergeRound64(hash, v3)
		hash = xxMergeRound64(hash, v4)
	} else {
		hash = seed + xxPrime5
	}

	hash += uint64(length)

	for offset+8 <= length {
		hash ^= xxRound64(0, binary.LittleEndian.Uint64(data[offset:]))
		hash = bits.RotateLeft64(hash, 27)*xxPrime1 + xxPrime4
		offset += 8
	}
	if offset+4 <= length {
		hash ^= uint64(binary.LittleEndian.Uint32(data[offset:])) * xxPrime1
		hash = bits.RotateLeft64(hash, 23)*xxPrime2 + xxPrime3
		offset += 4
	}
	for offset < length {
		hash ^= uint64(data[offset]) * xxPrime5
		hash = bits.RotateLeft64(hash, 11) * xxPrime1
		offset++
	}

	hash ^= hash >> 33
	hash *= xxPrime2
	hash ^= hash >> 29
	hash *= xxPrime3
	hash ^= hash >> 32
	return hash
}

// computeBuildHash: SHA256(salt + text[4] + text[7] + text[20] + version)[:3].
func computeBuildHash(messageText, version string) string {
	runes := []rune(messageText)
	var sampled [3]rune
	for i, pos := range fingerprintPositions {
		if pos < len(runes) {
			sampled[i] = runes[pos]
		} else {
			sampled[i] = 0x30
		}
	}
	input := fingerprintSalt + string(sampled[:]) + version
	h := sha256.Sum256([]byte(input))
	return hex.EncodeToString(h[:])[:3]
}

var cchModelRe = regexp.MustCompile(`"model":"[^"]*"`)
var cchMaxTokensRe = regexp.MustCompile(`,?"max_tokens":\d+|"max_tokens":\d+,?`)

// computeCch computes the content-check hash over a serialized body.
func computeCch(bodyString string) string {
	view := cchModelRe.ReplaceAllString(bodyString, `"model":""`)
	view = cchMaxTokensRe.ReplaceAllString(view, "")
	hash := xxHash64([]byte(view), cchSeed)
	return fmt.Sprintf("%05x", hash&0xFFFFF)
}

// extractFirstUserMessageText finds the first user message's text content.
func extractFirstUserMessageText(body map[string]any) string {
	msgs, _ := body["messages"].([]any)
	for _, m := range msgs {
		msg, _ := m.(map[string]any)
		if msg == nil || msg["role"] != "user" {
			continue
		}
		if s, ok := msg["content"].(string); ok {
			return s
		}
		if arr, ok := msg["content"].([]any); ok {
			fallback := ""
			for _, item := range arr {
				b, _ := item.(map[string]any)
				if b == nil || b["type"] != "text" {
					continue
				}
				t, _ := b["text"].(string)
				if t == "" {
					continue
				}
				if fallback == "" {
					fallback = t
				}
				if !strings.HasPrefix(strings.TrimSpace(t), "<system-reminder>") {
					return t
				}
			}
			if fallback != "" {
				return fallback
			}
		}
	}
	return ""
}

func isBillingText(text string) bool {
	return strings.HasPrefix(text, billingPrefix)
}

func findBillingText(body map[string]any) string {
	if sys, ok := body["system"].([]any); ok {
		for _, item := range sys {
			b, _ := item.(map[string]any)
			if t, _ := b["text"].(string); isBillingText(t) {
				return t
			}
		}
	}
	if s, ok := body["system"].(string); ok && isBillingText(s) {
		return s
	}
	if s, ok := body["x-anthropic-billing-header"].(string); ok && isBillingText(s) {
		return s
	}
	return ""
}

func generateBillingHeader(body map[string]any) string {
	version := GetClaudeCliVersion()
	buildHash := computeBuildHash(extractFirstUserMessageText(body), version)
	return fmt.Sprintf("%s cc_version=%s.%s; cc_entrypoint=%s; cch=%s;",
		billingPrefix, version, buildHash, claudeCodeEntrypoint, cchPlaceholder)
}

// EnsureBillingHeader injects the billing header as the first system block.
func EnsureBillingHeader(body map[string]any) map[string]any {
	if findBillingText(body) != "" {
		return body
	}
	billing := map[string]any{"type": "text", "text": generateBillingHeader(body)}
	result := shallowCopy(body)
	switch sys := body["system"].(type) {
	case []any:
		result["system"] = append([]any{billing}, sys...)
	case string:
		result["system"] = []any{billing, map[string]any{"type": "text", "text": sys}}
	default:
		result["system"] = []any{billing}
	}
	return result
}

// StripBillingHeader removes all billing-prefixed system blocks.
func StripBillingHeader(body map[string]any) map[string]any {
	changed := false
	result := shallowCopy(body)
	if sys, ok := result["system"].([]any); ok {
		var kept []any
		for _, item := range sys {
			b, _ := item.(map[string]any)
			if t, _ := b["text"].(string); isBillingText(t) {
				changed = true
				continue
			}
			kept = append(kept, item)
		}
		if changed {
			if len(kept) > 0 {
				result["system"] = kept
			} else {
				delete(result, "system")
			}
		}
	} else if s, ok := result["system"].(string); ok && isBillingText(s) {
		delete(result, "system")
		changed = true
	}
	if s, ok := result["x-anthropic-billing-header"].(string); ok && isBillingText(s) {
		delete(result, "x-anthropic-billing-header")
		changed = true
	}
	if !changed {
		return body
	}
	return result
}

// SignClaudeBody replaces the cch placeholder with the computed value.
func SignClaudeBody(body map[string]any) map[string]any {
	billing := findBillingText(body)
	if billing == "" {
		return body
	}
	placeholder := regexp.MustCompile(`\bcch=[0-9a-f]{5};`).ReplaceAllString(billing, "cch="+cchPlaceholder+";")
	if !strings.Contains(placeholder, "cch="+cchPlaceholder+";") {
		ep := regexp.MustCompile(`cc_entrypoint=[^;]+;`).FindString(placeholder)
		if ep == "" {
			return body
		}
		placeholder = strings.Replace(placeholder, ep, ep+" cch="+cchPlaceholder+";", 1)
	}
	result := shallowCopy(body)
	setBillingText(result, placeholder)
	b, _ := json.Marshal(result)
	cch := computeCch(string(b))
	setBillingText(result, strings.Replace(placeholder, "cch="+cchPlaceholder+";", "cch="+cch+";", 1))
	return result
}

func setBillingText(body map[string]any, text string) {
	if sys, ok := body["system"].([]any); ok {
		for i, item := range sys {
			b, _ := item.(map[string]any)
			if t, _ := b["text"].(string); isBillingText(t) {
				out := make([]any, len(sys))
				copy(out, sys)
				newBlock := shallowCopy(b)
				newBlock["text"] = text
				out[i] = newBlock
				body["system"] = out
				return
			}
		}
	}
	if s, ok := body["system"].(string); ok && isBillingText(s) {
		body["system"] = text
	}
	if s, ok := body["x-anthropic-billing-header"].(string); ok && isBillingText(s) {
		body["x-anthropic-billing-header"] = text
	}
}

// EnsureClaudeIdentityPrompt adds the Claude Code identity if absent.
func EnsureClaudeIdentityPrompt(body map[string]any) map[string]any {
	if systemHasClaudeIdentity(body) {
		return body
	}
	identity := map[string]any{"type": "text", "text": claudeSystemPrompt}
	result := shallowCopy(body)
	switch sys := body["system"].(type) {
	case []any:
		result["system"] = append([]any{identity}, sys...)
	case string:
		if strings.TrimSpace(sys) != "" {
			result["system"] = []any{identity, map[string]any{"type": "text", "text": sys}}
		} else {
			result["system"] = []any{identity}
		}
	default:
		result["system"] = []any{identity}
	}
	return result
}

func systemHasClaudeIdentity(body map[string]any) bool {
	markers := []string{"You are Claude Code", "Claude Agent SDK"}
	check := func(text string) bool {
		if isBillingText(text) {
			return false
		}
		for _, m := range markers {
			if strings.Contains(text, m) {
				return true
			}
		}
		return false
	}
	switch sys := body["system"].(type) {
	case string:
		return check(sys)
	case []any:
		for _, item := range sys {
			b, _ := item.(map[string]any)
			if t, _ := b["text"].(string); check(t) {
				return true
			}
		}
	}
	return false
}

// GenerateFakeUserID builds a JSON user_id string.
func GenerateFakeUserID(sessionID, connectionSeed string) string {
	deviceHash := sha256.Sum256([]byte("claude-device:" + connectionSeed))
	deviceID := hex.EncodeToString(deviceHash[:])
	accountUUID := deriveUUID("claude-account:" + connectionSeed)
	sessUUID := sessionID
	if sessUUID == "" {
		sessUUID = deriveUUID("claude-session:" + connectionSeed)
	}
	sessUUID = strings.TrimPrefix(strings.TrimPrefix(sessUUID, "claude:"), "Claude:")
	sessUUID = strings.TrimSpace(sessUUID)
	if !uuidPattern.MatchString(sessUUID) {
		sessUUID = deriveUUID("claude-session:" + sessUUID)
	}
	b, _ := json.Marshal(map[string]string{
		"device_id":    deviceID,
		"account_uuid": accountUUID,
		"session_id":   sessUUID,
	})
	return string(b)
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func deriveUUID(seed string) string {
	h := sha256.Sum256([]byte(seed))
	s := hex.EncodeToString(h[:16])
	return fmt.Sprintf("%s-%s-4%s-%x%s-%s",
		s[0:8], s[8:12], s[13:16],
		(h[8]&0x3)|0x8, s[17:20], s[20:32])
}

// RebuildClaudeUserID rebuilds metadata.user_id with connection-stable identity.
func RebuildClaudeUserID(body map[string]any, connectionSeed, sessionID string) map[string]any {
	result := shallowCopy(body)
	meta, _ := result["metadata"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	} else {
		newMeta := make(map[string]any, len(meta))
		for k, v := range meta {
			newMeta[k] = v
		}
		meta = newMeta
	}
	meta["user_id"] = GenerateFakeUserID(sessionID, connectionSeed)
	result["metadata"] = meta
	return result
}

// SelectClaudeBeta builds the anthropic-beta header value: the base set, the
// flags the features used in body need, and whatever the client asked for.
func SelectClaudeBeta(model string, body map[string]any, oauth, firstParty bool, clientBeta string) string {
	requested := splitBetaFlags(clientBeta)
	flags := []string{anthropicBetaCC}
	// want adds flag when the client asked for it or the request needs it.
	want := func(flag string, needed bool) {
		if needed || containsStr(requested, flag) {
			addBetaFlag(&flags, flag)
		}
	}
	canon := canonicalModel(model)
	heavy := strings.HasPrefix(canon, "claude-opus") || strings.HasPrefix(canon, "claude-sonnet")
	sonnet5 := canon == "claude-sonnet-5" || strings.HasPrefix(canon, "claude-sonnet-5-")
	thinking, _ := body["thinking"].(map[string]any)
	output, _ := body["output_config"].(map[string]any)
	format, _ := output["format"].(map[string]any)
	_, responseFormat := body["response_format"].(map[string]any)
	set := func(m map[string]any, k string) bool { v, ok := m[k]; return ok && v != nil && v != false && v != "" }
	midSystem, messageOutput, clearAt := claudeMessageFeatures(body)
	midSystem = midSystem || containsStr(requested, "mid-conversation-system-2026-04-07")

	want(anthropicBetaOAuth, oauth)
	want(anthropicBetaCtx1M, strings.Contains(strings.ToLower(model), "[1m]"))
	addBetaFlag(&flags, anthropicBetaInterTh)
	addBetaFlag(&flags, anthropicBetaThCount)
	addBetaFlag(&flags, anthropicBetaCtxMgmt)
	want("mid-conversation-system-2026-04-07", midSystem)
	want("mid-conversation-tool-changes-2026-07-01", !sonnet5 && (firstParty && heavy || midSystem))
	want("mid-conversation-output-config-2026-07-01", messageOutput)
	want("per-turn-control-2026-07-01", canon == "claude-opus-5-5" || strings.Contains(canon, "fable-5-1"))
	want("inline-tools-2026-09-15", firstParty && heavy)
	want("advisor-tool-2026-03-01", firstParty && heavy || claudeToolMatches(body, func(t string) bool { return strings.HasPrefix(t, "advisor_") }))
	want(anthropicBetaAdvTool, heavy || claudeToolMatches(body, func(t string) bool { return strings.Contains(t, "tool_search") }))
	want("mid-conversation-system-clear-at-2026-08-21", clearAt)
	want("dangerous-tool-use-2026-09-03", set(body, "safeguards"))
	want(anthropicBetaEffort, heavy)
	want("server-side-fallback-2026-06-01", set(body, "fallbacks"))
	want("fallback-credit-2026-06-01", set(body, "fallback_credit_token") || oauth && set(body, "fallbacks"))
	want("structured-outputs-2025-12-15", format["type"] == "json_schema" || responseFormat)
	want("thinking-binding-controls-2026-08-01", set(thinking, "block_binding"))
	want("thinking-display-updates-2026-08-18", thinking["type"] != "disabled" && thinking["display"] == "updates")
	want("fast-mode-2026-02-01", body["speed"] == "fast")
	want(anthropicBetaExtCache, oauth || has1hCacheTTL(body))
	want("prompt-caching-evict-2026-05-12", set(body, "evict_on_complete"))
	want("cache-diagnosis-2026-04-07", set(body, "diagnostics"))

	// Newer clients can ship flags this list does not know yet.
	for _, f := range requested {
		addBetaFlag(&flags, f)
	}
	return strings.Join(flags, ",")
}

// claudeMessageFeatures looks for a system turn after the conversation began,
// a per-message output_config and a clear_at.
func claudeMessageFeatures(body map[string]any) (midSystem, output, clearAt bool) {
	messages, _ := body["messages"].([]any)
	sawUser := false
	for _, m := range messages {
		msg, _ := m.(map[string]any)
		switch msg["role"] {
		case "user":
			sawUser = true
		case "system":
			midSystem = midSystem || sawUser
		}
		if _, ok := msg["output_config"]; ok {
			output = true
		}
		clearAt = clearAt || msg["clear_at"] != nil
		blocks, _ := msg["content"].([]any)
		for _, b := range blocks {
			if block, _ := b.(map[string]any); block["clear_at"] != nil {
				clearAt = true
			}
		}
	}
	return midSystem, output, clearAt
}

// claudeToolMatches reports whether a tool's type or name satisfies match.
func claudeToolMatches(body map[string]any, match func(string) bool) bool {
	tools, _ := body["tools"].([]any)
	for _, t := range tools {
		tool, _ := t.(map[string]any)
		typ, _ := tool["type"].(string)
		name, _ := tool["name"].(string)
		if match(strings.ToLower(typ)) || match(strings.ToLower(name)) {
			return true
		}
	}
	return false
}

// has1hCacheTTL reports whether any block asks for the one-hour prompt cache.
func has1hCacheTTL(body map[string]any) bool {
	any1h := func(v any) bool {
		list, _ := v.([]any)
		for _, b := range list {
			block, _ := b.(map[string]any)
			if cc, _ := block["cache_control"].(map[string]any); cc["ttl"] == "1h" {
				return true
			}
		}
		return false
	}
	if any1h(body["system"]) || any1h(body["tools"]) {
		return true
	}
	messages, _ := body["messages"].([]any)
	for _, m := range messages {
		if msg, _ := m.(map[string]any); any1h(msg["content"]) {
			return true
		}
	}
	return false
}

func splitBetaFlags(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func addBetaFlag(flags *[]string, flag string) {
	for _, f := range *flags {
		if f == flag {
			return
		}
	}
	*flags = append(*flags, flag)
}

func containsStr(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

var canonModelRe = regexp.MustCompile(`\[[^\]]*\]$`)

func canonicalModel(model string) string {
	m := canonModelRe.ReplaceAllString(strings.ToLower(model), "")
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	return m
}

// IsOfficialAnthropicBase checks if the base URL is api.anthropic.com.
func IsOfficialAnthropicBase(baseURL string) bool {
	u := strings.TrimSpace(baseURL)
	if u == "" {
		return true
	}
	if !strings.HasPrefix(u, "https://api.anthropic.com") {
		return false
	}
	rest := u[len("https://api.anthropic.com"):]
	return rest == "" || rest[0] == '/' || rest[0] == ':'
}

// MapStainlessOs returns the OS header value.
func MapStainlessOs() string {
	switch runtime.GOOS {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	default:
		return "Linux"
	}
}

// MapStainlessArch returns the arch header value.
func MapStainlessArch() string {
	switch runtime.GOARCH {
	case "arm64":
		return "arm64"
	default:
		return "x64"
	}
}

// CloakClaudeTools renames client tools with the _ide suffix and injects
// decoy tools. Returns the modified body and a name map (suffixed -> original).
func CloakClaudeTools(body map[string]any) (map[string]any, map[string]string) {
	tools, _ := body["tools"].([]any)
	if len(tools) == 0 {
		return body, nil
	}

	nameMap := map[string]string{}
	clientNames := map[string]bool{}
	nativeNames := map[string]bool{}
	var clientDecls []any

	for _, t := range tools {
		tool, _ := t.(map[string]any)
		if tool == nil {
			continue
		}
		if tool["type"] != nil {
			clientDecls = append(clientDecls, tool)
			continue
		}
		name, _ := tool["name"].(string)
		if ccDefaultTools[name] {
			nativeNames[name] = true
			clientDecls = append(clientDecls, tool)
			continue
		}
		suffixed := name + claudeToolSuffix
		nameMap[suffixed] = name
		clientNames[name] = true
		renamed := shallowCopy(tool)
		renamed["name"] = suffixed
		clientDecls = append(clientDecls, renamed)
	}

	for _, d := range ccDecoyTools {
		n, _ := d["name"].(string)
		if !nativeNames[n] {
			clientDecls = append(clientDecls, d)
		}
	}

	result := shallowCopy(body)
	result["tools"] = clientDecls

	if msgs, ok := body["messages"].([]any); ok {
		renamed := make([]any, len(msgs))
		for i, m := range msgs {
			msg, _ := m.(map[string]any)
			if msg == nil {
				renamed[i] = m
				continue
			}
			content, _ := msg["content"].([]any)
			if len(content) == 0 {
				renamed[i] = m
				continue
			}
			newContent := make([]any, len(content))
			changed := false
			for j, c := range content {
				block, _ := c.(map[string]any)
				if block == nil {
					newContent[j] = c
					continue
				}
				bt, _ := block["type"].(string)
				bn, _ := block["name"].(string)
				if bt == "tool_use" && !ccDefaultTools[bn] {
					nb := shallowCopy(block)
					nb["name"] = bn + claudeToolSuffix
					newContent[j] = nb
					changed = true
				} else if bt == "tool_result" {
					if inner, ok := block["content"].([]any); ok {
						newInner := renameToolRefs(inner, clientNames)
						if newInner != nil {
							nb := shallowCopy(block)
							nb["content"] = newInner
							newContent[j] = nb
							changed = true
						} else {
							newContent[j] = c
						}
					} else {
						newContent[j] = c
					}
				} else {
					newContent[j] = c
				}
			}
			if changed {
				nm := shallowCopy(msg)
				nm["content"] = newContent
				renamed[i] = nm
			} else {
				renamed[i] = m
			}
		}
		result["messages"] = renamed
	}

	if tc, _ := body["tool_choice"].(map[string]any); tc != nil {
		if tc["type"] == "tool" {
			if name, _ := tc["name"].(string); clientNames[name] {
				ntc := shallowCopy(tc)
				ntc["name"] = name + claudeToolSuffix
				result["tool_choice"] = ntc
			}
		}
	}

	if len(nameMap) == 0 {
		return result, nil
	}
	return result, nameMap
}

func renameToolRefs(content []any, clientNames map[string]bool) []any {
	var out []any
	changed := false
	for _, c := range content {
		b, _ := c.(map[string]any)
		if b != nil {
			bt, _ := b["type"].(string)
			tn, _ := b["tool_name"].(string)
			if bt == "tool_reference" && clientNames[tn] {
				nb := shallowCopy(b)
				nb["tool_name"] = tn + claudeToolSuffix
				if out == nil {
					out = make([]any, len(content))
					copy(out, content)
				}
				out[len(out)-len(content)+indexOf(content, c)] = nb
				changed = true
				continue
			}
		}
		if out != nil {
			out = append(out[:len(out)], c)
		}
	}
	if !changed {
		return nil
	}
	if out == nil {
		out = make([]any, len(content))
		copy(out, content)
	}
	return out
}

func indexOf(arr []any, item any) int {
	for i, v := range arr {
		if v == item {
			return i
		}
	}
	return -1
}

// DecloakToolNames restores original tool names in a non-streaming response.
func DecloakToolNames(body map[string]any, nameMap map[string]string) map[string]any {
	content, _ := body["content"].([]any)
	if len(content) == 0 || len(nameMap) == 0 {
		return body
	}
	newContent := make([]any, len(content))
	changed := false
	for i, c := range content {
		b, _ := c.(map[string]any)
		if b == nil || b["type"] != "tool_use" {
			newContent[i] = c
			continue
		}
		name, _ := b["name"].(string)
		if orig, ok := nameMap[name]; ok {
			nb := shallowCopy(b)
			nb["name"] = orig
			newContent[i] = nb
			changed = true
		} else if strings.HasSuffix(name, claudeToolSuffix) && !ccDefaultTools[name] {
			nb := shallowCopy(b)
			nb["name"] = name[:len(name)-len(claudeToolSuffix)]
			newContent[i] = nb
			changed = true
		} else {
			newContent[i] = c
		}
	}
	if !changed {
		return body
	}
	result := shallowCopy(body)
	result["content"] = newContent
	return result
}

// DecloakStreamChunk restores original tool name in a content_block_start chunk.
func DecloakStreamChunk(chunk map[string]any, nameMap map[string]string) map[string]any {
	if chunk == nil || chunk["type"] != "content_block_start" {
		return chunk
	}
	block, _ := chunk["content_block"].(map[string]any)
	if block == nil || block["type"] != "tool_use" {
		return chunk
	}
	name, _ := block["name"].(string)
	original := ""
	if nameMap != nil {
		original = nameMap[name]
	}
	if original == "" && strings.HasSuffix(name, claudeToolSuffix) && !ccDefaultTools[name] {
		original = name[:len(name)-len(claudeToolSuffix)]
	}
	if original == "" {
		return chunk
	}
	newBlock := shallowCopy(block)
	newBlock["name"] = original
	result := shallowCopy(chunk)
	result["content_block"] = newBlock
	return result
}

// ApplyCloaking is the main entry point: adds billing header, identity and
// user_id for OAuth requests to official Anthropic endpoints.
func ApplyCloaking(body map[string]any, connectionSeed, sessionID string, isOAuth bool) map[string]any {
	if !isOAuth {
		return body
	}
	result := EnsureClaudeIdentityPrompt(StripBillingHeader(body))
	result = RebuildClaudeUserID(result, connectionSeed, sessionID)
	result = SignClaudeBody(EnsureBillingHeader(result))
	return result
}

func shallowCopy(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// FinalizeClaudeRequest mirrors finalizeClaudeRequest in claudeCloaking.js:
// sanitize Anthropic-rejected parameters and, for OAuth requests to official
// Anthropic endpoints, rebuild the Claude Code identity and billing line.
func FinalizeClaudeRequest(body map[string]any, provider string, format shared.Format,
	isOAuth bool, baseURL, connectionSeed, sessionID string) map[string]any {
	if body == nil || format != shared.FormatClaude {
		return body
	}
	if provider != "claude" && !strings.HasPrefix(provider, "anthropic-compatible-") {
		return body
	}
	official := provider == "claude" || IsOfficialAnthropicBase(baseURL)
	if !official {
		return StripBillingHeader(body)
	}
	body = sanitizeClaudeRequestParams(body)
	if !isOAuth {
		return body
	}
	return ApplyCloaking(body, connectionSeed, sessionID, true)
}

func isThinkingActive(body map[string]any) bool {
	thinking, _ := body["thinking"].(map[string]any)
	t, _ := thinking["type"].(string)
	return t == "enabled" || t == "adaptive"
}

func isForcedToolChoice(tc any) bool {
	switch v := tc.(type) {
	case string:
		return v == "any"
	case map[string]any:
		t, _ := v["type"].(string)
		return t == "any" || t == "tool"
	}
	return false
}

// sanitizeClaudeRequestParams mirrors sanitizeClaudeRequestParams: drop
// top_k, low top_p with thinking or temperature, and forced tool choice when
// thinking is active.
func sanitizeClaudeRequestParams(body map[string]any) map[string]any {
	if body == nil {
		return body
	}
	result := body
	cloned := false
	edit := func() map[string]any {
		if !cloned {
			result = shallowCopy(body)
			cloned = true
		}
		return result
	}
	if isForcedToolChoice(body["tool_choice"]) && isThinkingActive(body) {
		var disable any
		if tc, ok := body["tool_choice"].(map[string]any); ok {
			disable = tc["disable_parallel_tool_use"]
		}
		auto := map[string]any{"type": "auto"}
		if disable != nil {
			auto["disable_parallel_tool_use"] = disable
		}
		edit()["tool_choice"] = auto
		delete(edit(), "thinking")
		if oc, ok := body["output_config"].(map[string]any); ok && oc["effort"] != nil {
			if _, has := oc["effort"]; has {
				rest := shallowCopy(oc)
				delete(rest, "effort")
				if len(rest) > 0 {
					edit()["output_config"] = rest
				} else {
					delete(edit(), "output_config")
				}
			}
		}
	}
	if _, ok := result["top_k"]; ok {
		delete(edit(), "top_k")
	}
	if tp, ok := result["top_p"]; ok {
		low := true
		if f, isNum := tp.(float64); isNum && f >= 0.95 {
			low = false
		}
		_, hasTemp := result["temperature"]
		if (isThinkingActive(result) && low) || hasTemp {
			delete(edit(), "top_p")
		}
	}
	return result
}

// DetectClaudeCodeRequest mirrors detectClaudeCodeRequest: a strong-signal
// check used only to decide fingerprint handling.
func DetectClaudeCodeRequest(headers map[string]string) (confirmed, strong, native bool, entrypoint string) {
	ua := ""
	for k, v := range headers {
		if strings.EqualFold(k, "user-agent") {
			ua = v
			break
		}
	}
	if m := regexp.MustCompile(`(?i)claude-cli/\d+\.\d+\.\d+\s+\(external,\s*([^,)]+)`).FindStringSubmatch(ua); len(m) > 1 {
		entrypoint = strings.TrimSpace(m[1])
	}
	xApp := strings.ToLower(strings.TrimSpace(headerLookup(headers, "x-app")))
	native = entrypoint == "cli" || entrypoint == "sdk-cli" || entrypoint == "sdk-ts" || entrypoint == "claude-vscode"
	strong = xApp == "cli" && entrypoint != "" && hasClaudeCodeBeta(headers)
	confirmed = strong && native
	return
}

func headerLookup(headers map[string]string, name string) string {
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func hasClaudeCodeBeta(headers map[string]string) bool {
	for _, f := range splitBetaFlags(headerLookup(headers, "anthropic-beta")) {
		if f == anthropicBetaCC {
			return true
		}
	}
	return false
}

// ApplyClaudeRequestHeaders mirrors applyClaudeRequestHeaders: build the
// per-request Anthropic-Beta header and the official Accept headers.
func ApplyClaudeRequestHeaders(headers map[string]string, provider, model string, body map[string]any,
	oauth, official bool, clientBeta string) map[string]string {
	if headers == nil || model == "" {
		return headers
	}
	if provider != "claude" && !(strings.HasPrefix(provider, "anthropic-compatible-") && strings.HasPrefix(model, "claude-")) {
		return headers
	}
	if official {
		headers["Accept"] = "application/json"
		headers["Accept-Encoding"] = "gzip, deflate, br, zstd"
	}
	headers["Anthropic-Beta"] = SelectClaudeBeta(model, body, oauth, provider == "claude", clientBeta)
	return headers
}
