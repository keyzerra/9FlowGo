package upstream

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log/slog"
	"math"
	"regexp"
	"strings"
	"time"
)

// Port of KiroExecutor.transformEventStreamToSSE (9router open-sse/executors/
// kiro.js): the binary AWS EventStream becomes OpenAI chunks, and every way
// the stream can end badly gets its own verdict, which the integrity gate in
// kiro.go then acts on.

const (
	kiroMaxMessageBytes = 24 << 20
	kiroMaxHeaderBytes  = 128 << 10
	kiroRepairBufferMax = 8 << 20
)

// kiroEventTypes are the events counted by name; the rest count as "other".
var kiroEventTypes = map[string]bool{
	"assistantResponseEvent": true, "reasoningContentEvent": true, "codeEvent": true,
	"toolUseEvent": true, "messageStopEvent": true, "metadataEvent": true, "MetadataEvent": true,
	"contextUsageEvent": true, "meteringEvent": true, "metricsEvent": true,
}

// kiroTruncationStops are the "ran out of budget mid-answer" reasons: what the
// client sees as finish_reason "length". A cancelled or paused turn is
// abandoned instead, and its partial content stays private.
var kiroTruncationStops = map[string]bool{"model_context_window_exceeded": true, "max_tokens": true}

var kiroCamelRe = regexp.MustCompile(`([a-z])([A-Z])`)
var kiroSpaceRe = regexp.MustCompile(`[\s-]+`)
var kiroFilterRe = regexp.MustCompile(`(?:content.*filter|guardrail|safety|policy|blocked)`)

// kiroNormalizeStop folds a stop reason onto the names this code uses.
func kiroNormalizeStop(v any) string {
	reason := strings.TrimSpace(jsString(v))
	reason = strings.ToLower(kiroCamelRe.ReplaceAllString(reason, "${1}_${2}"))
	reason = kiroSpaceRe.ReplaceAllString(reason, "_")
	switch reason {
	case "endturn", "end_turn", "stop", "stop_sequence":
		return "end_turn"
	case "tooluse", "tool_use", "tool_calls":
		return "tool_use"
	case "maxtokens", "max_tokens", "max_output_tokens", "length":
		return "max_tokens"
	}
	return reason
}

// kiroDisposition is what a stop reason means for the turn.
func kiroDisposition(stopReason string, hasToolCalls bool) string {
	switch stopReason {
	case "malformed_model_output", "invalid_model_output":
		return "retryable_protocol_failure"
	case "cancelled", "pause_turn", "model_context_window_exceeded":
		return "terminal_incomplete"
	case "refusal":
		return "terminal_refusal"
	case "max_tokens":
		if hasToolCalls {
			return "terminal_incomplete"
		}
		return "length"
	}
	if kiroFilterRe.MatchString(stopReason) {
		return "terminal_refusal"
	}
	if stopReason != "" && stopReason != "end_turn" && stopReason != "tool_use" {
		return "unknown_failure"
	}
	if hasToolCalls || stopReason == "tool_use" {
		return "tool_use"
	}
	if stopReason == "" || stopReason == "end_turn" {
		return "complete"
	}
	return "unknown_failure"
}

// kiroMergeStop keeps the more severe of two stop reasons.
func kiroMergeStop(current, incoming string) string {
	if incoming == "" {
		return current
	}
	if current == "" {
		return incoming
	}
	severity := func(reason string) int {
		switch kiroDisposition(reason, false) {
		case "terminal_refusal":
			return 6
		case "terminal_incomplete":
			return 5
		case "unknown_failure":
			return 4
		case "retryable_protocol_failure":
			return 3
		case "length":
			return 2
		}
		return 1
	}
	if severity(incoming) > severity(current) {
		return incoming
	}
	return current
}

// kiroDiag is the terminal diagnosis the integrity gate reads.
type kiroDiag struct {
	Provenance    string         `json:"terminal_provenance"`
	Transport     string         `json:"transport_state"`
	StopReason    any            `json:"stop_reason"`
	Disposition   string         `json:"stop_disposition"`
	ResponseState string         `json:"response_state"`
	EventCounts   map[string]int `json:"event_counts"`
	FrameBytes    int            `json:"incomplete_frame_bytes"`
	Attempt       string         `json:"attempt,omitempty"`
}

// kiroTool is one buffered tool call.
type kiroTool struct {
	id, name  string
	kind      string // "", "string" or "object"
	chunks    []string
	object    map[string]any
	objBytes  int
	validated bool
}

// kiroStreamState mirrors the JS state object.
type kiroStreamState struct {
	chunkIndex                      int
	toolCounter                     int
	toolOrder                       []string
	tools                           map[string]*kiroTool
	bufferedToolBytes               int
	hasText, hasReasoning, hasCode  bool
	hasToolCalls, sawToolUse        bool
	explicitStop                    bool
	stopReason                      string
	provenance                      string
	transport                       string
	contentLength                   int
	contextUsage                    float64
	hasContextUsage, hasMetering    bool
	usage                           map[string]any
	inThinking                      bool
	toolError                       string
	droppedTools                    int
	finished                        bool
	eventCounts                     map[string]int
	frameBytes                      int
	responseID, model, capabilities string
	created                         int64
	terminal                        *kiroDiag
	maxToolBytes                    int
	log                             *slog.Logger
	nameMap                         map[string]string
}

var errKiroBufferExceeded = errors.New("Kiro buffered tool input exceeded the integrity memory bound")

func (s *kiroStreamState) diag(overrides ...func(*kiroDiag)) kiroDiag {
	d := kiroDiag{
		Provenance:  firstNonEmpty(s.provenance, "clean_eventstream_eof"),
		Transport:   s.transport,
		Disposition: kiroDisposition(s.stopReason, s.hasToolCalls),
		EventCounts: map[string]int{},
		FrameBytes:  s.frameBytes,
	}
	if s.stopReason != "" {
		d.StopReason = s.stopReason
	}
	for k, v := range s.eventCounts {
		d.EventCounts[k] = v
	}
	switch {
	case s.hasToolCalls:
		d.ResponseState = "valid_tool"
	case s.hasText || s.hasReasoning || s.hasCode:
		d.ResponseState = "text_reasoning"
	case s.explicitStop:
		d.ResponseState = "explicit_stop"
	default:
		d.ResponseState = "no_semantic_output"
	}
	for _, fn := range overrides {
		fn(&d)
	}
	return d
}

// kiroSSEError is encodeSSEError: an error frame plus [DONE].
func kiroSSEError(code, message string, details any) []byte {
	e := map[string]any{"message": message, "type": "upstream_error", "code": code}
	if details != nil {
		e["details"] = details
	}
	return []byte("data: " + string(marshalRaw(map[string]any{"error": e})) + "\n\ndata: [DONE]\n\n")
}

func (s *kiroStreamState) chunk(delta map[string]any, finish any, usage map[string]any) []byte {
	out := map[string]any{
		"id": s.responseID, "object": "chat.completion.chunk", "created": s.created, "model": s.model,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
	}
	if usage != nil {
		out["usage"] = usage
	}
	return []byte("data: " + string(marshalRaw(out)) + "\n\n")
}

// errKiroWrite marks a failed write to the client (it went away).
var errKiroWrite = errors.New("kiro: client write failed")

func (s *kiroStreamState) write(w io.Writer, b []byte) error {
	if _, err := w.Write(b); err != nil {
		return fmt.Errorf("%w: %s", errKiroWrite, err)
	}
	return nil
}

// kiroContextWindow is the window the usage estimate divides by
// (getCapabilitiesForModel("kiro", model).contextWindow || 200000).
func kiroContextWindow(model string) int {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "gpt-5.6"):
		return 272000
	case strings.Contains(m, "opus-5"), strings.Contains(m, "sonnet-5"):
		return 1000000
	case strings.Contains(m, "minimax-m2.5"):
		return 204800
	case strings.Contains(m, "deepseek"):
		return 128000
	case strings.Contains(m, "qwen"):
		return 262144
	}
	return 200000
}

func (s *kiroStreamState) emit(w io.Writer, delta map[string]any) error {
	if s.chunkIndex == 0 {
		next := map[string]any{"role": "assistant"}
		for k, v := range delta {
			next[k] = v
		}
		delta = next
	}
	s.chunkIndex++
	return s.write(w, s.chunk(delta, nil, nil))
}

// appendToolInput buffers one input fragment of a tool call.
func (s *kiroStreamState) appendToolInput(tool *kiroTool, input any) error {
	switch x := input.(type) {
	case nil:
		return nil
	case string:
		if tool.kind != "" && tool.kind != "string" {
			return errors.New("Kiro tool input changed fragment type")
		}
		tool.kind = "string"
		tool.chunks = append(tool.chunks, x)
		s.bufferedToolBytes += len(x)
	case map[string]any:
		if tool.kind != "" && tool.kind != "object" {
			return errors.New("Kiro tool input changed fragment type")
		}
		tool.kind = "object"
		s.bufferedToolBytes -= tool.objBytes
		tool.object = x
		tool.objBytes = len(marshalRaw(x))
		s.bufferedToolBytes += tool.objBytes
	default:
		return errors.New("Kiro tool input must be a JSON object")
	}
	return s.assertToolBound()
}

func (s *kiroStreamState) assertToolBound() error {
	limit := s.maxToolBytes
	if limit <= 0 {
		limit = kiroRepairBufferMax / 2
	}
	if s.bufferedToolBytes > limit {
		return errKiroBufferExceeded
	}
	return nil
}

func (s *kiroStreamState) toolInput(tool *kiroTool) (map[string]any, error) {
	if tool.kind == "" {
		return nil, errors.New("Kiro tool call is missing input")
	}
	if tool.kind == "object" {
		return tool.object, nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(strings.Join(tool.chunks, "")), &parsed); err != nil {
		return nil, fmt.Errorf("Kiro tool input must be valid object JSON (%s)", err)
	}
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, errors.New("Kiro tool input must be valid object JSON (not an object)")
	}
	return m, nil
}

// emitTools validates per tool and drops only the unusable ones: one bad
// fragment must not take the turn's other complete calls with it.
func (s *kiroStreamState) emitTools(w io.Writer) error {
	for _, id := range s.toolOrder {
		tool := s.tools[id]
		input, err := s.toolInput(tool)
		if err == nil && tool.name == "tool_call" {
			if name, _ := input["name"].(string); strings.TrimSpace(name) == "" {
				err = errors.New("Invalid Kiro tool_call payload: missing nested MCP tool name")
			} else if _, has := input["arguments"]; !has {
				err = errors.New("Invalid Kiro tool_call payload: missing nested MCP tool arguments")
			}
		}
		if err != nil {
			s.droppedTools++
			if s.toolError == "" {
				s.toolError = err.Error()
			}
			s.log.Warn("kiro dropped an unusable tool call", "id", tool.id, "tool", tool.name, "err", err)
			continue
		}
		index := s.toolCounter
		s.toolCounter++
		name := tool.name
		if restored, ok := s.nameMap[name]; ok {
			name = restored
		}
		if err := s.emit(w, map[string]any{"tool_calls": []any{map[string]any{
			"index": index, "id": tool.id, "type": "function",
			"function": map[string]any{"name": name, "arguments": ""}}}}); err != nil {
			return err
		}
		serialized := string(marshalRaw(input))
		if err := s.emit(w, map[string]any{"tool_calls": []any{map[string]any{
			"index": index, "function": map[string]any{"arguments": serialized}}}}); err != nil {
			return err
		}
		// Tool arguments are billed output too; the estimator below counts them.
		s.contentLength += len(name) + len(serialized)
		s.hasToolCalls = true
	}
	s.tools, s.toolOrder, s.bufferedToolBytes = map[string]*kiroTool{}, nil, 0
	// A declared tool turn that emitted nothing usable is fatal only when the
	// turn produced nothing else.
	if s.stopReason == "tool_use" && !s.hasToolCalls && !s.hasText && !s.hasReasoning && !s.hasCode {
		return errors.New("Kiro tool_use stop reason did not include a complete tool call")
	}
	return nil
}

// kiroProcessEvent handles one decoded frame; it returns false when the frame
// was an upstream error (already written).
func (s *kiroStreamState) event(w io.Writer, headers map[string]string, payload []byte) (bool, error) {
	if t := headers[":message-type"]; t == "error" || t == "exception" {
		var v map[string]any
		_ = json.Unmarshal(payload, &v)
		message := firstNonEmpty(jsString(v["message"]), "Kiro upstream sent an EventStream "+t)
		return false, s.fail(w, "upstream_eventstream_error", "kiro_upstream_eventstream_error", message, "upstream_error", "")
	}
	eventType := headers[":event-type"]
	key := "other"
	if kiroEventTypes[eventType] {
		key = eventType
	}
	s.eventCounts[key]++

	var v map[string]any
	_ = json.Unmarshal(payload, &v)

	switch eventType {
	case "assistantResponseEvent":
		content, ok := v["content"].(string)
		if !ok {
			return true, nil
		}
		content = s.stripThinking(content)
		if content != "" || !s.hasReasoning {
			if content != "" {
				s.hasText = true
			}
			s.contentLength += len(content)
			return true, s.emit(w, map[string]any{"content": content})
		}
	case "reasoningContentEvent":
		value := firstAny(v["reasoningContentEvent"], v)
		content := ""
		if s, ok := value.(string); ok {
			content = s
		} else {
			m := asMapAny(value)
			content = firstNonEmpty(jsString(m["text"]), jsString(m["content"]))
		}
		if content != "" {
			s.hasReasoning = true
			s.contentLength += len(content)
			return true, s.emit(w, map[string]any{"reasoning_content": content})
		}
	case "codeEvent":
		if content, ok := v["content"].(string); ok {
			s.hasCode = true
			s.contentLength += len(content)
			return true, s.emit(w, map[string]any{"content": content})
		}
	case "toolUseEvent":
		return true, s.toolUse(v, payload)
	case "messageStopEvent":
		s.explicitStop = true
		reason := kiroNormalizeStop(firstAny(v["stopReason"], v["stop_reason"]))
		if reason == "" {
			reason = "end_turn"
			if s.sawToolUse {
				reason = "tool_use"
			}
		}
		if merged := kiroMergeStop(s.stopReason, reason); merged != s.stopReason {
			s.provenance = "message_stop_event"
			s.stopReason = merged
		}
	case "metadataEvent", "MetadataEvent":
		metadata := asMapAny(firstAny(v["metadataEvent"], v["metadata"], v))
		if reason := kiroNormalizeStop(firstAny(metadata["stopReason"], metadata["stop_reason"])); reason != "" {
			s.explicitStop = true
			if merged := kiroMergeStop(s.stopReason, reason); merged != s.stopReason {
				s.provenance = "metadata_stop_reason"
				s.stopReason = merged
			}
		}
	case "contextUsageEvent":
		if n, ok := v["contextUsagePercentage"].(float64); ok && !math.IsNaN(n) && !math.IsInf(n, 0) {
			s.contextUsage, s.hasContextUsage = n, true
		}
	case "meteringEvent":
		s.hasMetering = true
		metering := asMapAny(firstAny(v["meteringEvent"], v))
		if credits, ok := metering["usage"].(float64); ok {
			if s.usage == nil {
				s.usage = map[string]any{}
			}
			s.usage["kiro_credits"] = credits
			s.usage["kiro_credit_unit"] = firstNonEmpty(jsString(metering["unit"]), "credit")
		}
	case "metricsEvent":
		metrics := asMapAny(firstAny(v["metricsEvent"], v))
		prompt, _ := metrics["inputTokens"].(float64)
		completion, _ := metrics["outputTokens"].(float64)
		if prompt != 0 || completion != 0 {
			if s.usage == nil {
				s.usage = map[string]any{}
			}
			s.usage["prompt_tokens"] = prompt
			s.usage["completion_tokens"] = completion
			s.usage["total_tokens"] = prompt + completion
			if n, _ := firstAny(metrics["cacheReadInputTokens"], metrics["cache_read_input_tokens"]).(float64); n != 0 {
				s.usage["cache_read_input_tokens"] = n
			}
			if n, _ := firstAny(metrics["cacheCreationInputTokens"], metrics["cache_creation_input_tokens"]).(float64); n != 0 {
				s.usage["cache_creation_input_tokens"] = n
			}
		}
	}
	return true, nil
}

// stripThinking removes <thinking> blocks from assistant text.
func (s *kiroStreamState) stripThinking(content string) string {
	if s.inThinking {
		end := strings.Index(content, "</thinking>")
		if end < 0 {
			return ""
		}
		s.inThinking = false
		return strings.TrimPrefix(content[end+11:], "\n")
	}
	start := strings.Index(content, "<thinking>")
	if start < 0 {
		return content
	}
	end := strings.Index(content[start+10:], "</thinking>")
	if end < 0 {
		s.inThinking = true
		return content[:start]
	}
	end += start + 10
	return content[:start] + strings.TrimPrefix(content[end+11:], "\n")
}

// toolUse buffers one toolUseEvent, which may carry a list of fragments.
func (s *kiroStreamState) toolUse(v map[string]any, payload []byte) error {
	s.sawToolUse = true
	values := []any{v}
	var list []any
	if json.Unmarshal(payload, &list) == nil && list != nil {
		values = list
	}
	if len(values) == 0 || asMapAny(values[0]) == nil {
		return errors.New("Kiro toolUseEvent is empty")
	}
	for _, raw := range values {
		value := asMapAny(raw)
		name := strings.TrimSpace(jsString(value["name"]))
		if name == "" {
			return errors.New("Kiro toolUseEvent is missing a tool name")
		}
		var id string
		switch rawID := value["toolUseId"]; {
		case rawID == nil:
			id = fmt.Sprintf("call_%d_%d", s.created, len(s.tools)+1)
		default:
			text, ok := rawID.(string)
			if !ok || strings.TrimSpace(text) == "" {
				return errors.New("Kiro toolUseEvent has an invalid toolUseId")
			}
			id = text
		}
		tool, ok := s.tools[id]
		if !ok {
			tool = &kiroTool{id: id, name: name}
			s.tools[id] = tool
			s.toolOrder = append(s.toolOrder, id)
			s.bufferedToolBytes += len(id) + len(name) + 32
			if err := s.assertToolBound(); err != nil {
				return err
			}
		} else if tool.name != name {
			return errors.New("Kiro tool name changed between fragments")
		}
		if err := s.appendToolInput(tool, value["input"]); err != nil {
			return err
		}
	}
	return nil
}

// fail writes the terminal error frame and records the diagnosis. transport
// and disposition default to a corrupt frame and an incomplete turn; the
// caller passes the current transport state when the stream ended cleanly.
func (s *kiroStreamState) fail(w io.Writer, provenance, code, message, transport, disposition string) error {
	s.finished = true
	s.provenance = provenance
	s.transport = firstNonEmpty(transport, "corrupt_frame")
	d := s.diag(func(d *kiroDiag) { d.Disposition = firstNonEmpty(disposition, "terminal_incomplete") })
	s.terminal = &d
	return s.write(w, kiroSSEError(code, message, d))
}

// kiroTransform reads the EventStream from src and writes OpenAI chunks to w.
// It returns the terminal diagnosis, which the integrity gate reads.
func (s *kiroStreamState) run(src io.Reader, w io.Writer) kiroDiag {
	err := decodeEventStreamBounded(src, kiroMaxMessageBytes, kiroMaxHeaderBytes,
		func(n int) { s.frameBytes = n },
		func(headers map[string]string, payload []byte) error {
			before := s.chunkIndex
			ok, err := s.event(w, headers, payload)
			switch {
			case errors.Is(err, errKiroWrite), errors.Is(err, errKiroBufferExceeded):
				return err
			case err != nil:
				// One mangled fragment belongs to one tool: record it and keep
				// the complete calls this turn already buffered.
				if s.toolError == "" {
					s.toolError = err.Error()
				}
				s.log.Warn("kiro tool fragment rejected", "buffered", len(s.tools), "err", err)
			}
			if !ok {
				return errKiroStop
			}
			s.transport = "valid_complete_frame"
			if s.chunkIndex == before {
				// A frame that produced no delta still proves the socket lives.
				if err := s.write(w, []byte(": kiro-upstream\n\n")); err != nil {
					return err
				}
			}
			return nil
		})
	switch {
	case errors.Is(err, errKiroStop):
		return s.finish(w, nil)
	case errors.Is(err, errKiroBufferExceeded):
		_ = s.fail(w, "integrity_buffer_exceeded", "kiro_integrity_buffer_exceeded", err.Error(), s.transport, "terminal_incomplete")
		return *s.terminal
	case err != nil && errors.Is(err, errKiroFrame):
		_ = s.fail(w, "corrupt_eventstream_frame", "kiro_missing_terminal", err.Error(), "", "")
		return *s.terminal
	case err != nil && errors.Is(err, errKiroTruncated):
		_ = s.fail(w, "incomplete_eventstream_frame", "kiro_missing_terminal",
			"Kiro EventStream ended with a truncated frame", "incomplete_frame", "")
		return *s.terminal
	case errors.Is(err, errKiroWrite):
		return s.diag()
	case err != nil && !errors.Is(err, io.EOF):
		if s.finished {
			return *s.terminal
		}
		_ = s.fail(w, "upstream_read_error", "kiro_missing_terminal",
			firstNonEmpty(err.Error(), "Kiro EventStream read failed"), "upstream_error", "")
		return *s.terminal
	}
	// A tool fragment the model mangled is kept out of the way: the rejected
	// fragment belongs to one tool, and the complete calls must survive.
	return s.finish(w, nil)
}

// finish closes the stream: it decides the finish reason, estimates usage when
// Kiro only reported percentages, and reports what this exit did.
func (s *kiroStreamState) finish(w io.Writer, _ error) kiroDiag {
	if s.finished {
		if s.terminal != nil {
			return *s.terminal
		}
		return s.diag()
	}
	s.transport = "clean_eof"
	declared := kiroDisposition(s.stopReason, s.sawToolUse)
	// A truncation that arrives after content already streamed is what
	// finish_reason "length" exists for; throwing it away would discard an
	// answer the client already has.
	truncatedDeclared := declared == "terminal_incomplete" && kiroTruncationStops[s.stopReason] && s.chunkIndex > 0
	if truncatedDeclared {
		s.log.Warn("kiro truncated after output; keeping it", "chunks", s.chunkIndex, "stop_reason", s.stopReason)
	}
	if !truncatedDeclared && kiroTerminalDisposition(declared) {
		_ = s.fail(w, firstNonEmpty(s.provenance, "metadata_stop_reason"), kiroStopCode(declared),
			"Kiro ended with non-success stop reason: "+s.stopReason, s.transport, declared)
		return *s.terminal
	}
	if err := s.emitTools(w); err != nil {
		_ = s.fail(w, "invalid_tool_call", "invalid_kiro_tool_call", err.Error(), s.transport, "retryable_protocol_failure")
		return *s.terminal
	}
	// Only fatal when nothing usable is left: emitTools drops just the bad
	// calls, so this has to run after it.
	if s.toolError != "" && !s.hasToolCalls && !s.hasText && !s.hasReasoning && !s.hasCode {
		_ = s.fail(w, "invalid_tool_call", "invalid_kiro_tool_call", s.toolError, s.transport, "retryable_protocol_failure")
		return *s.terminal
	}
	if !s.hasText && !s.hasReasoning && !s.hasCode && !s.hasToolCalls && !s.explicitStop {
		_ = s.fail(w, "empty_response_eof", "kiro_missing_terminal", "Kiro EventStream ended without model output", s.transport, "")
		return *s.terminal
	}

	disposition := kiroDisposition(s.stopReason, s.hasToolCalls)
	truncated := disposition == "terminal_incomplete" && kiroTruncationStops[s.stopReason] && s.chunkIndex > 0
	if truncated {
		s.log.Warn("kiro truncated after output; closing as length", "chunks", s.chunkIndex, "stop_reason", s.stopReason)
	}
	if !truncated && kiroTerminalDisposition(disposition) {
		_ = s.fail(w, firstNonEmpty(s.provenance, "metadata_stop_reason"), kiroStopCode(disposition),
			"Kiro ended with non-success stop reason: "+s.stopReason, s.transport, disposition)
		return *s.terminal
	}

	if s.hasMetering && s.hasContextUsage && s.usage["total_tokens"] == nil {
		completion := 0
		if s.contentLength > 0 {
			completion = max(1, s.contentLength/4)
		}
		window := kiroContextWindow(s.capabilities)
		prompt := int(s.contextUsage * float64(window) / 100)
		if s.usage == nil {
			s.usage = map[string]any{}
		}
		s.usage["prompt_tokens"] = float64(prompt)
		s.usage["completion_tokens"] = float64(completion)
		s.usage["total_tokens"] = float64(prompt + completion)
	}
	finish := "stop"
	switch {
	case truncated, disposition == "length":
		finish = "length"
	case s.hasToolCalls:
		finish = "tool_calls"
	}
	_ = s.write(w, s.chunk(map[string]any{}, finish, s.usage))
	_ = s.write(w, []byte("data: [DONE]\n\n"))
	s.finished = true
	reported := disposition
	if truncated {
		reported = "length"
	}
	// Report what this exit did, not the raw disposition: the gate reads it
	// back and would otherwise discard bytes already released to the client.
	d := s.diag(func(d *kiroDiag) {
		d.Provenance = firstNonEmpty(s.provenance, "clean_eventstream_eof")
		d.Transport = s.transport
		d.Disposition = reported
	})
	s.terminal = &d
	return d
}

func kiroTerminalDisposition(d string) bool {
	switch d {
	case "retryable_protocol_failure", "terminal_incomplete", "terminal_refusal", "unknown_failure":
		return true
	}
	return false
}

func kiroStopCode(disposition string) string {
	switch disposition {
	case "retryable_protocol_failure":
		return "kiro_retryable_protocol_failure"
	case "terminal_refusal":
		return "kiro_terminal_refusal"
	case "terminal_incomplete":
		return "kiro_terminal_incomplete"
	}
	return "kiro_unknown_stop_reason"
}

// newKiroStreamState prepares the transform for one attempt.
func newKiroStreamState(model string, nameMap map[string]string, maxToolBytes int, log *slog.Logger) *kiroStreamState {
	now := time.Now()
	return &kiroStreamState{
		tools: map[string]*kiroTool{}, eventCounts: map[string]int{}, transport: "consuming_response",
		responseID: fmt.Sprintf("chatcmpl-%d", now.UnixMilli()), created: now.Unix(),
		model: model, capabilities: model, maxToolBytes: maxToolBytes, log: log, nameMap: nameMap,
	}
}

// errKiroStop ends the frame loop after an upstream error frame.
var (
	errKiroStop      = errors.New("kiro: upstream error frame")
	errKiroFrame     = errors.New("kiro: invalid frame")
	errKiroTruncated = errors.New("kiro: truncated frame")
)

// kiroFrameErr carries the original's own wording for a bad frame.
type kiroFrameErr struct{ msg string }

func (e *kiroFrameErr) Error() string { return e.msg }

// Is lets errors.Is(err, errKiroFrame) match.
func (e *kiroFrameErr) Is(target error) bool { return target == errKiroFrame }

// decodeEventStreamBounded parses the EventStream the way the original does:
// bytes are buffered as they arrive and whole frames are taken off the front,
// so a failure can report how much of a frame was still pending.
func decodeEventStreamBounded(r io.Reader, maxMessage, maxHeaders int, pending func(int),
	fn func(headers map[string]string, payload []byte) error) error {

	var buf []byte
	chunk := make([]byte, 64<<10)
	for {
		n, readErr := r.Read(chunk)
		if n > 0 {
			if len(buf)+n > maxMessage {
				pending(len(buf) + n)
				return &kiroFrameErr{"Kiro EventStream buffered bytes exceed the protocol bound"}
			}
			buf = append(buf, chunk[:n]...)
		}
		for len(buf) >= 12 {
			total := int(binary.BigEndian.Uint32(buf[0:4]))
			hlen := int(binary.BigEndian.Uint32(buf[4:8]))
			if crc32.ChecksumIEEE(buf[:8]) != binary.BigEndian.Uint32(buf[8:12]) {
				pending(len(buf))
				return &kiroFrameErr{"Kiro EventStream prelude CRC mismatch"}
			}
			if total < 16 || total > maxMessage || hlen > maxHeaders || hlen > total-16 {
				pending(len(buf))
				return &kiroFrameErr{"Kiro EventStream frame bounds are invalid"}
			}
			if len(buf) < total {
				break
			}
			frame := buf[:total]
			buf = buf[total:]
			msgCRC := binary.BigEndian.Uint32(frame[total-4:])
			if crc32.ChecksumIEEE(frame[:total-4]) != msgCRC {
				pending(len(buf))
				return &kiroFrameErr{"Kiro EventStream message CRC mismatch"}
			}
			headers, err := parseEventHeaders(frame[12 : 12+hlen])
			if err != nil {
				pending(len(buf))
				return &kiroFrameErr{err.Error()}
			}
			if err := fn(headers, frame[12+hlen:total-4]); err != nil {
				pending(len(buf))
				return err
			}
		}
		if readErr != nil {
			pending(len(buf))
			if errors.Is(readErr, io.EOF) {
				if len(buf) > 0 {
					return errKiroTruncated
				}
				return nil
			}
			return readErr
		}
	}
}
