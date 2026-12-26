package upstream

import (
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Port of 9router open-sse/utils/sessionManager.js: conversation-stable
// upstream session ids (prompt-cache continuity) for Antigravity, Kiro,
// Grok CLI, Codex, ...

const sessionTTL = 2 * time.Hour // MEMORY_CONFIG.sessionTtlMs

// lruStore is an insertion-ordered map with a size cap and TTL (the JS Map
// + periodic cleanup).
type lruStore struct {
	mu  sync.Mutex
	max int
	ll  *list.List
	m   map[string]*list.Element
}

type lruEntry struct {
	key      string
	value    string
	lastUsed time.Time
}

func newLRU(max int) *lruStore {
	return &lruStore{max: max, ll: list.New(), m: map[string]*list.Element{}}
}

// get returns a live value and refreshes lastUsed; moveToBack re-inserts it
// (the JS delete+set that refreshes Map order).
func (s *lruStore) get(key string, moveToBack bool) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.m[key]
	if !ok {
		return "", false
	}
	e := el.Value.(*lruEntry)
	if time.Since(e.lastUsed) > sessionTTL {
		s.ll.Remove(el)
		delete(s.m, key)
		return "", false
	}
	e.lastUsed = time.Now()
	if moveToBack {
		s.ll.MoveToBack(el)
	}
	return e.value, true
}

func (s *lruStore) set(key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.m[key]; ok {
		s.ll.Remove(el)
		delete(s.m, key)
	}
	for s.ll.Len() >= s.max {
		front := s.ll.Front()
		s.ll.Remove(front)
		delete(s.m, front.Value.(*lruEntry).key)
	}
	s.m[key] = s.ll.PushBack(&lruEntry{key: key, value: value, lastUsed: time.Now()})
}

func (s *lruStore) clear() {
	s.mu.Lock()
	s.ll.Init()
	s.m = map[string]*list.Element{}
	s.mu.Unlock()
}

var (
	runtimeSessionStore   = newLRU(1000)
	assistantSessionStore = newLRU(5000)
	continuationStore     = newLRU(5000)
)

// GenerateBinaryStyleID mirrors generateBinaryStyleId: randomUUID + Date.now().
func GenerateBinaryStyleID() string {
	return copilotRequestID() + strconv.FormatInt(time.Now().UnixMilli(), 10)
}

// DeriveSessionID mirrors deriveSessionId: one id per connection per process.
func DeriveSessionID(connectionID string) string {
	if connectionID == "" {
		return GenerateBinaryStyleID()
	}
	if v, ok := runtimeSessionStore.get(connectionID, false); ok {
		return v
	}
	id := GenerateBinaryStyleID()
	runtimeSessionStore.set(connectionID, id)
	return id
}

// ClearSessionStore mirrors clearSessionStore.
func ClearSessionStore() {
	runtimeSessionStore.clear()
	assistantSessionStore.clear()
	continuationStore.clear()
}

const (
	assistantMinLen = 50
	assistantCapLen = 50
)

func sha16(text string) string {
	s := sha256.Sum256([]byte(text))
	return hex.EncodeToString(s[:])[:16]
}

func requestMessages(body map[string]any) []any {
	if m, ok := body["messages"].([]any); ok {
		return m
	}
	if m, ok := body["input"].([]any); ok {
		return m
	}
	return nil
}

func accumulateAssistantText(body map[string]any) string {
	var b strings.Builder
	for _, x := range requestMessages(body) {
		it, _ := x.(map[string]any)
		if it["role"] != "assistant" {
			continue
		}
		switch c := it["content"].(type) {
		case string:
			b.WriteString(c)
		case []any:
			for _, p := range c {
				pm, _ := p.(map[string]any)
				if t, ok := pm["text"].(string); ok && t != "" {
					b.WriteString(t)
				} else if o, ok := pm["output"].(string); ok {
					b.WriteString(o)
				}
			}
		}
		if b.Len() >= assistantCapLen {
			break
		}
	}
	return b.String()
}

// jsSlice mirrors String.prototype.slice(0, n) on UTF-16 code units closely
// enough for hashing: it cuts on runes.
func jsSlice(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

func assistantTextSessionID(scope string, body map[string]any) string {
	text := accumulateAssistantText(body)
	if len([]rune(text)) < assistantMinLen {
		return ""
	}
	hash := sha16(scope + ":" + jsSlice(text, assistantCapLen))
	if v, ok := assistantSessionStore.get(hash, false); ok {
		return v
	}
	id := GenerateBinaryStyleID()
	assistantSessionStore.set(hash, id)
	return id
}

// SessionIdentity is resolveSessionIdentity's result.
type SessionIdentity struct {
	SessionID string
	Ephemeral bool
}

// ResolveSessionIdentity mirrors resolveSessionIdentity. Priority: client
// session → assistant-text hash → workspaceId → per-connection id.
func ResolveSessionIdentity(headers map[string]string, body map[string]any, connectionID, workspaceID, scope string) SessionIdentity {
	if c := ExtractClientSessionID(headers, body, scope, false); c != "" {
		return SessionIdentity{SessionID: c}
	}
	if scope != "kiro" {
		if a := assistantTextSessionID(scope+":"+connectionID, body); a != "" {
			return SessionIdentity{SessionID: a}
		}
	}
	if ws := normalizeSessionID(workspaceID); ws != "" {
		return SessionIdentity{SessionID: ws}
	}
	if scope == "kiro" {
		return SessionIdentity{SessionID: GenerateBinaryStyleID(), Ephemeral: true}
	}
	return SessionIdentity{SessionID: DeriveSessionID(connectionID)}
}

// ResolveSessionID mirrors resolveSessionId.
func ResolveSessionID(headers map[string]string, body map[string]any, connectionID, workspaceID, scope string) string {
	return ResolveSessionIdentity(headers, body, connectionID, workspaceID, scope).SessionID
}

// ResolveContinuationID mirrors resolveContinuationId.
func ResolveContinuationID(sessionID, connectionID, scope string, ephemeral bool) string {
	if ephemeral {
		return copilotRequestID()
	}
	key := scope + ":" + connectionID + ":" + sessionID
	if v, ok := continuationStore.get(key, true); ok {
		return v
	}
	id := copilotRequestID()
	continuationStore.set(key, id)
	return id
}

// ToNumericSessionID mirrors toNumericSessionId (Antigravity "-<int63>").
var numericSessionRe = regexp.MustCompile(`^-?\d+$`)

func ToNumericSessionID(sessionID string) string {
	v := normalizeSessionID(sessionID)
	if v == "" {
		return ""
	}
	if numericSessionRe.MatchString(v) {
		return v
	}
	h := sha256.Sum256([]byte(v))
	n := binary.BigEndian.Uint64(h[:8]) & 0x7fffffffffffffff
	return "-" + strconv.FormatUint(n, 10)
}
