package translator

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

// Thinking-signature replay (9router services/thoughtSignatureStore.js and
// claudeThinkingStore.js, reduced to what a stateless pivot needs).
//
// Clients that speak a different dialect than the upstream drop the opaque
// reasoning state the upstream attaches to a turn:
//   - Gemini 3 attaches a thoughtSignature to function-call parts and rejects
//     the next request ("Function call is missing a thought_signature") when
//     it does not come back.
//   - Claude with extended thinking requires the signed thinking blocks that
//     preceded a tool_use to be sent back with that assistant turn.
//
// Both are remembered here, keyed by the tool-call id the client echoes back,
// and restored when the history is translated to the upstream dialect again.
// The cache is in memory, bounded and time limited; ids are unique per call.

const (
	sigTTL        = 6 * time.Hour
	sigMaxEntries = 20000
	sigMaxBytes   = 256 << 10 // per entry; larger reasoning state is not kept
)

// geminiSkipSignature is Google's documented value for function calls whose
// signature is unknown (history imported from another model).
const geminiSkipSignature = "skip_thought_signature_validator"

type sigEntry struct {
	val     any
	expires time.Time
}

type sigCache struct {
	mu sync.Mutex
	m  map[string]sigEntry
}

func newSigCache() *sigCache { return &sigCache{m: map[string]sigEntry{}} }

func (c *sigCache) put(id string, v any, size int) {
	if id == "" || size > sigMaxBytes {
		return
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= sigMaxEntries {
		for k, e := range c.m {
			if now.After(e.expires) {
				delete(c.m, k)
			}
		}
		for k := range c.m { // still full: drop arbitrary entries
			if len(c.m) < sigMaxEntries*9/10 {
				break
			}
			delete(c.m, k)
		}
	}
	c.m[id] = sigEntry{val: v, expires: now.Add(sigTTL)}
}

func (c *sigCache) get(id string) (any, bool) {
	if id == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[id]
	if !ok {
		return nil, false
	}
	if time.Now().After(e.expires) {
		delete(c.m, id)
		return nil, false
	}
	return e.val, true
}

var (
	geminiSigs = newSigCache() // tool-call id → thoughtSignature (string)
	claudeSigs = newSigCache() // first tool_use id of a turn → []any thinking blocks
)

// newCallID returns a unique tool-call id for upstreams (Gemini) that send
// none, so remembered signatures of different turns never collide.
func newCallID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "call_" + hex.EncodeToString(b[:])
}

func isGemini3(model string) bool {
	return strings.Contains(strings.ToLower(model), "gemini-3")
}

// rememberGeminiCall stores the signature of one Gemini function-call part.
func rememberGeminiCall(id string, part map[string]any) {
	if sig := asString(part["thoughtSignature"]); sig != "" {
		geminiSigs.put(id, sig, len(sig))
	}
}

// geminiCallSignature returns the signature to send with a function call.
// first marks the first call of a model turn: Gemini 3 validates that one, so
// an unknown signature is replaced by the documented skip value.
func geminiCallSignature(id, model string, first bool) string {
	if v, ok := geminiSigs.get(id); ok {
		return v.(string)
	}
	if first && isGemini3(model) {
		return geminiSkipSignature
	}
	return ""
}

// claudeThinkingCollector gathers the signed thinking blocks of one Claude
// response and the ids of its tool_use blocks.
type claudeThinkingCollector struct {
	blocks []any
	size   int
	cur    map[string]any // thinking block being streamed
	toolID string         // first tool_use id
}

func (c *claudeThinkingCollector) block(b map[string]any) {
	switch asString(b["type"]) {
	case "thinking":
		if asString(b["signature"]) == "" {
			return
		}
		c.blocks = append(c.blocks, map[string]any{"type": "thinking", "thinking": asString(b["thinking"]), "signature": asString(b["signature"])})
		c.size += len(asString(b["thinking"])) + len(asString(b["signature"]))
	case "redacted_thinking":
		c.blocks = append(c.blocks, map[string]any{"type": "redacted_thinking", "data": asString(b["data"])})
		c.size += len(asString(b["data"]))
	case "tool_use":
		if c.toolID == "" {
			c.toolID = asString(b["id"])
		}
	}
}

// streamStart / streamDelta / streamStop follow content block events.
func (c *claudeThinkingCollector) streamStart(b map[string]any) {
	switch asString(b["type"]) {
	case "thinking":
		c.cur = map[string]any{"type": "thinking", "thinking": asString(b["thinking"]), "signature": asString(b["signature"])}
	case "redacted_thinking", "tool_use":
		c.block(b)
	}
}

func (c *claudeThinkingCollector) streamDelta(d map[string]any) {
	if c.cur == nil {
		return
	}
	switch asString(d["type"]) {
	case "thinking_delta":
		c.cur["thinking"] = asString(c.cur["thinking"]) + asString(d["thinking"])
	case "signature_delta":
		c.cur["signature"] = asString(c.cur["signature"]) + asString(d["signature"])
	}
}

func (c *claudeThinkingCollector) streamStop() {
	if c.cur != nil {
		c.block(c.cur)
		c.cur = nil
	}
}

// save remembers the thinking blocks under the turn's first tool_use id.
// Only tool turns need replay: Claude ignores thinking of earlier turns.
func (c *claudeThinkingCollector) save() {
	if c.toolID != "" && len(c.blocks) > 0 {
		claudeSigs.put(c.toolID, c.blocks, c.size)
	}
}

// claudeThinkingFor returns the remembered thinking blocks for an assistant
// turn whose first tool call has id.
func claudeThinkingFor(id string) []any {
	if v, ok := claudeSigs.get(id); ok {
		return v.([]any)
	}
	return nil
}

// restoreClaudeThinking prepends remembered signed thinking to assistant
// turns that start a tool call and carry no thinking of their own.
func restoreClaudeThinking(messages []map[string]any) {
	for _, m := range messages {
		if m["role"] != "assistant" {
			continue
		}
		blocks, _ := m["content"].([]any)
		if len(blocks) == 0 {
			continue
		}
		if t := asString(asMap(blocks[0])["type"]); t == "thinking" || t == "redacted_thinking" {
			continue
		}
		for _, b := range blocks {
			bm := asMap(b)
			if asString(bm["type"]) != "tool_use" {
				continue
			}
			if th := claudeThinkingFor(asString(bm["id"])); len(th) > 0 {
				m["content"] = append(append([]any{}, th...), blocks...)
			}
			break
		}
	}
}
