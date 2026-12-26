package upstream

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Port of three 9router utilities that together speak Cursor's wire protocol:
//
//	open-sse/utils/cursorChecksum.js  — the x-cursor-checksum "Jyh cipher" and
//	                                    the full Cursor IDE header set.
//	open-sse/utils/cursorProtobuf.js  — hand-rolled protobuf for the ConnectRPC
//	                                    ChatService and AgentService messages.
//	open-sse/utils/cursorSession.js   — Electron safeStorage secrets, the DPoP
//	                                    refresh token and Connect trailer errors.
//
// Cursor has no published schema: both sides are reverse-engineered field
// numbers, so every encoder below writes the fields in the original's order and
// nothing is normalised. The executor lives in cursor.go.

// ===================== protobuf primitives =====================

// Cursor's protobuf wire types (only these four appear in the schema).
const (
	cwVarint  = 0
	cwFixed64 = 1
	cwLen     = 2
	cwFixed32 = 5
)

// cpVarint mirrors encodeVarint. The original shifts with `>>>=`, so values are
// unsigned 32-bit; nothing in the schema needs more.
func cpVarint(value uint32) []byte {
	var out []byte
	for value >= 0x80 {
		out = append(out, byte(value&0x7f)|0x80)
		value >>= 7
	}
	return append(out, byte(value&0x7f))
}

func cpTag(fieldNum, wireType int) []byte {
	return cpVarint(uint32(fieldNum<<3) | uint32(wireType))
}

// cpBytes writes one length-delimited field (encodeField with WIRE_TYPE.LEN).
func cpBytes(fieldNum int, payload []byte) []byte {
	out := cpTag(fieldNum, cwLen)
	out = append(out, cpVarint(uint32(len(payload)))...)
	return append(out, payload...)
}

func cpString(fieldNum int, value string) []byte {
	return cpBytes(fieldNum, []byte(value))
}

// cpUint writes one varint field (encodeField with WIRE_TYPE.VARINT).
func cpUint(fieldNum int, value uint32) []byte {
	return append(cpTag(fieldNum, cwVarint), cpVarint(value)...)
}

// cpDouble writes one fixed64 field; the original writes a little-endian double
// there (encodeField's writeDoubleLE branch), which google.protobuf.Value needs.
func cpDouble(fieldNum int, value float64) []byte {
	out := cpTag(fieldNum, cwFixed64)
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], math.Float64bits(value))
	return append(out, buf[:]...)
}

func cpConcat(parts ...[]byte) []byte {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	out := make([]byte, 0, n)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// ===================== field numbers =====================

// StreamUnifiedChatRequest and friends (FIELD in cursorProtobuf.js). The
// UNKNOWN_* entries are fields whose meaning is not known but whose presence
// the server requires.
const (
	cfRequest = 1 // StreamUnifiedChatRequestWithTools.request

	cfMessages          = 1
	cfUnknown2          = 2
	cfInstruction       = 3
	cfUnknown4          = 4
	cfModel             = 5
	cfWebTool           = 8
	cfUnknown13         = 13
	cfCursorSetting     = 15
	cfUnknown19         = 19
	cfConversationID    = 23
	cfMetadata          = 26
	cfIsAgentic         = 27
	cfSupportedTools    = 29
	cfMessageIDs        = 30
	cfMcpTools          = 34
	cfLargeContext      = 35
	cfUnknown38         = 38
	cfUnifiedMode       = 46
	cfUnknown47         = 47
	cfDisableTools      = 48
	cfThinkingLevel     = 49
	cfUnknown51         = 51
	cfUnknown53         = 53
	cfUnifiedModeName   = 54
	cfMsgContent        = 1
	cfMsgRole           = 2
	cfMsgID             = 13
	cfMsgToolResults    = 18
	cfMsgIsAgentic      = 29
	cfMsgServerBubbleID = 32
	cfMsgUnifiedMode    = 47
	cfMsgSupportedTools = 51

	cfToolResultCallID      = 1
	cfToolResultName        = 2
	cfToolResultIndex       = 3
	cfToolResultRawArgs     = 5
	cfToolResultResult      = 8
	cfToolResultToolCall    = 11
	cfToolResultModelCallID = 12

	cfCV2RTool        = 1
	cfCV2RMcpResult   = 28
	cfCV2RCallID      = 35
	cfCV2RModelCallID = 48
	cfCV2RToolIndex   = 49

	cfMcpRSelectedTool = 1
	cfMcpRResult       = 2

	cfCV2CTool        = 1
	cfCV2CCallID      = 3
	cfCV2CName        = 9
	cfCV2CRawArgs     = 10
	cfCV2CMcpParams   = 27
	cfCV2CToolIndex   = 48
	cfCV2CModelCallID = 49

	cfModelName  = 1
	cfModelEmpty = 4

	cfInstructionText = 1

	cfSettingPath     = 1
	cfSettingUnknown3 = 3
	cfSettingUnknown6 = 6
	cfSettingUnknown8 = 8
	cfSettingUnknown9 = 9
	cfSetting6Field1  = 1
	cfSetting6Field2  = 2

	cfMetaPlatform  = 1
	cfMetaArch      = 2
	cfMetaVersion   = 3
	cfMetaCWD       = 4
	cfMetaTimestamp = 5

	cfMsgIDID      = 1
	cfMsgIDSummary = 2
	cfMsgIDRole    = 3

	cfMcpToolName   = 1
	cfMcpToolDesc   = 2
	cfMcpToolParams = 3
	cfMcpToolServer = 4

	// StreamUnifiedChatResponseWithTools.
	cfToolCall     = 1
	cfResponse     = 2
	cfToolID       = 3
	cfToolName     = 9
	cfToolRawArgs  = 10
	cfToolIsLast   = 11
	cfToolMcpParam = 27

	cfMcpToolsList   = 1
	cfMcpNestedName  = 1
	cfMcpNestedParam = 3

	cfResponseText = 1
	cfThinking     = 25
	cfThinkingText = 1
)

// Enumerations the request carries (ROLE / UNIFIED_MODE / THINKING_LEVEL /
// CLIENT_SIDE_TOOL_V2).
const (
	cursorRoleUser      = 1
	cursorRoleAssistant = 2

	cursorModeChat  = 1
	cursorModeAgent = 2

	cursorThinkingUnspecified = 0
	cursorThinkingMedium      = 1
	cursorThinkingHigh        = 2

	cursorToolMCP = 19
)

// ===================== tool name / id helpers =====================

// cursorFormatToolName mirrors formatToolName: Cursor only accepts MCP tool
// names, so every tool is announced as mcp_<server>_<tool>.
func cursorFormatToolName(name string) string {
	base := name
	if base == "" {
		base = "tool"
	}
	if strings.HasPrefix(base, "mcp__") {
		rest := base[len("mcp__"):]
		if idx := strings.Index(rest, "__"); idx >= 0 {
			server := rest[:idx]
			if server == "" {
				server = "custom"
			}
			toolName := rest[idx+2:]
			if toolName == "" {
				toolName = "tool"
			}
			return "mcp_" + server + "_" + toolName
		}
		if rest == "" {
			rest = "tool"
		}
		return "mcp_custom_" + rest
	}
	if strings.HasPrefix(base, "mcp_") {
		return base
	}
	return "mcp_custom_" + base
}

// cursorParseToolName mirrors parseToolName: split mcp_<server>_<tool> again.
func cursorParseToolName(formatted string) (server, selected string) {
	if !strings.HasPrefix(formatted, "mcp_") {
		if formatted == "" {
			return "custom", "tool"
		}
		return "custom", formatted
	}
	tail := formatted[len("mcp_"):]
	idx := strings.Index(tail, "_")
	if idx < 0 {
		if tail == "" {
			return "custom", "tool"
		}
		return "custom", tail
	}
	server, selected = tail[:idx], tail[idx+1:]
	if server == "" {
		server = "custom"
	}
	if selected == "" {
		selected = "tool"
	}
	return server, selected
}

// cursorParseToolID mirrors parseToolId: Cursor packs the model call id behind
// a "\nmc_" delimiter inside the tool call id.
func cursorParseToolID(id string) (toolCallID, modelCallID string) {
	const delim = "\nmc_"
	if idx := strings.Index(id, delim); idx >= 0 {
		return id[:idx], id[idx+len(delim):]
	}
	return id, ""
}

// ===================== request encoding =====================

// cursorEncodeMcpResult mirrors encodeMcpResult.
func cursorEncodeMcpResult(selectedTool, resultContent string) []byte {
	return cpConcat(
		cpString(cfMcpRSelectedTool, selectedTool),
		cpString(cfMcpRResult, resultContent),
	)
}

// cursorEncodeToolV2Result mirrors encodeClientSideToolV2Result.
func cursorEncodeToolV2Result(toolCallID, modelCallID, selectedTool, resultContent string, toolIndex uint32) []byte {
	out := cpConcat(
		cpUint(cfCV2RTool, cursorToolMCP),
		cpBytes(cfCV2RMcpResult, cursorEncodeMcpResult(selectedTool, resultContent)),
		cpString(cfCV2RCallID, toolCallID),
	)
	if modelCallID != "" {
		out = append(out, cpString(cfCV2RModelCallID, modelCallID)...)
	}
	if toolIndex == 0 {
		toolIndex = 1
	}
	return append(out, cpUint(cfCV2RToolIndex, toolIndex)...)
}

// cursorEncodeMcpParamsForCall mirrors encodeMcpParamsForCall.
func cursorEncodeMcpParamsForCall(toolName, rawArgs, serverName string) []byte {
	tool := cpConcat(
		cpString(cfMcpToolName, toolName),
		cpString(cfMcpToolParams, rawArgs),
		cpString(cfMcpToolServer, serverName),
	)
	return cpBytes(cfMcpToolsList, tool)
}

// cursorEncodeToolV2Call mirrors encodeClientSideToolV2Call.
func cursorEncodeToolV2Call(toolCallID, toolName, selectedTool, serverName, rawArgs, modelCallID string, toolIndex uint32) []byte {
	if toolIndex == 0 {
		toolIndex = 1
	}
	out := cpConcat(
		cpUint(cfCV2CTool, cursorToolMCP),
		cpBytes(cfCV2CMcpParams, cursorEncodeMcpParamsForCall(selectedTool, rawArgs, serverName)),
		cpString(cfCV2CCallID, toolCallID),
		cpString(cfCV2CName, toolName),
		cpString(cfCV2CRawArgs, rawArgs),
		cpUint(cfCV2CToolIndex, toolIndex),
	)
	if modelCallID != "" {
		out = append(out, cpString(cfCV2CModelCallID, modelCallID)...)
	}
	return out
}

// cursorToolIndex reads tool_index/index the way the original's `||` chain does:
// a missing or zero value becomes 1.
func cursorToolIndex(tr map[string]any) uint32 {
	for _, key := range []string{"tool_index", "index"} {
		if n, ok := jsNumber(tr[key]); ok && n != 0 {
			if n < 0 {
				return 1
			}
			return uint32(n)
		}
	}
	return 1
}

// CursorEncodeToolResult mirrors encodeToolResult: one
// ConversationMessage.ToolResult, which repeats the call next to its result.
func CursorEncodeToolResult(tr map[string]any) []byte {
	originalName := firstNonEmptyStr(jsString(tr["tool_name"]), jsString(tr["name"]))
	toolName := cursorFormatToolName(originalName)
	rawArgs := jsString(tr["raw_args"])
	if rawArgs == "" {
		rawArgs = "{}"
	}
	resultContent := firstNonEmptyStr(jsString(tr["result_content"]), jsString(tr["result"]))
	toolCallID, modelCallID := cursorParseToolID(jsString(tr["tool_call_id"]))
	toolIndex := cursorToolIndex(tr)
	serverName, selectedTool := cursorParseToolName(toolName)

	out := cpConcat(
		cpString(cfToolResultCallID, toolCallID),
		cpString(cfToolResultName, toolName),
		cpUint(cfToolResultIndex, toolIndex),
	)
	if modelCallID != "" {
		out = append(out, cpString(cfToolResultModelCallID, modelCallID)...)
	}
	out = append(out, cpString(cfToolResultRawArgs, rawArgs)...)
	out = append(out, cpBytes(cfToolResultResult,
		cursorEncodeToolV2Result(toolCallID, modelCallID, selectedTool, resultContent, toolIndex))...)
	return append(out, cpBytes(cfToolResultToolCall,
		cursorEncodeToolV2Call(toolCallID, toolName, selectedTool, serverName, rawArgs, modelCallID, toolIndex))...)
}

// CursorEncodeMessage mirrors encodeMessage. serverBubbleId is only written for
// the last assistant message in the original, so it stays a parameter.
func CursorEncodeMessage(content string, role uint32, messageID string, isLast, hasTools bool, toolResults []map[string]any, serverBubbleID string) []byte {
	out := cpConcat(
		cpString(cfMsgContent, content),
		cpUint(cfMsgRole, role),
		cpString(cfMsgID, messageID),
	)
	if serverBubbleID != "" {
		out = append(out, cpString(cfMsgServerBubbleID, serverBubbleID)...)
	}
	for _, tr := range toolResults {
		out = append(out, cpBytes(cfMsgToolResults, CursorEncodeToolResult(tr))...)
	}
	agentic := uint32(0)
	mode := uint32(cursorModeChat)
	if hasTools {
		agentic, mode = 1, cursorModeAgent
	}
	out = append(out, cpUint(cfMsgIsAgentic, agentic)...)
	out = append(out, cpUint(cfMsgUnifiedMode, mode)...)
	if isLast && hasTools {
		out = append(out, cpBytes(cfMsgSupportedTools, cpVarint(1))...)
	}
	return out
}

// cursorEncodeInstruction mirrors encodeInstruction: an empty text yields an
// empty Instruction body, not an empty field.
func cursorEncodeInstruction(text string) []byte {
	if text == "" {
		return nil
	}
	return cpString(cfInstructionText, text)
}

func cursorEncodeModel(modelName string) []byte {
	return cpConcat(cpString(cfModelName, modelName), cpBytes(cfModelEmpty, nil))
}

// cursorEncodeSetting mirrors encodeCursorSetting: a fixed CursorSetting the
// server expects from the IDE, backslash in the path included.
func cursorEncodeSetting() []byte {
	unknown6 := cpConcat(cpBytes(cfSetting6Field1, nil), cpBytes(cfSetting6Field2, nil))
	return cpConcat(
		cpString(cfSettingPath, `cursor\aisettings`),
		cpBytes(cfSettingUnknown3, nil),
		cpBytes(cfSettingUnknown6, unknown6),
		cpUint(cfSettingUnknown8, 1),
		cpUint(cfSettingUnknown9, 1),
	)
}

// CursorMetadata is the client fingerprint the original reads off `process`.
type CursorMetadata struct {
	Platform  string
	Arch      string
	Version   string
	CWD       string
	Timestamp string
}

// cursorRuntimeVersion stands in for Node's process.version. Go has no such
// string, so the original's own fallback value is sent.
const cursorRuntimeVersion = "v20.0.0"

// CurrentCursorMetadata fills CursorMetadata the way encodeMetadata does, with
// Go's runtime in place of Node's `process`.
func CurrentCursorMetadata(now time.Time) CursorMetadata {
	cwd, err := os.Getwd()
	if err != nil || cwd == "" {
		cwd = "/"
	}
	return CursorMetadata{
		Platform:  runtime.GOOS,
		Arch:      runtime.GOARCH,
		Version:   cursorRuntimeVersion,
		CWD:       cwd,
		Timestamp: now.UTC().Format("2006-01-02T15:04:05.000Z"),
	}
}

func cursorEncodeMetadata(m CursorMetadata) []byte {
	return cpConcat(
		cpString(cfMetaPlatform, m.Platform),
		cpString(cfMetaArch, m.Arch),
		cpString(cfMetaVersion, m.Version),
		cpString(cfMetaCWD, m.CWD),
		cpString(cfMetaTimestamp, m.Timestamp),
	)
}

func cursorEncodeMessageID(messageID string, role uint32, summaryID string) []byte {
	out := cpString(cfMsgIDID, messageID)
	if summaryID != "" {
		out = append(out, cpString(cfMsgIDSummary, summaryID)...)
	}
	return append(out, cpUint(cfMsgIDRole, role)...)
}

// cursorEncodeMcpTool mirrors encodeMcpTool: an OpenAI tool declaration becomes
// an MCPTool under the fixed "custom" server.
func cursorEncodeMcpTool(tool map[string]any) []byte {
	fn, _ := tool["function"].(map[string]any)
	toolName := firstNonEmptyStr(jsString(fn["name"]), jsString(tool["name"]))
	toolDesc := firstNonEmptyStr(jsString(fn["description"]), jsString(tool["description"]))
	schema, ok := fn["parameters"].(map[string]any)
	if !ok {
		schema, _ = tool["input_schema"].(map[string]any)
	}
	var out []byte
	if toolName != "" {
		out = append(out, cpString(cfMcpToolName, toolName)...)
	}
	if toolDesc != "" {
		out = append(out, cpString(cfMcpToolDesc, toolDesc)...)
	}
	if len(schema) > 0 {
		out = append(out, cpString(cfMcpToolParams, jsonStringify(schema))...)
	}
	return append(out, cpString(cfMcpToolServer, "custom")...)
}

// CursorRequestOptions carries everything encodeRequest reads from the ambient
// process or generates at random, so a request can be reproduced byte for byte.
type CursorRequestOptions struct {
	// MessageIDs is one uuid per normalised message, in order; a short slice is
	// filled out with fresh uuids.
	MessageIDs     []string
	ConversationID string
	Meta           CursorMetadata
}

// cursorNormalizeMessages mirrors the guardrail at the top of encodeRequest: an
// assistant message that carries both tool calls and tool results is split, so
// the protobuf encoder never sees both in one message.
func cursorNormalizeMessages(messages []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(messages))
	for i, msg := range messages {
		calls, _ := msg["tool_calls"].([]any)
		results := cursorToolResults(msg)
		if jsString(msg["role"]) != "assistant" || len(calls) == 0 || len(results) == 0 {
			out = append(out, msg)
			continue
		}
		stripped := map[string]any{}
		for k, v := range msg {
			stripped[k] = v
		}
		stripped["tool_results"] = []any{}
		out = append(out, stripped)

		// Skip the synthetic result message when the next one already repeats
		// exactly the same tool_call_ids.
		var next map[string]any
		if i+1 < len(messages) {
			next = messages[i+1]
		}
		nextResults := cursorToolResults(next)
		nextHasResults := next != nil && jsString(next["role"]) == "assistant" && len(nextResults) > 0
		current := map[string]bool{}
		for _, tr := range results {
			if id, ok := tr["tool_call_id"].(string); ok {
				current[id] = true
			}
		}
		nextIDs := map[string]bool{}
		for _, tr := range nextResults {
			if id, ok := tr["tool_call_id"].(string); ok {
				nextIDs[id] = true
			}
		}
		same := len(current) > 0 && len(current) == len(nextIDs)
		if same {
			for id := range current {
				if !nextIDs[id] {
					same = false
					break
				}
			}
		}
		if !(nextHasResults && same) {
			asAny := make([]any, 0, len(results))
			for _, tr := range results {
				asAny = append(asAny, tr)
			}
			out = append(out, map[string]any{"role": "assistant", "content": "", "tool_results": asAny})
		}
	}
	return out
}

// cursorToolResults reads msg.tool_results as a list of objects.
func cursorToolResults(msg map[string]any) []map[string]any {
	raw, _ := msg["tool_results"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// EncodeCursorRequest mirrors encodeRequest: the StreamUnifiedChatRequest body.
func EncodeCursorRequest(messages []map[string]any, modelName string, tools []map[string]any, reasoningEffort string, forceAgentMode bool, opts CursorRequestOptions) []byte {
	hasTools := len(tools) > 0
	isAgentic := hasTools || forceAgentMode
	normalized := cursorNormalizeMessages(messages)

	ids := make([]string, len(normalized))
	for i := range normalized {
		if i < len(opts.MessageIDs) && opts.MessageIDs[i] != "" {
			ids[i] = opts.MessageIDs[i]
		} else {
			ids[i] = randomUUID()
		}
	}
	roles := make([]uint32, len(normalized))
	for i, msg := range normalized {
		roles[i] = cursorRoleAssistant
		if jsString(msg["role"]) == "user" {
			roles[i] = cursorRoleUser
		}
	}

	thinkingLevel := uint32(cursorThinkingUnspecified)
	switch reasoningEffort {
	case "medium":
		thinkingLevel = cursorThinkingMedium
	case "high":
		thinkingLevel = cursorThinkingHigh
	}

	var out []byte
	for i, msg := range normalized {
		content, _ := msg["content"].(string)
		out = append(out, cpBytes(cfMessages, CursorEncodeMessage(content, roles[i], ids[i],
			i == len(normalized)-1, hasTools, cursorToolResults(msg), ""))...)
	}

	conversationID := opts.ConversationID
	if conversationID == "" {
		conversationID = randomUUID()
	}
	out = append(out, cpConcat(
		cpUint(cfUnknown2, 1),
		cpBytes(cfInstruction, cursorEncodeInstruction("")),
		cpUint(cfUnknown4, 1),
		cpBytes(cfModel, cursorEncodeModel(modelName)),
		cpString(cfWebTool, ""),
		cpUint(cfUnknown13, 1),
		cpBytes(cfCursorSetting, cursorEncodeSetting()),
		cpUint(cfUnknown19, 1),
		cpString(cfConversationID, conversationID),
		cpBytes(cfMetadata, cursorEncodeMetadata(opts.Meta)),
	)...)

	agentic := uint32(0)
	if isAgentic {
		agentic = 1
	}
	out = append(out, cpUint(cfIsAgentic, agentic)...)
	if isAgentic {
		out = append(out, cpBytes(cfSupportedTools, cpVarint(1))...)
	}
	for i := range normalized {
		out = append(out, cpBytes(cfMessageIDs, cursorEncodeMessageID(ids[i], roles[i], ""))...)
	}
	for _, tool := range tools {
		out = append(out, cpBytes(cfMcpTools, cursorEncodeMcpTool(tool))...)
	}

	mode := uint32(cursorModeChat)
	disable := uint32(1)
	modeName := "Ask"
	if isAgentic {
		mode, disable, modeName = cursorModeAgent, 0, "Agent"
	}
	return append(out, cpConcat(
		cpUint(cfLargeContext, 0),
		cpUint(cfUnknown38, 0),
		cpUint(cfUnifiedMode, mode),
		cpString(cfUnknown47, ""),
		cpUint(cfDisableTools, disable),
		cpUint(cfThinkingLevel, thinkingLevel),
		cpUint(cfUnknown51, 0),
		cpUint(cfUnknown53, 1),
		cpString(cfUnifiedModeName, modeName),
	)...)
}

// BuildCursorChatRequest mirrors buildChatRequest.
func BuildCursorChatRequest(messages []map[string]any, modelName string, tools []map[string]any, reasoningEffort string, forceAgentMode bool, opts CursorRequestOptions) []byte {
	return cpBytes(cfRequest, EncodeCursorRequest(messages, modelName, tools, reasoningEffort, forceAgentMode, opts))
}

// BuildCursorToolResultRequest mirrors buildToolResultRequest: a tool result
// sent as its own request frame (field 2), with no tool_index — the Rust client
// this was derived from leaves it unset there.
func BuildCursorToolResultRequest(tr map[string]any) []byte {
	toolCallID, modelCallID := cursorParseToolID(jsString(tr["tool_call_id"]))
	rawName := jsString(tr["tool_name"])
	resultContent := jsString(tr["result_content"])
	selectedTool := rawName
	switch {
	case strings.HasPrefix(rawName, "mcp_custom_"):
		selectedTool = rawName[len("mcp_custom_"):]
	case strings.HasPrefix(rawName, "mcp_"):
		selectedTool = rawName[4:]
	}
	body := cpConcat(
		cpUint(cfCV2RTool, cursorToolMCP),
		cpBytes(cfCV2RMcpResult, cursorEncodeMcpResult(selectedTool, resultContent)),
		cpString(cfCV2RCallID, toolCallID),
	)
	if modelCallID != "" {
		body = append(body, cpString(cfCV2RModelCallID, modelCallID)...)
	}
	return cpBytes(2, body)
}

// WrapConnectRPCFrame mirrors wrapConnectRPCFrame: the 5-byte Connect envelope
// (flags + big-endian length). Cursor rejects compressed requests, so only the
// uncompressed form is produced.
func WrapConnectRPCFrame(payload []byte) []byte {
	frame := make([]byte, 5+len(payload))
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload)))
	copy(frame[5:], payload)
	return frame
}

// GenerateCursorBody mirrors generateCursorBody.
func GenerateCursorBody(messages []map[string]any, modelName string, tools []map[string]any, reasoningEffort string, forceAgentMode bool, opts CursorRequestOptions) []byte {
	return WrapConnectRPCFrame(BuildCursorChatRequest(messages, modelName, tools, reasoningEffort, forceAgentMode, opts))
}

// ===================== protobuf decoding =====================

// cpReadVarint mirrors decodeVarint, 32-bit arithmetic and all: the original
// accumulates into a JS number with `|=`, so results wrap at 32 bits.
func cpReadVarint(buf []byte, offset int) (uint32, int) {
	var result uint32
	var shift uint
	for offset < len(buf) {
		b := buf[offset]
		offset++
		result |= uint32(b&0x7f) << shift
		if b&0x80 == 0 {
			break
		}
		shift += 7
	}
	return result, offset
}

// cpFieldValue is one decoded field occurrence; Varint holds wire type 0 and
// Bytes holds the payload of every other wire type.
type cpFieldValue struct {
	WireType int
	Varint   uint32
	Bytes    []byte
}

// cpDecodeMessage mirrors decodeMessage: every field occurrence, by number.
func cpDecodeMessage(data []byte) map[int][]cpFieldValue {
	fields := map[int][]cpFieldValue{}
	pos := 0
	for pos < len(data) {
		tag, next := cpReadVarint(data, pos)
		if next == pos {
			break
		}
		fieldNum, wireType := int(tag>>3), int(tag&0x07)
		pos = next
		v := cpFieldValue{WireType: wireType}
		switch wireType {
		case cwVarint:
			v.Varint, pos = cpReadVarint(data, pos)
		case cwLen:
			length, p2 := cpReadVarint(data, pos)
			end := p2 + int(length)
			if end > len(data) || end < p2 {
				end = len(data)
			}
			v.Bytes = data[p2:end]
			pos = end
		case cwFixed64:
			end := min(pos+8, len(data))
			v.Bytes = data[pos:end]
			pos += 8
		case cwFixed32:
			end := min(pos+4, len(data))
			v.Bytes = data[pos:end]
			pos += 4
		default:
			// The original stores a null value and keeps scanning from the same
			// offset, which ends the loop on the next iteration.
			return fields
		}
		fields[fieldNum] = append(fields[fieldNum], v)
	}
	return fields
}

func cpFirst(fields map[int][]cpFieldValue, num int) (cpFieldValue, bool) {
	v, ok := fields[num]
	if !ok || len(v) == 0 {
		return cpFieldValue{}, false
	}
	return v[0], true
}

func cpFirstString(fields map[int][]cpFieldValue, num int) string {
	if v, ok := cpFirst(fields, num); ok {
		return string(v.Bytes)
	}
	return ""
}

// CursorFrame is one parsed Connect envelope.
type CursorFrame struct {
	Flags    byte
	Length   int
	Payload  []byte
	Consumed int
}

// ParseConnectRPCFrame mirrors parseConnectRPCFrame: nil until a whole frame is
// buffered, gzip payloads inflated in place.
func ParseConnectRPCFrame(buf []byte) *CursorFrame {
	if len(buf) < 5 {
		return nil
	}
	flags := buf[0]
	length := int(binary.BigEndian.Uint32(buf[1:5]))
	if length < 0 || len(buf) < 5+length {
		return nil
	}
	payload := buf[5 : 5+length]
	if flags == 0x01 {
		if inflated, err := gunzip(payload); err == nil {
			payload = inflated
		}
	}
	return &CursorFrame{Flags: flags, Length: length, Payload: payload, Consumed: 5 + length}
}

// CursorToolCall is one tool call decoded out of a response frame.
type CursorToolCall struct {
	ID        string
	Name      string
	Arguments string
	IsLast    bool
}

// CursorResponsePart is what one response frame carries.
type CursorResponsePart struct {
	Text     string
	Thinking string
	ToolCall *CursorToolCall
}

// cursorExtractToolCall mirrors extractToolCall: the real tool name and
// arguments live in the nested MCPParams, with raw_args as the fallback.
func cursorExtractToolCall(data []byte) *CursorToolCall {
	toolCall := cpDecodeMessage(data)
	var id, name, rawArgs string
	isLast := false

	if v, ok := cpFirst(toolCall, cfToolID); ok {
		// Cursor returns a multi-line id; only the first line is the call id.
		id = strings.SplitN(string(v.Bytes), "\n", 2)[0]
	}
	if v, ok := cpFirst(toolCall, cfToolName); ok {
		name = string(v.Bytes)
	}
	if v, ok := cpFirst(toolCall, cfToolIsLast); ok {
		isLast = v.Varint != 0
	}
	if v, ok := cpFirst(toolCall, cfToolMcpParam); ok {
		mcpParams := cpDecodeMessage(v.Bytes)
		if list, ok := cpFirst(mcpParams, cfMcpToolsList); ok {
			tool := cpDecodeMessage(list.Bytes)
			if n, ok := cpFirst(tool, cfMcpNestedName); ok {
				name = string(n.Bytes)
			}
			if p, ok := cpFirst(tool, cfMcpNestedParam); ok {
				rawArgs = string(p.Bytes)
			}
		}
	}
	if rawArgs == "" {
		if v, ok := cpFirst(toolCall, cfToolRawArgs); ok {
			rawArgs = string(v.Bytes)
		}
	}
	if id == "" || name == "" {
		return nil
	}
	if rawArgs == "" {
		rawArgs = "{}"
	}
	return &CursorToolCall{ID: id, Name: name, Arguments: rawArgs, IsLast: isLast}
}

// ExtractTextFromCursorResponse mirrors extractTextFromResponse: field 1 is a
// tool call, field 2 the text/thinking response. A frame that decodes to
// neither yields an empty part, as in the original.
func ExtractTextFromCursorResponse(payload []byte) CursorResponsePart {
	fields := cpDecodeMessage(payload)
	if v, ok := cpFirst(fields, cfToolCall); ok {
		if tc := cursorExtractToolCall(v.Bytes); tc != nil {
			return CursorResponsePart{ToolCall: tc}
		}
	}
	if v, ok := cpFirst(fields, cfResponse); ok {
		nested := cpDecodeMessage(v.Bytes)
		var text, thinking string
		if t, ok := cpFirst(nested, cfResponseText); ok {
			text = string(t.Bytes)
		}
		if t, ok := cpFirst(nested, cfThinking); ok {
			if msg := cpDecodeMessage(t.Bytes); true {
				if tt, ok := cpFirst(msg, cfThinkingText); ok {
					thinking = string(tt.Bytes)
				}
			}
		}
		if text != "" || thinking != "" {
			return CursorResponsePart{Text: text, Thinking: thinking}
		}
	}
	return CursorResponsePart{}
}

// ===================== AgentService: google.protobuf.Value + MCP =====================

// google.protobuf.Value / Struct / ListValue field numbers, plus the
// agent.v1 MCP messages (the AGENT SERVICE block of cursorProtobuf.js).
const (
	pbValueNull   = 1
	pbValueNumber = 2
	pbValueString = 3
	pbValueBool   = 4
	pbValueStruct = 5
	pbValueList   = 6

	pbStructFields = 1
	pbMapKey       = 1
	pbMapValue     = 2
	pbListValues   = 1

	mtdName        = 1
	mtdDescription = 2
	mtdInputSchema = 3
	mtdProvider    = 4
	mtdToolName    = 5

	mcpToolsTool = 1

	mcpArgsName     = 1
	mcpArgsEntry    = 2
	mcpArgsCallID   = 3
	mcpArgsToolName = 5

	mcrSuccess      = 1
	mcrError        = 2
	mcrToolNotFound = 5
	mcsContent      = 1
	mcsIsError      = 2
	mccText         = 1
	mccImage        = 2
	mtcText         = 1
	micData         = 1
	micMime         = 2
	merMessage      = 1
	tnfName         = 1
)

// EncodeAgentValue mirrors encodeAgentValue: a JSON value as the body of a
// google.protobuf.Value oneof (no outer tag).
//
// Object members keep JavaScript's insertion order in the original. A Go map
// has no order, so members are written sorted by key; the server reads a Struct
// as a map, and only the agent tool schema travels this way.
func EncodeAgentValue(value any) []byte {
	switch v := value.(type) {
	case nil:
		return cpUint(pbValueNull, 0)
	case bool:
		if v {
			return cpUint(pbValueBool, 1)
		}
		return cpUint(pbValueBool, 0)
	case float64:
		return cpDouble(pbValueNumber, v)
	case int:
		return cpDouble(pbValueNumber, float64(v))
	case json.Number:
		f, _ := v.Float64()
		return cpDouble(pbValueNumber, f)
	case string:
		return cpString(pbValueString, v)
	case []any:
		var items []byte
		for _, item := range v {
			items = append(items, cpBytes(pbListValues, EncodeAgentValue(item))...)
		}
		return cpBytes(pbValueList, items)
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var entries []byte
		for _, k := range keys {
			entries = append(entries, cpBytes(pbStructFields, cpConcat(
				cpString(pbMapKey, k),
				cpBytes(pbMapValue, EncodeAgentValue(v[k])),
			))...)
		}
		return cpBytes(pbValueStruct, entries)
	default:
		return cpString(pbValueString, fmt.Sprint(v))
	}
}

// DecodeAgentValue mirrors decodeAgentValue.
func DecodeAgentValue(data []byte) any {
	fields := cpDecodeMessage(data)
	if _, ok := fields[pbValueNull]; ok {
		return nil
	}
	if v, ok := cpFirst(fields, pbValueBool); ok {
		return v.Varint != 0
	}
	if v, ok := cpFirst(fields, pbValueNumber); ok {
		if len(v.Bytes) >= 8 {
			return math.Float64frombits(binary.LittleEndian.Uint64(v.Bytes[:8]))
		}
		return float64(0)
	}
	if v, ok := cpFirst(fields, pbValueString); ok {
		return string(v.Bytes)
	}
	if v, ok := cpFirst(fields, pbValueStruct); ok {
		result := map[string]any{}
		for _, entry := range cpDecodeMessage(v.Bytes)[pbStructFields] {
			pair := cpDecodeMessage(entry.Bytes)
			key := cpFirstString(pair, pbMapKey)
			if key == "" {
				continue
			}
			val, _ := cpFirst(pair, pbMapValue)
			result[key] = DecodeAgentValue(val.Bytes)
		}
		return result
	}
	if v, ok := cpFirst(fields, pbValueList); ok {
		out := []any{}
		for _, item := range cpDecodeMessage(v.Bytes)[pbListValues] {
			out = append(out, DecodeAgentValue(item.Bytes))
		}
		return out
	}
	return nil
}

// EncodeMcpToolDefinition mirrors encodeMcpToolDefinition. The provider string
// is the gateway's own name in the original and is kept.
func EncodeMcpToolDefinition(tool map[string]any) []byte {
	fn, _ := tool["function"].(map[string]any)
	if fn == nil {
		fn = tool
	}
	name := firstNonEmptyStr(jsString(fn["name"]), jsString(tool["name"]))
	description := firstNonEmptyStr(jsString(fn["description"]), jsString(tool["description"]))
	var schema any
	for _, src := range []any{fn["parameters"], tool["parameters"], tool["inputSchema"], tool["input_schema"]} {
		if m, ok := src.(map[string]any); ok {
			schema = m
			break
		}
	}
	if schema == nil {
		schema = map[string]any{}
	}
	return cpConcat(
		cpString(mtdName, name),
		cpString(mtdDescription, description),
		cpBytes(mtdInputSchema, EncodeAgentValue(schema)),
		cpString(mtdProvider, "9router"),
		cpString(mtdToolName, name),
	)
}

// EncodeMcpTools mirrors encodeMcpTools: AgentRunRequest.mcp_tools.
func EncodeMcpTools(tools []map[string]any) []byte {
	if len(tools) == 0 {
		return nil
	}
	var out []byte
	for _, tool := range tools {
		out = append(out, cpBytes(mcpToolsTool, EncodeMcpToolDefinition(tool))...)
	}
	return out
}

// CursorMcpArgs is a decoded agent.v1.McpArgs.
type CursorMcpArgs struct {
	Name       string
	ToolCallID string
	ToolName   string
	Args       map[string]any
}

// DecodeMcpArgs mirrors decodeMcpArgs.
func DecodeMcpArgs(data []byte) CursorMcpArgs {
	msg := cpDecodeMessage(data)
	args := map[string]any{}
	for _, entry := range msg[mcpArgsEntry] {
		pair := cpDecodeMessage(entry.Bytes)
		key := cpFirstString(pair, pbMapKey)
		if key == "" {
			continue
		}
		val, _ := cpFirst(pair, pbMapValue)
		args[key] = DecodeAgentValue(val.Bytes)
	}
	return CursorMcpArgs{
		Name:       cpFirstString(msg, mcpArgsName),
		ToolCallID: cpFirstString(msg, mcpArgsCallID),
		ToolName:   cpFirstString(msg, mcpArgsToolName),
		Args:       args,
	}
}

// EncodeMcpResultSuccess mirrors encodeMcpResultSuccess.
func EncodeMcpResultSuccess(textItems []string, isError bool) []byte {
	var success []byte
	for _, text := range textItems {
		success = append(success, cpBytes(mcsContent,
			cpBytes(mccText, cpString(mtcText, text)))...)
	}
	flag := uint32(0)
	if isError {
		flag = 1
	}
	success = append(success, cpUint(mcsIsError, flag)...)
	return cpBytes(mcrSuccess, success)
}

// EncodeMcpResultImage mirrors encodeMcpImageItem's content item.
func EncodeMcpResultImage(data []byte, mimeType string) []byte {
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return cpBytes(mcsContent, cpBytes(mccImage, cpConcat(
		cpBytes(micData, data),
		cpString(micMime, mimeType),
	)))
}

// EncodeMcpResultError mirrors encodeMcpResultError.
func EncodeMcpResultError(message string) []byte {
	return cpBytes(mcrError, cpString(merMessage, message))
}

// EncodeMcpResultToolNotFound mirrors encodeMcpResultToolNotFound.
func EncodeMcpResultToolNotFound(name string) []byte {
	return cpBytes(mcrToolNotFound, cpString(tnfName, name))
}

// ===================== checksum and headers =====================

// Cursor IDE build the headers impersonate (cursorChecksum.js).
const (
	CursorClientVersion = "3.12.17"
	CursorClientCommit  = "0fb762053c34788bb7760d5673f8a6d4c8589d50"
	CursorClientType    = "ide"
)

// cursorChecksumAlphabet is the URL-safe base64 alphabet the checksum encoder
// spells out by hand; padding is never written.
const cursorChecksumAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

// GenerateHashed64Hex mirrors generateHashed64Hex.
func GenerateHashed64Hex(input, salt string) string {
	sum := sha256.Sum256([]byte(input + salt))
	return hex.EncodeToString(sum[:])
}

// uuidV5 is uuid's v5 (SHA-1, RFC 4122) for generateSessionId.
func uuidV5(name string, namespace string) string {
	ns, err := parseUUID(namespace)
	if err != nil {
		return ""
	}
	h := sha1.New()
	h.Write(ns)
	h.Write([]byte(name))
	sum := h.Sum(nil)[:16]
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

func parseUUID(s string) ([]byte, error) {
	clean := strings.ReplaceAll(s, "-", "")
	if len(clean) != 32 {
		return nil, errors.New("invalid uuid")
	}
	return hex.DecodeString(clean)
}

// uuidDNSNamespace is uuid's uuidv5.DNS.
const uuidDNSNamespace = "6ba7b810-9dad-11d1-80b4-00c04fd430c8"

// GenerateCursorSessionID mirrors generateSessionId.
func GenerateCursorSessionID(authToken string) string {
	return uuidV5(authToken, uuidDNSNamespace)
}

// GenerateCursorChecksum mirrors generateCursorChecksum (the "Jyh cipher").
//
// The timestamp is Date.now()/1e6 — about 1.8 million today, so it fits in the
// 32 bits JavaScript's `>>` works in. That matters: the original asks for
// `timestamp >> 40` and `>> 32`, and a JS shift count is taken mod 32, so those
// two bytes are really `>> 8` and `>> 0`. The byte array it builds is therefore
// not the big-endian timestamp the comment claims, and the quirk is reproduced
// here because the server checks the result.
func GenerateCursorChecksum(machineID string, nowMs int64) string {
	t := uint32(nowMs / 1000000)
	byteArray := []byte{
		byte(t >> 8), byte(t), byte(t >> 24), byte(t >> 16), byte(t >> 8), byte(t),
	}
	key := byte(165)
	for i := range byteArray {
		byteArray[i] = (byteArray[i] ^ key) + byte(i%256)
		key = byteArray[i]
	}

	var encoded strings.Builder
	for i := 0; i < len(byteArray); i += 3 {
		a := byteArray[i]
		var b, c byte
		if i+1 < len(byteArray) {
			b = byteArray[i+1]
		}
		if i+2 < len(byteArray) {
			c = byteArray[i+2]
		}
		encoded.WriteByte(cursorChecksumAlphabet[a>>2])
		encoded.WriteByte(cursorChecksumAlphabet[((a&3)<<4)|(b>>4)])
		if i+1 < len(byteArray) {
			encoded.WriteByte(cursorChecksumAlphabet[((b&15)<<2)|(c>>6)])
		}
		if i+2 < len(byteArray) {
			encoded.WriteByte(cursorChecksumAlphabet[c&63])
		}
	}
	return encoded.String() + machineID
}

// cursorClientOS mirrors the process.platform switch in buildCursorHeaders.
func cursorClientOS() string {
	switch runtime.GOOS {
	case "windows":
		return "windows"
	case "darwin":
		return "macos"
	default:
		return "linux"
	}
}

// cursorClientArch mirrors the process.arch switch (only arm64 is renamed).
func cursorClientArch() string {
	if runtime.GOARCH == "arm64" {
		return "aarch64"
	}
	return "x64"
}

// cursorTimezone stands in for Intl.DateTimeFormat().resolvedOptions().timeZone.
func cursorTimezone() string {
	if tz := strings.TrimSpace(os.Getenv("TZ")); tz != "" {
		return tz
	}
	if name, _ := time.Now().Zone(); name == "UTC" {
		return "UTC"
	}
	if link, err := os.Readlink("/etc/localtime"); err == nil {
		if idx := strings.Index(link, "zoneinfo/"); idx >= 0 {
			return link[idx+len("zoneinfo/"):]
		}
	}
	return "UTC"
}

// CursorHeaderOptions pins the values buildCursorHeaders draws from the clock
// and the random generator, so the header set can be reproduced in a test.
type CursorHeaderOptions struct {
	NowMs     int64
	TraceID   string
	ConfigVer string
	RequestID string
	OS        string
	Arch      string
	Timezone  string
}

// ErrCursorSecretEncrypted is the refusal buildCursorHeaders throws when the
// stored access token is still an Electron safeStorage blob.
var ErrCursorSecretEncrypted = errors.New("Cursor access token is still encrypted at rest (cursor-safe-storage). Import the decrypted session.")

// BuildCursorHeaders mirrors buildCursorHeaders. A missing machine id is
// derived from the token, as in the original.
func BuildCursorHeaders(accessToken, machineID string, ghostMode bool, opts CursorHeaderOptions) (map[string]string, error) {
	if IsEncryptedCursorSecret(accessToken) {
		return nil, ErrCursorSecretEncrypted
	}
	cleanToken := accessToken
	if idx := strings.Index(accessToken, "::"); idx >= 0 {
		cleanToken = accessToken[idx+2:]
	}
	effectiveMachineID := machineID
	if effectiveMachineID == "" {
		effectiveMachineID = GenerateHashed64Hex(cleanToken, "machineId")
	}
	if opts.NowMs == 0 {
		opts.NowMs = time.Now().UnixMilli()
	}
	if opts.TraceID == "" {
		opts.TraceID = randomUUID()
	}
	if opts.ConfigVer == "" {
		opts.ConfigVer = randomUUID()
	}
	if opts.RequestID == "" {
		opts.RequestID = randomUUID()
	}
	if opts.OS == "" {
		opts.OS = cursorClientOS()
	}
	if opts.Arch == "" {
		opts.Arch = cursorClientArch()
	}
	if opts.Timezone == "" {
		opts.Timezone = cursorTimezone()
	}
	ghost := "false"
	if ghostMode {
		ghost = "true"
	}
	return map[string]string{
		"authorization":               "Bearer " + cleanToken,
		"connect-accept-encoding":     "gzip",
		"connect-protocol-version":    "1",
		"content-type":                "application/connect+proto",
		"user-agent":                  "connect-es/1.6.1",
		"x-amzn-trace-id":             "Root=" + opts.TraceID,
		"x-client-key":                GenerateHashed64Hex(cleanToken, ""),
		"x-cursor-checksum":           GenerateCursorChecksum(effectiveMachineID, opts.NowMs),
		"x-cursor-client-version":     CursorClientVersion,
		"x-cursor-client-commit":      CursorClientCommit,
		"x-cursor-client-type":        CursorClientType,
		"x-cursor-client-os":          opts.OS,
		"x-cursor-client-arch":        opts.Arch,
		"x-cursor-client-device-type": "desktop",
		"x-cursor-config-version":     opts.ConfigVer,
		"x-cursor-timezone":           opts.Timezone,
		"x-ghost-mode":                ghost,
		"x-request-id":                opts.RequestID,
		"x-session-id":                GenerateCursorSessionID(cleanToken),
	}, nil
}

// ===================== stored session (cursorSession.js) =====================

// Cursor 3.34 keeps the IDE login in Electron safeStorage and binds the refresh
// token to a P-256 DPoP key; AgentService calls still use a plain bearer JWT.
const (
	CursorSafeStoragePrefix     = "cursor-safe-storage:v1:"
	CursorSessionRefreshPrefix  = "session_rt_"
	CursorTokenURL              = "https://api2.cursor.sh/oauth/token"
	cursorSafeStorageSalt       = "saltysalt"
	cursorSafeStorageIterations = 1003
	cursorRefreshLeadMs         = 60 * 1000
)

// IsEncryptedCursorSecret mirrors isEncryptedCursorSecret.
func IsEncryptedCursorSecret(value string) bool {
	return strings.HasPrefix(value, CursorSafeStoragePrefix)
}

// cursorSafeStorageKey mirrors safeStorageKey: PBKDF2-SHA1, Chromium's
// "saltysalt" with 1003 iterations and a 16-byte key.
func cursorSafeStorageKey(password string) []byte {
	return pbkdf2SHA1([]byte(password), []byte(cursorSafeStorageSalt), cursorSafeStorageIterations, 16)
}

// pbkdf2SHA1 is PBKDF2-HMAC-SHA1 (RFC 2898); only one block is ever needed for
// the 16-byte AES-128 key, but the general loop is cheap.
func pbkdf2SHA1(password, salt []byte, iterations, keyLen int) []byte {
	prf := hmac.New(sha1.New, password)
	hashLen := prf.Size()
	blocks := (keyLen + hashLen - 1) / hashLen
	out := make([]byte, 0, blocks*hashLen)
	buf := make([]byte, 4)
	for block := 1; block <= blocks; block++ {
		prf.Reset()
		prf.Write(salt)
		binary.BigEndian.PutUint32(buf, uint32(block))
		prf.Write(buf)
		u := prf.Sum(nil)
		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iterations; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

// cursorSafeStorageIV is Electron's all-spaces IV (Buffer.alloc(16, 0x20)).
func cursorSafeStorageIV() []byte { return bytes.Repeat([]byte{0x20}, aes.BlockSize) }

// EncryptCursorSafeStorage mirrors encryptCursorSafeStorage.
func EncryptCursorSafeStorage(plaintext, password string) (string, error) {
	block, err := aes.NewCipher(cursorSafeStorageKey(password))
	if err != nil {
		return "", err
	}
	data := pkcs7Pad([]byte(plaintext), aes.BlockSize)
	out := make([]byte, len(data))
	cipher.NewCBCEncrypter(block, cursorSafeStorageIV()).CryptBlocks(out, data)
	return CursorSafeStoragePrefix + base64.StdEncoding.EncodeToString(append([]byte("v10"), out...)), nil
}

// DecryptElectronSafeStorage mirrors decryptElectronSafeStorage.
func DecryptElectronSafeStorage(blob []byte, password string) (string, error) {
	if len(blob) < 3 {
		return "", errors.New("Cursor safe-storage value is not an Electron secret")
	}
	switch string(blob[:3]) {
	case "v10", "v11":
	default:
		return "", errors.New("Cursor safe-storage value is not an Electron secret")
	}
	body := blob[3:]
	if len(body) == 0 || len(body)%aes.BlockSize != 0 {
		return "", errors.New("Cursor safe-storage ciphertext is not block aligned")
	}
	block, err := aes.NewCipher(cursorSafeStorageKey(password))
	if err != nil {
		return "", err
	}
	out := make([]byte, len(body))
	cipher.NewCBCDecrypter(block, cursorSafeStorageIV()).CryptBlocks(out, body)
	return string(pkcs7Unpad(out)), nil
}

// DecryptCursorSafeStorage mirrors decryptCursorSafeStorage.
func DecryptCursorSafeStorage(wrapped, password string) (string, error) {
	if !IsEncryptedCursorSecret(wrapped) {
		return "", errors.New("Cursor secret is not a cursor-safe-storage value")
	}
	blob, err := base64.StdEncoding.DecodeString(wrapped[len(CursorSafeStoragePrefix):])
	if err != nil {
		return "", err
	}
	return DecryptElectronSafeStorage(blob, password)
}

func pkcs7Pad(data []byte, size int) []byte {
	pad := size - len(data)%size
	return append(data, bytes.Repeat([]byte{byte(pad)}, pad)...)
}

func pkcs7Unpad(data []byte) []byte {
	if len(data) == 0 {
		return data
	}
	pad := int(data[len(data)-1])
	if pad == 0 || pad > len(data) {
		return data
	}
	return data[:len(data)-pad]
}

// CursorAccessTokenExpiresAtMs mirrors cursorAccessTokenExpiresAtMs: the `exp`
// claim of the bearer JWT, in milliseconds; 0 when it has none.
func CursorAccessTokenExpiresAtMs(token string) int64 {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return 0
	}
	var payload struct {
		Exp *float64 `json:"exp"`
	}
	if json.Unmarshal(raw, &payload) != nil || payload.Exp == nil {
		return 0
	}
	return int64(*payload.Exp) * 1000
}

// CursorCredentials is the stored connection as the session helpers read it.
type CursorCredentials struct {
	AccessToken  string
	RefreshToken string
	DpopJwk      map[string]any
	// ExpiresAtMs is the connection's own expiry, used when the access token
	// carries no `exp` claim.
	ExpiresAtMs int64
}

// CursorSessionNeedsRefresh mirrors cursorSessionNeedsRefresh: only a DPoP-bound
// session_rt_ refresh token can be refreshed, and only within the lead window.
func CursorSessionNeedsRefresh(c CursorCredentials, nowMs int64) bool {
	if !strings.HasPrefix(c.RefreshToken, CursorSessionRefreshPrefix) || !isCursorDpopJwk(c.DpopJwk) {
		return false
	}
	exp := CursorAccessTokenExpiresAtMs(c.AccessToken)
	if exp == 0 {
		exp = c.ExpiresAtMs
	}
	if exp == 0 {
		return false
	}
	return exp-nowMs <= cursorRefreshLeadMs
}

// isCursorDpopJwk mirrors isDpopPrivateJwk: a P-256 EC private key.
func isCursorDpopJwk(v map[string]any) bool {
	if v == nil {
		return false
	}
	return jsString(v["kty"]) == "EC" && jsString(v["crv"]) == "P-256" &&
		jsString(v["x"]) != "" && jsString(v["y"]) != "" && jsString(v["d"]) != ""
}

// CursorTrailerError is a decoded Connect trailer error.
type CursorTrailerError struct {
	Message string
	Auth    bool
}

// CursorConnectTrailerError mirrors cursorConnectTrailerError: a trailer frame
// carries a JSON error whose useful text is buried in details[0].debug.
func CursorConnectTrailerError(payload []byte) *CursorTrailerError {
	if len(payload) == 0 {
		return nil
	}
	buf := payload
	if len(buf) >= 2 && buf[0] == 0x1f && buf[1] == 0x8b {
		inflated, err := gunzip(buf)
		if err != nil {
			return nil
		}
		buf = inflated
	}
	text := strings.TrimSpace(string(buf))
	if !strings.HasPrefix(text, "{") {
		return nil
	}
	var parsed struct {
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Details []struct {
				Debug struct {
					Error   string `json:"error"`
					Details struct {
						Detail string `json:"detail"`
						Title  string `json:"title"`
					} `json:"details"`
				} `json:"debug"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(text), &parsed) != nil || parsed.Error == nil {
		return nil
	}
	err := parsed.Error
	code := err.Code
	detail := ""
	if len(err.Details) > 0 {
		debug := err.Details[0].Debug
		if debug.Error != "" {
			code = debug.Error
		}
		detail = firstNonEmptyStr(debug.Details.Detail, debug.Details.Title)
	}
	var parts []string
	for _, p := range []string{code, detail} {
		if p != "" && p != "Error" {
			parts = append(parts, p)
		}
	}
	message := strings.Join(parts, ": ")
	if message == "" && err.Message != "" && err.Message != "Error" {
		message = err.Message
	}
	if message == "" {
		message = code
	}
	if message == "" {
		return nil
	}
	return &CursorTrailerError{
		Message: message,
		Auth:    code == "ERROR_NOT_LOGGED_IN" || err.Code == "unauthenticated",
	}
}

// ===================== shared small helpers =====================

func gunzip(data []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

// cursorInflate mirrors the executor's decompressPayload fallback chain:
// gzip first, then zlib, then raw deflate.
func cursorInflate(data []byte) ([]byte, bool) {
	if out, err := gunzip(data); err == nil {
		return out, true
	}
	if zr, err := zlib.NewReader(bytes.NewReader(data)); err == nil {
		out, err := io.ReadAll(zr)
		zr.Close()
		if err == nil {
			return out, true
		}
	}
	fr := flate.NewReader(bytes.NewReader(data))
	out, err := io.ReadAll(fr)
	fr.Close()
	if err == nil {
		return out, true
	}
	return data, false
}

// jsNumber reads a JSON number the way JavaScript would use it in arithmetic.
func jsNumber(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	}
	return 0, false
}

// jsonStringify marshals like JSON.stringify: no HTML escaping, no newline.
func jsonStringify(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return ""
	}
	return strings.TrimRight(buf.String(), "\n")
}
