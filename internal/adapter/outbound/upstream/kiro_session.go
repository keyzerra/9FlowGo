package upstream

import (
	"bufio"
	"container/list"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/utils/kiroSessionReplay.js: keep Kiro's prompt
// cache usable by freezing a session's first user message and replaying that
// exact message on later turns, with only the current turn carrying the
// volatile time context.

const kiroMaxSessionStarts = 5000

type kiroSessionStart struct {
	start        map[string]any
	modelID      string
	systemPrompt string
	lastUsed     time.Time
}

// kiroReplayStore is the insertion-ordered map with the same cap and TTL as
// the original.
type kiroReplayStore struct {
	mu sync.Mutex
	ll *list.List
	m  map[string]*list.Element
}

type kiroReplayEntry struct {
	key   string
	value *kiroSessionStart
}

var kiroSessions = &kiroReplayStore{ll: list.New(), m: map[string]*list.Element{}}

func (s *kiroReplayStore) get(key string) *kiroSessionStart {
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.m[key]
	if !ok {
		return nil
	}
	e := el.Value.(*kiroReplayEntry).value
	if time.Since(e.lastUsed) > sessionTTL {
		s.ll.Remove(el)
		delete(s.m, key)
		return nil
	}
	e.lastUsed = time.Now()
	return e
}

func (s *kiroReplayStore) set(key string, value *kiroSessionStart) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.m[key]; ok {
		s.ll.Remove(el)
		delete(s.m, key)
	}
	for s.ll.Len() >= kiroMaxSessionStarts {
		front := s.ll.Front()
		s.ll.Remove(front)
		delete(s.m, front.Value.(*kiroReplayEntry).key)
	}
	value.lastUsed = time.Now()
	s.m[key] = s.ll.PushBack(&kiroReplayEntry{key: key, value: value})
}

// ClearKiroSessionReplay empties the store (tests).
func ClearKiroSessionReplay() {
	kiroSessions.mu.Lock()
	defer kiroSessions.mu.Unlock()
	kiroSessions.ll.Init()
	kiroSessions.m = map[string]*list.Element{}
}

func kiroUserOf(turn any) map[string]any { return asMapAny(asMapAny(turn)["userInputMessage"]) }

// kiroEnsureModelID fills in a user turn's model id.
func kiroEnsureModelID(turn any, modelID string) any {
	if user := kiroUserOf(turn); user != nil && jsString(user["modelId"]) == "" && modelID != "" {
		user["modelId"] = modelID
	}
	return turn
}

// kiroPrefixUser prepends a prefix to a user turn's content.
func kiroPrefixUser(turn any, prefix, modelID string) any {
	out := asMapAny(deepCopyV(turn))
	if out == nil {
		out = map[string]any{}
	}
	user := asMapAny(out["userInputMessage"])
	if user == nil {
		user = map[string]any{"content": ""}
		out["userInputMessage"] = user
	}
	kiroEnsureModelID(out, modelID)
	if prefix != "" {
		if content := jsString(user["content"]); content != "" {
			user["content"] = prefix + "\n\n" + content
		} else {
			user["content"] = prefix
		}
	}
	return out
}

func kiroFirstUserIndex(history []any) int {
	for i, turn := range history {
		if kiroUserOf(turn) != nil {
			return i
		}
	}
	return -1
}

// kiroReplayInput is applyKiroSessionReplay's argument set.
type kiroReplayInput struct {
	conversationID, connectionID, modelID string
	systemPrompt, prefix, currentPrefix   string
	history                               []any
	current                               map[string]any
}

// applyKiroSessionReplay returns the history and current message to send.
func applyKiroSessionReplay(in kiroReplayInput) (history []any, current map[string]any, replayed bool) {
	key := in.connectionID + ":" + in.conversationID
	var existing *kiroSessionStart
	if in.conversationID != "" {
		existing = kiroSessions.get(key)
	}
	base, _ := deepCopyV(in.history).([]any)
	baseCurrent := asMapAny(deepCopyV(map[string]any(in.current)))
	if baseCurrent == nil {
		baseCurrent = map[string]any{"userInputMessage": map[string]any{"content": ""}}
	}
	ensureAll := func(turns []any) []any {
		for _, turn := range turns {
			kiroEnsureModelID(turn, in.modelID)
		}
		return turns
	}
	firstUser := kiroFirstUserIndex(base)
	// The frozen message may only replace the first turn when that turn is
	// itself the session start and carries no tool results.
	replaceable := firstUser == 0 && len(tsSlice(asMapAny(kiroUserOf(base[0])["userInputMessageContext"])["toolResults"])) == 0

	if existing != nil && existing.modelID == in.modelID && existing.systemPrompt == in.systemPrompt {
		start := kiroEnsureModelID(deepCopyV(existing.start), in.modelID)
		if replaceable {
			base[0] = start
		} else {
			base = append([]any{start}, base...)
			if len(base) == 1 {
				base = append(base, map[string]any{"assistantResponseMessage": map[string]any{"content": "..."}})
			}
		}
		return ensureAll(base), asMapAny(kiroPrefixUser(baseCurrent, in.currentPrefix, in.modelID)), true
	}

	var start any
	nextCurrent := asMapAny(kiroEnsureModelID(baseCurrent, in.modelID))
	switch {
	case replaceable:
		start = kiroPrefixUser(base[0], in.prefix, in.modelID)
		base[0] = deepCopyV(start)
		nextCurrent = asMapAny(kiroPrefixUser(baseCurrent, in.currentPrefix, in.modelID))
	case firstUser >= 0:
		start = kiroPrefixUser(map[string]any{"userInputMessage": map[string]any{"content": "", "modelId": in.modelID}}, in.prefix, in.modelID)
		base = append([]any{deepCopyV(start)}, base...)
		nextCurrent = asMapAny(kiroPrefixUser(baseCurrent, in.currentPrefix, in.modelID))
	default:
		start = kiroPrefixUser(baseCurrent, in.prefix, in.modelID)
		nextCurrent = asMapAny(deepCopyV(start))
	}
	if in.conversationID != "" {
		kiroSessions.set(key, &kiroSessionStart{start: asMapAny(deepCopyV(start)), modelID: in.modelID, systemPrompt: in.systemPrompt})
	}
	return ensureAll(base), nextCurrent, false
}

// ---- CreateResponse (/v1/responses) -----------------------------------
// Port of 9router open-sse/utils/kiroCreateResponse.js. Accounts enrolled in
// Kiro's create_response_api experiment answer the legacy endpoint with 429
// USER_REQUEST_RATE_EXCEEDED even on full quota; this is the way back in.

// kiroCreateResponseURL builds the regional endpoint. Only a validated runtime
// region may reach the hostname that receives the bearer token.
func kiroCreateResponseURL(region string) string {
	region = strings.TrimSpace(region)
	if !kiroRegionRe.MatchString(region) || !kiroServiceRegions["runtime"][region] {
		region = "us-east-1"
	}
	return "https://runtime." + region + ".kiro.dev/v1/responses"
}

// kiroCreateResponseBody converts the conversation state into a
// CreateResponse request.
func kiroCreateResponseBody(body map[string]any, profileARN, model string) map[string]any {
	cs := asMapAny(body["conversationState"])
	current := asMapAny(cs["currentMessage"])
	turns := append(append([]any{}, tsSlice(cs["history"])...), current)

	input := []any{}
	for _, raw := range turns {
		turn := asMapAny(raw)
		if turn == nil {
			continue
		}
		if u := asMapAny(turn["userInputMessage"]); u != nil {
			for _, r := range tsSlice(asMapAny(u["userInputMessageContext"])["toolResults"]) {
				result := asMapAny(r)
				var parts []string
				for _, p := range tsSlice(result["content"]) {
					parts = append(parts, jsString(asMapAny(p)["text"]))
				}
				input = append(input, map[string]any{"type": "function_call_output",
					"call_id": result["toolUseId"], "output": strings.Join(parts, "\n")})
			}
			var images []any
			for _, raw := range tsSlice(u["images"]) {
				img := asMapAny(raw)
				bytes := jsString(asMapAny(img["source"])["bytes"])
				if bytes == "" {
					continue
				}
				format := strings.ToLower(firstNonEmpty(jsString(img["format"]), "png"))
				images = append(images, map[string]any{"type": "input_image",
					"image_url": "data:image/" + format + ";base64," + bytes})
			}
			text, _ := u["content"].(string)
			switch {
			case len(images) > 0:
				content := []any{}
				if text != "" {
					content = append(content, map[string]any{"type": "input_text", "text": text})
				}
				input = append(input, map[string]any{"role": "user", "content": append(content, images...)})
			case text != "":
				input = append(input, map[string]any{"role": "user", "content": text})
			}
		}
		m := asMapAny(turn["assistantResponseMessage"])
		if m == nil {
			continue
		}
		if text, _ := m["content"].(string); text != "" {
			input = append(input, map[string]any{"role": "assistant", "content": text})
		}
		for _, raw := range tsSlice(m["toolUses"]) {
			use := asMapAny(raw)
			args, ok := use["input"].(string)
			if !ok {
				in := use["input"]
				if in == nil {
					in = map[string]any{}
				}
				args = string(marshalRaw(in))
			}
			input = append(input, map[string]any{"type": "function_call",
				"call_id": use["toolUseId"], "name": use["name"], "arguments": args})
		}
	}

	tools := []any{}
	for _, raw := range tsSlice(asMapAny(asMapAny(current["userInputMessage"])["userInputMessageContext"])["tools"]) {
		spec := asMapAny(asMapAny(raw)["toolSpecification"])
		name := jsString(spec["name"])
		if name == "" {
			continue
		}
		params := asMapAny(asMapAny(spec["inputSchema"])["json"])
		if params == nil {
			params = map[string]any{}
		}
		tools = append(tools, map[string]any{"type": "function", "name": name,
			"description": firstNonEmpty(jsString(spec["description"]), ""), "parameters": params})
	}

	var reasoning map[string]any
	if f := asMapAny(body["additionalModelRequestFields"]); f != nil {
		kind := jsString(asMapAny(f["thinking"])["type"])
		effort := firstNonEmpty(jsString(asMapAny(f["output_config"])["effort"]), jsString(asMapAny(f["reasoning"])["effort"]))
		summary := jsString(asMapAny(f["thinking"])["display"])
		if kind != "" || effort != "" || summary != "" {
			reasoning = map[string]any{}
			for k, v := range map[string]string{"type": kind, "effort": effort, "summary": summary} {
				if v != "" {
					reasoning[k] = v
				}
			}
		}
	}

	resolved := firstNonEmpty(jsString(asMapAny(current["userInputMessage"])["modelId"]), model)
	metadata := map[string]any{"kiro:agent_mode": "vibe"}
	if id := jsString(cs["conversationId"]); id != "" {
		metadata["kiro:conversation_id"] = id
	}
	out := map[string]any{
		"model": resolved, "input": input, "stream": true,
		"origin":   firstNonEmpty(jsString(asMapAny(current["userInputMessage"])["origin"]), "AI_EDITOR"),
		"metadata": metadata,
	}
	if len(tools) > 0 {
		out["tools"] = tools
	}
	if arn := firstNonEmpty(jsString(body["profileArn"]), profileARN); arn != "" {
		out["profileArn"] = arn
	}
	if reasoning != nil {
		out["reasoning"] = reasoning
	}
	return out
}

// kiroCreateResponseStream converts the CreateResponse SSE into the OpenAI
// chunk stream the rest of the pipeline reads.
func kiroCreateResponseStream(src io.ReadCloser, model string) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		defer src.Close()
		id := fmt.Sprintf("chatcmpl-cr-%d", time.Now().UnixMilli())
		created := time.Now().Unix()
		chunk := func(delta map[string]any, finish any, usage map[string]any) error {
			out := map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
				"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
			if usage != nil {
				out["usage"] = usage
			}
			_, err := fmt.Fprintf(pw, "data: %s\n\n", marshalRaw(out))
			return err
		}
		var (
			toolIndex   = -1
			currentCall string
			open        = map[string]bool{}
			argued      = map[string]bool{}
			hasTools    bool
			roleSent    bool
			failure     error
		)
		withRole := func(delta map[string]any) map[string]any {
			if !roleSent {
				delta["role"] = "assistant"
				roleSent = true
			}
			return delta
		}
		reader := bufio.NewReader(src)
		for failure == nil {
			line, err := reader.ReadString('\n')
			if data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:"); ok {
				data = strings.TrimSpace(data)
				var ev map[string]any
				if data != "" && data != "[DONE]" && json.Unmarshal([]byte(data), &ev) == nil {
					failure = kiroResponsesEvent(ev, chunk, withRole, &toolIndex, &currentCall, open, argued, &hasTools, &roleSent)
				}
			}
			if err != nil {
				break
			}
		}
		if failure != nil {
			pw.CloseWithError(failure)
			return
		}
		fmt.Fprint(pw, "data: [DONE]\n\n")
		pw.Close()
	}()
	return pr
}

// kiroResponsesEvent handles one decoded CreateResponse event.
func kiroResponsesEvent(ev map[string]any, chunk func(map[string]any, any, map[string]any) error,
	withRole func(map[string]any) map[string]any, toolIndex *int, currentCall *string,
	open, argued map[string]bool, hasTools, roleSent *bool) error {

	kind := jsString(ev["type"])
	delta, hasDelta := ev["delta"].(string)
	item := asMapAny(ev["item"])
	switch {
	case kind == "response.output_text.delta" && hasDelta,
		kind == "response.refusal.delta" && hasDelta:
		return chunk(withRole(map[string]any{"content": delta}), nil, nil)

	case (kind == "response.reasoning_text.delta" || kind == "response.reasoning.delta") && hasDelta:
		return chunk(withRole(map[string]any{"reasoning_content": delta}), nil, nil)

	case kind == "response.refusal.done":
		if refusal := jsString(ev["refusal"]); refusal != "" {
			return chunk(map[string]any{"content": refusal}, nil, nil)
		}

	case kind == "response.output_item.added" && item["type"] == "function_call":
		*currentCall = jsString(firstAny(item["call_id"], item["id"]))
		open[*currentCall] = true
		*hasTools = true
		*toolIndex++
		*roleSent = true
		return chunk(map[string]any{"tool_calls": []any{map[string]any{"index": *toolIndex,
			"id": *currentCall, "type": "function",
			"function": map[string]any{"name": firstNonEmpty(jsString(item["name"]), ""), "arguments": ""}}}}, nil, nil)

	case kind == "response.function_call_arguments.delta" && hasDelta:
		if *currentCall != "" {
			argued[*currentCall] = true
		}
		return chunk(map[string]any{"tool_calls": []any{map[string]any{"index": *toolIndex,
			"function": map[string]any{"arguments": delta}}}}, nil, nil)

	case kind == "response.output_item.done" && item["type"] == "function_call":
		callID := jsString(firstAny(item["call_id"], item["id"]))
		if !open[callID] {
			return nil
		}
		delete(open, callID)
		args := jsString(item["arguments"])
		if argued[callID] {
			delete(argued, callID)
			return nil
		}
		if args != "" {
			return chunk(map[string]any{"tool_calls": []any{map[string]any{"index": *toolIndex,
				"function": map[string]any{"arguments": args}}}}, nil, nil)
		}

	case kind == "response.completed" || kind == "response.incomplete":
		response := asMapAny(ev["response"])
		incomplete := kind == "response.incomplete" || response["status"] == "incomplete"
		finish := "stop"
		if *hasTools {
			finish = "tool_calls"
		}
		if incomplete {
			switch jsString(asMapAny(response["incomplete_details"])["reason"]) {
			case "max_output_tokens", "compaction_required_for_model_handoff":
				finish = "length"
			case "content_filter":
				finish = "content_filter"
			}
		}
		var usage map[string]any
		if u := asMapAny(response["usage"]); u != nil {
			in, _ := u["input_tokens"].(float64)
			out, _ := u["output_tokens"].(float64)
			usage = map[string]any{"prompt_tokens": in, "completion_tokens": out, "total_tokens": in + out}
		}
		return chunk(map[string]any{}, finish, usage)

	case kind == "error" || kind == "response.failed":
		detail := ev["error"]
		if kind != "error" {
			detail = asMapAny(ev["response"])["error"]
		}
		if detail == nil {
			detail = map[string]any{}
		}
		return fmt.Errorf("CreateResponse stream failed: %s", marshalRaw(detail))
	}
	return nil
}

// kiroCreateResponseHeaders is buildKiroCreateResponseHeaders.
func kiroCreateResponseHeaders(req *http.Request, call port.UpstreamCall, profileARN string) {
	token := firstNonEmpty(call.Secret, call.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("x-amzn-kiro-origin", "AI_EDITOR")
	req.Header.Set("x-amzn-codewhisperer-optout", "true")
	req.Header.Set("User-Agent", kiroACPUserAgent)
	req.Header.Set("x-amzn-kiro-attempt", "1;max=3")
	if arn := firstNonEmpty(psdString(call, "profileArn"), profileARN); arn != "" {
		req.Header.Set("x-amzn-kiro-profile", arn)
	}
	switch method := kiroAuthMethod(call); {
	case method == "api_key" && (call.APIKey != "" || call.Secret != ""):
		req.Header.Set("TokenType", "API_KEY")
	case method == "external_idp":
		req.Header.Set("TokenType", "EXTERNAL_IDP")
	}
	if call.Secret != "" {
		req.Header.Set("x-amz-sso-bearer", call.Secret)
	}
}
