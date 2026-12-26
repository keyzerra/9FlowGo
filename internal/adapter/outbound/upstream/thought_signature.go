package upstream

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router/open-sse/services/thoughtSignatureStore.js.
//
// Signed reasoning travels between the client and the upstream in the
// provider's own dialect. This file remembers the opaque values (Claude
// thinking signatures, Responses reasoning encrypted content, Gemini
// thoughtSignature) as signed turns keyed by the visible history prefix, and
// restores them when the same turn is sent again.

const (
	thinkingTurnKind   = "signed-turn"
	thinkingIssuerKind = "thinking-issuer"
	reasoningContent   = "reasoning_content"
	reasoningDetails   = "reasoning_details"
	thinkingBlocks     = "thinking_blocks"
	signedIDDelimiter  = "__thought__"
	codexPrefix        = "gAAAA"

	maxFrameChars    = 2 * 1024 * 1024
	maxStreamChars   = 4 * maxFrameChars
	maxThinkingItems = 256
	maxThinkingBytes = 3 * 1024 * 1024
	thinkingTTL      = 7 * 24 * time.Hour
	thinkingMaxRows  = 30000
	thinkingMaxBytes = 128 * 1024 * 1024
)

// Default signatures from 9router/open-sse/config/defaultThinkingSignature.js.
const (
	defaultThinkingClaudeSignature    = "EpwGCkYIChgCKkCzVUuRrg7CcglSUWEef4rH6o35g9UYS8ZPe0/VomQTBsFx6sttYNj5l8GqgW6ejuHyYqpFToxIbZl0bw17l5dJEgzCnqDO0Z8fRlMrNgsaDLS1cnCjC53KBqE0CCIwAADQdo1eO+7qPAmo8J4WR3JPmr92S97kmvr5K1iPMiOpkZNj8mEXW8uzBoOJs/9ZKoMFiqHJ3UObwaJDqFOW70E9oCwDoc6jesaWVAEdN5vWfKMpIkjFJjECdjIdkxyJNJ8Ib8yXVal3qwE7uThoPRqSZDdHB5mmwPEjWE/90cSYCbtX2YsJki1265CabBb8/QEkODXg4kgRrL+c8e8rRXz/dr1RswvaPuzEdGKHRNi9UooNUeOK4/ebx1KkP9YZttyohN9GWqlts36kOoW0Cfie/ABDgF9g534BPth/sstxDM6d79QlRmh6NxizyTF74DXJI34u0M4tTRchqE5pAq85SgdJaa+dix1yJPMji8m6nZkwJbscJb9rdc2MKyKWjz8QL2+rTSSuZ2F1k1qSsW0xNcI7qLcI12Vncfn/VqY6YOIZy/saZBR0ezXvN6g+UYbuIdyVg7AyIFZt3nbrO7/kmOEb2VKzygwklHGEIJHfFgMpH3JSrAzbZIowVHOF7VaJ+KXRFDCFin7hHTOiOsdg+1ij1mML9Z/x/9CP4b7OUcaQm1llDZPSHc6rZMNL3DdB+fW5YfmNgKU35S+7AMtA10nVILzDAk1UV4T2K9Do09JlI6rjOs9UuULlIN2Z0eE8YTlANR6uQcw7lMcdfqYE8tke4rDKc2dDiaS5vVe45VewICNpdXGN11yw8QqH7p27CR1HtN30e0tHXOR3bIwWk/Yb6O5fTaKG6Ri8e5ZCPvdD9HqepVi188nM0iTjJqL58F3ni04ECIhcbyaQWnuTes1Kw4CMwiZDLQkk8Hgz7HkUOf1btQTF/0nhD7ry0n0hAEg2PaDM3V6TjOjf4hEldRmeqERcQF1PfgKb6ZM12rlIIfUqKACczWJSzTV158+47HX36o0cgux6nFlv/DE+sEiRVxgB"
	defaultThinkingAGSignature        = "EuwGCukGAXLI2nxwZIq54WWSoL/YN0P3TsDZ7zRnLi8g0S4aVr2HUGxvaHKySuY6HAVzcE0GPGjXrytLIldxthSvfxgUlJh6Qa9Z+Oj5QZBlYdg6HaJ6yuY5R7waE6rdwBsRf7Ft2j3DJ9rMi9qhWFqApewYtPhls3VHtuvND3l8Rm09+lbAXQs6KKWEWrxNLKTBkfpMgXhRERc/TQRMZu1twAablm6/Zk1tsYRvfWKLsNbeKF+CCojJdXJKvnR/8Ouuoa+Y2Ti20hcW7aZIIjZDFYPU//k6Ybmhg69J/imbFai2ckhfLaisqdDkdoIiBJScTOUvYqP6AE9d4MsydSC+UlhIMk4hoP76R8vUSCZRMkjOaDXstf/QoVZKbt94wyRZgAJ1G0BqI8L5ow86kLpA4wJEtxsRGymOE4bKUvApveBakYDNM9APkf+LbtbzWSseGjoZcSlycF9iN8Q2XNYKRrHbv3Lr5Y8JjdH/5y/6SHkNehTEZugaeGnSPSyCTWto1kQgHpxdWmhkLfJGNUGLmue7Mesj4TSms4J33mRpYVhNB/J333FCqIP0hr/E7BkkjEn7yZ4X7SQlh+xKPurapsnHRwiKmtsilmEFrnTE9iQr+pMr6M29qqFNv1tr5yumbaJw8JW9sB15tNsRv+dW6BjNanbsKz7HCgKUBc8tGy+7YuhXzAfViyRefcjK7eZW0Fbyt7AbybJTKz78W8NH7ye6LAwzOebXpeZ4D43fNIt8bKh26qgduSQv/7o+pAflkuqHZ99YWgHQ8h8OkZFi3eOiSYjsjhdZ/czWOdoPI/OnqIldzMPF5YlrKBLFX8VhRKVmqgsmWf5PHGulHhMkVlS+XG2UIseGy69ARa93D78Gsa+1n1kJr7EEB7Rh+27vUMxVYLdz1yMSvE5nalTAlg/ZeG8+XQ0cHuAI3KbQpHW2Q++RdXfm5JzD5WdJZUU+Zn8t8UUn85BH4RxZLeE0qJikgSsKoYVBc6YhiMjhPgkR95ReimY4Z0xCJdRo1gjexOFeODZMpQF6Yxnoic7IrdgsFA3iePTbFnPp3IAM1fAThWhXJUn3QInUOTd5o1qmTmn6REbL15g/JQNl+dqUoPkhleeb2V3kjqp1okmO3wMZbPknR3S1LZNmlS72/iBQUm+n2b/RCn4PjmM2"
	defaultThinkingVertexSignature    = "CloBjz1rX5+yg1ILh/Ag+suum5k1f/9m/hI0XDQ33lsQIYnOHLn9KZwN0C7E4jgep5MzZvz5Se1Z1xxYrA1+Iz0Il4tabBhaDfMKNa5dGdEA3KnikfjfIpMlPaAKaQGPPWtf2hodPdBgguiZqDn+Qz2LwGEqHVJ16LVBUpeSx7UnYBLSwio8cyNy0jPijOh5QXKLTeHVdO2tKKcCCrtG2JCW3dOSrW2qA8eyAg40iQUnMNECjbcjkqB1+zrab7jX9ILwg7L9OgqYAQGPPWtfT4nzaPzSkXePAa920abYxPs3fg/RHDlg8PUVFLa+ko6qOjt7nXJTMxN0cpCwUCFX7eHHcMnA6vApyA/rXvJiAABkHZ3HilAktXRtxr/thHU0H8/4H5gT3kzoQcq9aMznrKomd3ct0mFi0ioSKnOEfoY1Mrfj00p/ZWm0tT7Wrjcm3BQXZ+T9Vrb94k+6CjtcEBrGCq8BAY89a1/vTMczqwB1NP3HCCuBdnds2vDXkj6XAYaXjsjmik8tGqwMKHz8R9RAWsx6SO6pkGEpXXpRzAaUx6c+aofsL/z1xOcN7ArCAa6uEeQKEgNngZuCP05p4+9P95epVmgOjFa4KfsPnyg+NKUkEFmpPSDrIRyMT+xERlclVcCI98/u7i8a9+vTbgzl8TRFYryClNH37K1ye5i6kqSGDUcMyiEasjke5BxbUh3i6wqMAgGPPWtfk+A+iY38QAldu117FEkTIkzbYOIt67lk9c6Ou3Y3Ct8TFHFw5QwGfSFc0YWjeTFHdm9UdV5jPK35p6VfhiRSva3w2+JLIHb4jvv5HutZPOJ3yQTt/+hUDj80oMNMbwnxNZvCEdzKS+D9vwmTACAm5H0ZetBSH2gPJXnhhuQo9AegS3wIWVR2a5k643Vx9r4u4pOvij4476lxKswIHvqsjL4jnTzRCvd44G6dn7vD0ENGb1K/i+dMRQMcOBaOxPN0ynk9bKxXWRDbZ+Rhakfr+y74z+6eYCdRPVqO9I7s+riilFuRIfaQ+U6/vuVKGIWEVKCfZZi0z6H5Xgz1xmse0u0AsittDlIKxwEBjz1rX783A0vehvUeabRia+/pX46IsN5efTAxFEBUeUce3jLuXIghkMV2b8KNhUs2G0aZldDDewRQbkluQabBMDT82N5I7reJP0VZgLIKccCL5DoGv1J7YWM2npLMIgZ6aP8aSlT3PFFJ0IXbUZUrzduczmIm6nzAJf9zxmq1aIFYw8YrgW8RjUdy0UvUmRoBEShSGUrvsyaRTl7J//KJW5utIPunFMu53GPWLidCFHzM1QA3Cj1+4zv5UXajP/V92RQayWbzCvYBAY89a1+yzoVSWukUGH7kX71Tg9dx7HA7OyKYwnYaqekG98zJfcUM/3KoiiiotW5t4xYu//ksEl36bSWvUHsRnxGByg+3WYdnZqKg0AtdRB/EXbI5PsjvS5ko96bkjSuFkY3TjHGwAM2B94K6/t6OTE/NBbxCsY9sT4d+1sbFv/iyfmfCnfvJaSzGmC9CDWKy4iqQ/vBNWps9j1JXk0p5uPAYC2BaMkxl5xoTVZqI3zAuRtQF5JLmPPy+PdqOgFxMKcLGNhwp7dbhIFLF68vCYQ9CL0NnK2d3CFk1UFVYxsi1TsolR1xahe/Rxt5HZDz/z65nevrQ"
	defaultThinkingGeminiCLISignature = "CiQBjz1rX/AlslZWMe5RgBt4Tv9j4+YNZTTez+JH2/+5oAlICygKXgGPPWtf7/Sux9eLYap/bmYAdPqFThLXj+l7o0DLu/hdgU98MA9ZrlRDNHXx+T0tuY8AcnjPZbiDyOq2bE11Fjhsk6p5axqayaapC/Pt9GczcgIQf1z15WTxCeKWAPYKYQGPPWtfDYj0nlNFNoTlU39RC91Z16xFKJ2MLEmkm+NvimsoOJ6be3g2BssNPtJ/9BKDXRA5cVs17tBeeW72lH8TMB5999udtxHM2SiUsnWsrHlfVuGSCpNQQ+5REw8HNvEKkgEBjz1rXzBNWrqZGbjun55K+vgYPBhJO2qZ67uRWXUA5/qcU12U/mbi5XoA3swoxYE8LEXfZvFFC9WG/W28QNCA0Qd4Trk/WkWiAwZmB8a84Fs14rkv3wqyxwFavPkJorqurAfd2XzGiFy0sB0ITCOPYi1HzDGV5WfXk6b9k+jT66/RuzGa8EcSOWo/QtC3Bkhgowo4AY89a1/f/tw8A02zjIoK7JVDAbf8W4UfmbApJJhwXIiGtu1M0JItObx7g2reYqT+HHL2Q/R4VDc="
	geminiImportedHistory             = "skip_thought_signature_validator"
)

// ThinkingPolicy is the provider's thinkingReplay registry block.
type ThinkingPolicy struct {
	Enabled              bool
	Scope                string // connection (default) | session
	Recovery             string // none (default) | retry
	Adapter              string // chat | responses | claude | gemini
	Protocol             string // anthropic | codex | grok
	TextOnly             bool
	PreserveDetails      bool
	CaptureInExecutor    bool
	ImportedToolFallback func(model string) string
}

// ThinkingScope is one request's replay state (JS reasoningScope result).
type ThinkingScope struct {
	Provider     string
	Model        string
	ConnectionID string
	Codex        bool
	Format       string
	SourceFormat string
	Owner        string
	SessionKey   string
	Policy       ThinkingPolicy
	Capture      bool
	TrackIssuer  bool
	Replay       bool
	AllowHistory bool
	Translated   bool
	Native       bool
	Gemini       bool
	// Prefix is advanced while preparing/capturing a turn.
	Prefix string
	// Restored maps a message index to its stored turn (Claude recovery).
	Restored map[int]RestoredTurn
}

// RestoredTurn is one assistant message restored by PrepareClaudeTurns.
type RestoredTurn struct {
	ID     any
	Blocks []storedBlock
}

type storedBlock struct {
	Index int            `json:"index"`
	Block map[string]any `json:"block"`
}

type claudeTurnPayload struct {
	Blocks []storedBlock `json:"blocks"`
	Tools  []int         `json:"tools"`
}

type turnPayload struct {
	Fields     map[string]any   `json:"fields"`
	Calls      []map[string]any `json:"calls"`
	Blocks     []storedBlock    `json:"blocks"`
	Entries    []map[string]any `json:"entries,omitempty"`
	Signatures []any            `json:"-"`
}

// ThinkingScopeInput carries the request facts of JS reasoningScope.
type ThinkingScopeInput struct {
	Provider          string
	Model             string
	ConnectionID      string
	APIKey            string
	Headers           map[string]string
	Body              map[string]any
	SourceFormat      shared.Format
	TargetFormat      shared.Format
	AccountChanged    bool
	WorkspaceID       string
	ChatGPTAccountID  string
	AccountID         string
	ProjectID         string
	ProviderProjectID string
}

var providerThinkingReplay = map[string]ThinkingPolicy{
	"anthropic":   {Protocol: "anthropic"},
	"claude":      {Protocol: "anthropic", Recovery: "retry", CaptureInExecutor: true},
	"codex":       {Scope: "session", Recovery: "retry", Protocol: "codex", CaptureInExecutor: true},
	"deepseek":    {Scope: "session", TextOnly: true},
	"grok-cli":    {Protocol: "grok"},
	"xai":         {Protocol: "grok"},
	"openrouter":  {PreserveDetails: true},
	"antigravity": {ImportedToolFallback: antigravityToolFallback},
	"gemini-cli":  {ImportedToolFallback: geminiToolFallback},
	"gemini":      {ImportedToolFallback: geminiToolFallback},
	"vertex":      {ImportedToolFallback: geminiToolFallback},
	"opencode-go": {TextOnly: true},
}

func replayAdapter(format shared.Format) string {
	switch format {
	case shared.FormatOpenAI:
		return "chat"
	case shared.FormatOpenAIResponses:
		return "responses"
	case shared.FormatClaude:
		return "claude"
	case shared.FormatGemini, shared.FormatAntigravity:
		return "gemini"
	}
	return ""
}

// ThinkingPolicyFor resolves a provider's replay policy for one endpoint.
func ThinkingPolicyFor(provider string, format shared.Format, model string) ThinkingPolicy {
	p := ThinkingPolicy{Enabled: replayAdapter(format) != "", Scope: "connection", Recovery: "none", Adapter: replayAdapter(format)}
	if override, ok := providerThinkingReplay[strings.ToLower(provider)]; ok {
		if override.Scope != "" {
			p.Scope = override.Scope
		}
		if override.Recovery != "" {
			p.Recovery = override.Recovery
		}
		p.Protocol = override.Protocol
		p.TextOnly = override.TextOnly
		p.PreserveDetails = override.PreserveDetails
		p.CaptureInExecutor = override.CaptureInExecutor
		p.ImportedToolFallback = override.ImportedToolFallback
		if strings.EqualFold(provider, "opencode-go") {
			p.TextOnly = isDeepSeekModel(model)
		}
	}
	return p
}

func isDeepSeekModel(model string) bool {
	if model == "" {
		return false
	}
	clean := strings.TrimSpace(regexp.MustCompile(`\([^()]+\)\s*$`).ReplaceAllString(model, ""))
	if i := strings.LastIndex(clean, "/"); i >= 0 {
		clean = clean[i+1:]
	}
	return regexp.MustCompile(`(?i)^deepseek-`).MatchString(clean)
}

func geminiToolFallback(model string) string {
	if geminiSignedToolModel.MatchString(model) {
		return geminiImportedHistory
	}
	return ""
}

var geminiSignedToolModel = regexp.MustCompile(`(?i)(?:^|/)gemini-(?:3|4|helium)(?:$|[-.(])`)

func antigravityToolFallback(model string) string {
	if model == "gemini-pro-agent" {
		return geminiImportedHistory
	}
	return geminiToolFallback(model)
}

func inferFormat(provider string) shared.Format {
	switch strings.ToLower(provider) {
	case "claude", "anthropic":
		return shared.FormatClaude
	case "codex", "chatgpt":
		return shared.FormatOpenAIResponses
	case "gemini", "gemini-cli", "vertex", "antigravity":
		return shared.FormatGemini
	}
	return shared.FormatOpenAI
}

// ReasoningScope mirrors reasoningScope({...}) in thoughtSignatureStore.js.
func ReasoningScope(in ThinkingScopeInput) *ThinkingScope {
	body := in.Body
	format := in.TargetFormat
	if format == "" {
		format = inferFormat(in.Provider)
	}
	session := ExtractClientSessionID(in.Headers, body, in.Provider, true)
	workspace := firstNonEmpty(in.WorkspaceID, in.ChatGPTAccountID, in.AccountID)
	policy := ThinkingPolicyFor(in.Provider, format, in.Model)
	codex := policy.Protocol == "codex"
	native := false
	if _, ok := body["input"].([]any); ok {
		native = true
	}
	sharedScope := policy.Scope == "session" && session != "" && policy.Enabled
	client := []any{in.APIKey, session, headerValue(in.Headers, "x-claude-code-session-id"),
		headerValue(in.Headers, "x-claude-code-agent-id")}
	var sessionKey string
	if session != "" {
		if sharedScope {
			sessionKey = digest(client)
		} else {
			sessionKey = digest([]any{workspace, in.APIKey, session,
				headerValue(in.Headers, "x-claude-code-session-id"), headerValue(in.Headers, "x-claude-code-agent-id"),
				in.ProjectID, in.ProviderProjectID})
		}
	}
	var promptKey any
	if v, ok := body["prompt_cache_key"]; ok {
		promptKey = v
	}
	fallbackKey := []any{workspace, in.APIKey, promptKey}
	ownerSession := any(sessionKey)
	if sessionKey == "" {
		ownerSession = fallbackKey
	}
	connection := any(in.ConnectionID)
	if sharedScope {
		connection = nil
	}
	owner := digest([]any{in.Provider, connection, in.Model, ownerSession, string(format)})
	capture := policy.Enabled && in.ConnectionID != "" && in.Model != "" && session != "" &&
		!tsBool(body["_compact"]) && body["previous_response_id"] == nil &&
		body["previous_interaction_id"] == nil && body["conversation"] == nil && !tsNumberGreater(body["n"], 1)
	trackIssuer := policy.Enabled && policy.Adapter == "responses" && in.ConnectionID != "" && in.Model != "" &&
		!tsBool(body["_compact"])
	allowHistory := !in.AccountChanged || sharedScope
	return &ThinkingScope{
		Provider: in.Provider, Model: in.Model, ConnectionID: in.ConnectionID,
		Codex: codex, Format: string(format), SourceFormat: string(in.SourceFormat),
		Owner: owner, SessionKey: sessionKey, Policy: policy,
		Capture: capture, TrackIssuer: trackIssuer, Replay: capture && allowHistory,
		AllowHistory: allowHistory, Native: native,
		Translated: policy.Adapter == "responses" && !native &&
			(in.SourceFormat == shared.FormatClaude || in.SourceFormat == shared.FormatOpenAI),
		Gemini: policy.Adapter == "gemini",
	}
}

// ExtractClientSessionID is the client-provided conversation id (JS
// extractClientSessionId). No id is generated here.
func ExtractClientSessionID(headers map[string]string, body map[string]any, provider string, conversationOnly bool) string {
	var claude string
	if userID, ok := tsMap(body["metadata"])["user_id"].(string); ok {
		claude = claudeCodeSession(userID)
	}
	if claude == "" {
		claude = headerValue(headers, "x-claude-code-session-id")
	}
	if claude != "" {
		return "claude:" + claude
	}
	if ag := antigravitySession(body); ag != "" {
		return "antigravity:" + ag
	}
	for _, key := range []string{"x-session-id", "session-id", "session_id", "x-amp-thread-id"} {
		if v := headerValue(headers, key); v != "" {
			return v
		}
	}
	if conversationOnly {
		return firstNonEmpty(normalizeSessionID(body["session_id"]), normalizeSessionID(body["conversation_id"]))
	}
	if provider != "kiro" {
		if v := headerValue(headers, "x-client-request-id"); v != "" {
			return v
		}
	}
	return firstNonEmpty(normalizeSessionID(body["prompt_cache_key"]), normalizeSessionID(body["session_id"]),
		normalizeSessionID(body["conversation_id"]), normalizeSessionID(tsMap(body["metadata"])["user_id"]))
}

func antigravitySession(body map[string]any) string {
	if req := tsMap(body["request"]); req != nil {
		if sid := req["sessionId"]; sid != nil && sid != "" {
			if f, ok := sid.(float64); ok {
				return normalizeSessionID(strconv.FormatFloat(f, 'f', -1, 64))
			}
			return normalizeSessionID(sid)
		}
	}
	if id, ok := body["requestId"].(string); ok {
		if m := regexp.MustCompile(`(?i)^[a-z]+/([0-9a-f-]{36})/`).FindStringSubmatch(id); len(m) == 2 {
			return normalizeSessionID(m[1])
		}
	}
	return ""
}

var claudeSessionRE = regexp.MustCompile(`_session_([a-f0-9-]+)$`)

func claudeCodeSession(userID string) string {
	if m := claudeSessionRE.FindStringSubmatch(userID); len(m) == 2 {
		return m[1]
	}
	if strings.HasPrefix(userID, "{") {
		var v map[string]any
		if json.Unmarshal([]byte(userID), &v) == nil {
			return normalizeSessionID(v["session_id"])
		}
	}
	return ""
}

func normalizeSessionID(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 256 {
		return ""
	}
	return s
}

func headerValue(headers map[string]string, key string) string {
	if headers == nil {
		return ""
	}
	for k, v := range headers {
		if strings.EqualFold(k, key) {
			return normalizeSessionID(v)
		}
	}
	return ""
}

// ---- signed-turn cache (JS thinkingRepo + thinkingCache) ----

type thinkingEntry struct {
	value   any
	expires time.Time
	size    int
	seq     int64
}

var thinkingStore = &memThinkingStore{m: map[string]thinkingEntry{}}

type memThinkingStore struct {
	mu  sync.Mutex
	m   map[string]thinkingEntry
	seq int64
}

func (s *memThinkingStore) read(kind string, id any) any {
	if id == nil || id == "" {
		return nil
	}
	key := digest([]any{kind, id})
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[key]
	if !ok {
		return nil
	}
	if now.After(e.expires) || e.size > maxThinkingBytes {
		delete(s.m, key)
		return nil
	}
	return e.value
}

func (s *memThinkingStore) write(changes []thinkingChange) bool {
	if len(changes) == 0 {
		return false
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range changes {
		key := digest([]any{c.Kind, c.ID})
		if c.Value == nil {
			delete(s.m, key)
			continue
		}
		b, err := json.Marshal(c.Value)
		if err != nil || len(b) > maxThinkingBytes {
			delete(s.m, key)
			continue
		}
		s.seq++
		s.m[key] = thinkingEntry{value: c.Value, expires: now.Add(thinkingTTL), size: len(b), seq: s.seq}
	}
	s.prune(now)
	return true
}

func (s *memThinkingStore) prune(now time.Time) {
	var total int
	for k, e := range s.m {
		if !now.Before(e.expires) {
			delete(s.m, k)
			continue
		}
		total += e.size
	}
	if len(s.m) <= thinkingMaxRows && total <= thinkingMaxBytes {
		return
	}
	for len(s.m) > thinkingMaxRows || total > thinkingMaxBytes {
		var oldestKey string
		var oldest thinkingEntry
		for k, e := range s.m {
			if oldestKey == "" || e.expires.Before(oldest.expires) ||
				(e.expires.Equal(oldest.expires) && e.seq < oldest.seq) {
				oldestKey, oldest = k, e
			}
		}
		if oldestKey == "" {
			return
		}
		delete(s.m, oldestKey)
		total -= oldest.size
	}
}

type thinkingChange struct {
	Kind  string
	ID    any
	Value any
}

func readThinking(kind string, id any) any        { return thinkingStore.read(kind, id) }
func writeThinking(changes []thinkingChange) bool { return thinkingStore.write(changes) }

// ---- signatures and issuers ----

func digest(value any) string {
	var s string
	if str, ok := value.(string); ok {
		s = str
	} else {
		b, _ := json.Marshal(value)
		s = string(b)
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func isSignature(value any, limit ...int) bool {
	s, ok := value.(string)
	if !ok {
		return false
	}
	max := maxFrameChars
	if len(limit) > 0 {
		max = limit[0]
	}
	if len(s) > max || strings.TrimSpace(s) == "" {
		return false
	}
	return !thinkingPlaceholders[s]
}

var thinkingPlaceholders = map[string]bool{
	defaultThinkingClaudeSignature:    true,
	defaultThinkingAGSignature:        true,
	defaultThinkingVertexSignature:    true,
	defaultThinkingGeminiCLISignature: true,
	geminiImportedHistory:             true,
}

// IssuerMatches returns nil (unknown), true (same owner) or false.
func IssuerMatches(value any, scope *ThinkingScope, limit ...int) any {
	if !isSignature(value, limit...) {
		return false
	}
	record := readThinking(thinkingIssuerKind, digest(value))
	if record == nil {
		return nil
	}
	rejected, owner := issuerRecord(record)
	if rejected {
		return false
	}
	return owner == scopeOwner(scope)
}

func issuerRecord(record any) (bool, string) {
	switch r := record.(type) {
	case string:
		return false, r
	case map[string]any:
		owner, _ := r["owner"].(string)
		if owner == "" {
			owner, _ = r["id"].(string)
		}
		return tsBool(r["rejected"]), owner
	}
	return false, ""
}

func scopeOwner(scope *ThinkingScope) string {
	if scope == nil {
		return ""
	}
	return scope.Owner
}

func issuerChanges(values []any, scope *ThinkingScope) ([]thinkingChange, bool) {
	seen := map[string]bool{}
	var changes []thinkingChange
	for _, value := range values {
		if !isSignature(value) {
			continue
		}
		sig := value.(string)
		if seen[sig] {
			continue
		}
		seen[sig] = true
		id := digest(sig)
		previous := readThinking(thinkingIssuerKind, id)
		if previous != nil {
			rejected, owner := issuerRecord(previous)
			if rejected || owner != scopeOwner(scope) {
				return nil, false
			}
		}
		changes = append(changes, thinkingChange{Kind: thinkingIssuerKind, ID: id, Value: scopeOwner(scope)})
	}
	return changes, true
}

// ---- block helpers ----

var claudeSignatureFields = map[string]string{
	"thinking":          "signature",
	"redacted_thinking": "data",
}

var detailSignatureFields = map[string]string{
	"reasoning.text":      "signature",
	"reasoning.encrypted": "data",
}

var thoughtFields = []string{"thoughtSignature", "thought_signature"}

var privateReasoningFields = []string{
	"reasoning_signature", "reasoning_opaque", "encrypted_content", "thought_signature", "thoughtSignature",
	"signature", "reasoning_encrypted_content", "redactedContent", "reasoningOpaque",
	"reasoningEncryptedContent", "redactedData",
}

var thoughtTypes = map[string]bool{"thinking": true, "redacted_thinking": true, "reasoning": true}

func isClaudeThinkingBlock(part any) bool {
	p := tsMap(part)
	if p == nil {
		return false
	}
	_, ok := claudeSignatureFields[tsString(p["type"])]
	return ok
}

func claudeSignedValue(part any) any {
	p := tsMap(part)
	if p == nil {
		return nil
	}
	key, ok := claudeSignatureFields[tsString(p["type"])]
	if !ok {
		return nil
	}
	return p[key]
}

func signedDetail(part any) bool {
	p := tsMap(part)
	if p == nil {
		return false
	}
	return tsString(p["type"]) == "reasoning.encrypted" || p["signature"] != nil
}

func thoughtField(part any) string {
	p := tsMap(part)
	for _, key := range thoughtFields {
		if p != nil && p[key] != nil {
			return key
		}
	}
	return ""
}

func thoughtValue(part any) any {
	if key := thoughtField(part); key != "" {
		return tsMap(part)[key]
	}
	return nil
}

// CleanChatMessage drops private reasoning fields before a lossy translation.
func CleanChatMessage(msg map[string]any) map[string]any {
	if msg == nil {
		return nil
	}
	clean := tsCopy(msg)
	for _, field := range privateReasoningFields {
		delete(clean, field)
	}
	if reasoning, ok := msg["reasoning"].(map[string]any); ok {
		rc := tsCopy(reasoning)
		for _, field := range privateReasoningFields {
			delete(rc, field)
		}
		clean["reasoning"] = rc
	}
	if details, ok := msg[reasoningDetails].([]any); ok {
		for _, d := range details {
			if signedDetail(d) {
				delete(clean, reasoningDetails)
				break
			}
		}
	}
	delete(clean, thinkingBlocks)
	if calls, ok := msg["tool_calls"].([]any); ok {
		out := make([]any, len(calls))
		for i, c := range calls {
			copy := withToolMetadata(c, nil)
			if id, ok := copy["id"].(string); ok {
				copy["id"] = strings.SplitN(id, signedIDDelimiter, 2)[0]
			}
			out[i] = copy
		}
		clean["tool_calls"] = out
	}
	if id, ok := clean["tool_call_id"].(string); ok {
		clean["tool_call_id"] = strings.SplitN(id, signedIDDelimiter, 2)[0]
	}
	return clean
}

func toolMetadata(call any) map[string]any {
	fields := map[string]any{}
	c := tsMap(call)
	for _, path := range [][]string{{"extra_content", "google"}, {"provider_specific_fields"}, {"function"}} {
		var cur any = c
		for _, key := range path {
			cur = tsMap(cur)[key]
		}
		value := tsMap(cur)["thought_signature"]
		if isSignature(value) {
			fields[path[0]] = value
		}
	}
	return fields
}

func withToolMetadata(call any, fields map[string]any) map[string]any {
	c := tsMap(call)
	if c == nil {
		return nil
	}
	result := tsCopy(c)
	if fn, ok := c["function"].(map[string]any); ok {
		result["function"] = tsCopy(fn)
	}
	for _, path := range [][]string{{"extra_content", "google"}, {"provider_specific_fields"}, {"function"}} {
		key, sub := path[0], ""
		if len(path) > 1 {
			sub = path[1]
		}
		var original any
		if sub != "" {
			original = tsMap(c[key])[sub]
		} else {
			original = c[key]
		}
		if tsMap(original)["thought_signature"] == nil && fields[key] == nil {
			continue
		}
		target := tsCopy(tsMap(original))
		if fields[key] != nil {
			target["thought_signature"] = fields[key]
		} else {
			delete(target, "thought_signature")
		}
		if sub != "" {
			holder := tsCopy(tsMap(c[key]))
			if holder == nil {
				holder = map[string]any{}
			}
			if len(target) > 0 {
				holder[sub] = target
			} else {
				delete(holder, sub)
			}
			result[key] = holder
		} else {
			result[key] = target
		}
		if m, ok := result[key].(map[string]any); ok && len(m) == 0 {
			delete(result, key)
		}
	}
	return result
}

// IsolateThinkingBlocks removes blocks that a lossy translation must not see.
func IsolateThinkingBlocks(body map[string]any, scope *ThinkingScope) map[string]any {
	messages, ok := body["messages"].([]any)
	if !ok {
		return body
	}
	out := make([]any, 0, len(messages))
	for _, raw := range messages {
		msg := CleanChatMessage(tsMap(raw))
		if msg == nil {
			continue
		}
		if details, ok := tsMap(raw)[reasoningDetails].([]any); ok && scope != nil &&
			scope.Policy.PreserveDetails && scope.SourceFormat == "openai" && scope.Format == "openai" &&
			scope.AllowHistory && msg["role"] == "assistant" && len(details) > 0 && len(details) <= maxThinkingItems {
			hasSigned := false
			for _, d := range details {
				hasSigned = hasSigned || signedDetail(d)
			}
			if hasSigned {
				captured := chatPayload(map[string]any{reasoningDetails: details}, scope.Policy)
				if captured != nil {
					allOK := true
					for _, sig := range captured.Signatures {
						if IssuerMatches(sig, scope) == false {
							allOK = false
							break
						}
					}
					if allOK {
						msg[reasoningDetails] = details
					}
				}
			}
		}
		if msg["role"] == "assistant" && msg["content"] != nil && (isObject(msg["content"]) || isArray(msg["content"])) {
			parts, isArray := msg["content"].([]any)
			if !isArray {
				parts = []any{msg["content"]}
			}
			filtered := make([]any, 0, len(parts))
			for _, part := range parts {
				p := tsMap(part)
				if !thoughtTypes[tsString(p["type"])] {
					filtered = append(filtered, part)
					continue
				}
				if tsString(p["type"]) == "reasoning" {
					continue
				}
				if scope != nil && (scope.Codex || scope.Format == "openai-responses") {
					continue
				}
				value := claudeSignedValue(part)
				if value == nil || tsString(value) == "" {
					if tsString(p["type"]) == "thinking" && p["encrypted_content"] == nil && p["thoughtSignature"] == nil {
						filtered = append(filtered, part)
					}
					continue
				}
				if scope == nil || scope.Format != "claude" || scope.SourceFormat != "claude" ||
					!scope.AllowHistory || scope.Policy.TextOnly {
					continue
				}
				if isSignature(value) && !strings.HasPrefix(value.(string), codexPrefix) && IssuerMatches(value, scope) != false {
					filtered = append(filtered, part)
				}
			}
			dropped := len(filtered) != len(parts)
			if scope != nil && scope.Format == "claude" && dropped {
				for _, p := range parts {
					if isClaudeThinkingBlock(p) && !containsAny(filtered, p) {
						trimmed := filtered[:0]
						for _, f := range filtered {
							if !isClaudeThinkingBlock(f) {
								trimmed = append(trimmed, f)
							}
						}
						filtered = trimmed
						break
					}
				}
			}
			if len(filtered) == 0 && len(parts) > 0 && !hasToolCalls(msg) {
				continue
			}
			copies := make([]any, len(filtered))
			for i, p := range filtered {
				copies[i] = tsCopy(tsMap(p))
			}
			msg["content"] = copies
		}
		out = append(out, msg)
	}
	result := tsCopy(body)
	result["messages"] = out
	return result
}

func hasToolCalls(msg map[string]any) bool {
	calls, ok := msg["tool_calls"].([]any)
	return ok && len(calls) > 0
}

func containsAny(values []any, target any) bool {
	targetJSON, _ := json.Marshal(target)
	for _, v := range values {
		b, _ := json.Marshal(v)
		if bytes.Equal(b, targetJSON) {
			return true
		}
	}
	return false
}

// HistorySeed is the digest of the invariant request prefix.
func HistorySeed(scope *ThinkingScope, body map[string]any) string {
	var textFormat any
	if text := tsMap(body["text"]); text != nil {
		textFormat = text["format"]
	}
	return digest([]any{scopeOwner(scope), body["system"], body["systemInstruction"], body["instructions"],
		body["tools"], body["tool_choice"], body["response_format"], textFormat})
}

func argumentsValue(args any) any {
	if args == nil {
		return map[string]any{}
	}
	if s, ok := args.(string); ok {
		var v any
		if json.Unmarshal([]byte(s), &v) == nil {
			return v
		}
		return s
	}
	return args
}

func turnMarker(message map[string]any, gemini bool) any {
	if gemini {
		parts, ok := message["parts"].([]any)
		if !ok {
			return nil
		}
		for _, p := range parts {
			if !isObject(p) {
				return nil
			}
		}
		calls := []any{}
		var text strings.Builder
		for _, raw := range parts {
			p := tsMap(raw)
			if fc := tsMap(p["functionCall"]); fc != nil {
				args := fc["args"]
				if args == nil {
					args = map[string]any{}
				}
				calls = append(calls, []any{fc["name"], args})
			}
			if !tsBool(p["thought"]) {
				if s, ok := p["text"].(string); ok {
					text.WriteString(s)
				}
			}
		}
		role := tsString(message["role"])
		if role != "model" {
			return []any{role, parts}
		}
		for _, raw := range parts {
			p := tsMap(raw)
			if p["inlineData"] != nil || p["inline_data"] != nil || p["fileData"] != nil || p["functionResponse"] != nil {
				return nil
			}
			if fc := tsMap(p["functionCall"]); fc != nil && tsString(fc["name"]) == "" {
				return nil
			}
		}
		if text.Len() > 0 || len(calls) > 0 {
			return []any{role, text.String(), calls}
		}
		return nil
	}
	role := tsString(message["role"])
	if role != "assistant" {
		return []any{role, message["tool_call_id"], message["name"], message["content"]}
	}
	if calls, exists := message["tool_calls"]; exists && calls != nil {
		list, ok := calls.([]any)
		if !ok || len(list) > maxThinkingItems {
			return nil
		}
		for _, c := range list {
			call := tsMap(c)
			if tsString(call["id"]) == "" || tsString(tsMap(call["function"])["name"]) == "" {
				return nil
			}
		}
	}
	if parts, ok := message["content"].([]any); ok {
		for _, p := range parts {
			ptype := tsString(tsMap(p)["type"])
			if ptype != "text" && !isClaudeThinkingBlock(p) {
				return nil
			}
		}
	}
	calls := []any{}
	if list, ok := message["tool_calls"].([]any); ok {
		for _, c := range list {
			call := tsMap(c)
			id := strings.SplitN(tsString(call["id"]), signedIDDelimiter, 2)[0]
			calls = append(calls, []any{id, tsString(tsMap(call["function"])["name"]),
				argumentsValue(tsMap(call["function"])["arguments"])})
		}
	}
	seen := map[string]bool{}
	for _, c := range calls {
		id := c.([]any)[0].(string)
		if seen[id] {
			return nil
		}
		seen[id] = true
	}
	var text string
	if s, ok := message["content"].(string); ok {
		text = s
	} else if parts, ok := message["content"].([]any); ok {
		var b strings.Builder
		for _, p := range parts {
			if tsString(tsMap(p)["type"]) == "text" {
				b.WriteString(tsString(tsMap(p)["text"]))
			}
		}
		text = b.String()
	}
	if text != "" || len(calls) > 0 {
		return []any{role, text, calls}
	}
	return nil
}

func chatPayload(msg map[string]any, policy ThinkingPolicy) *turnPayload {
	if policy.TextOnly {
		text := tsString(msg[reasoningContent])
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return &turnPayload{Fields: map[string]any{reasoningContent: text}, Calls: []map[string]any{}, Blocks: []storedBlock{}}
	}
	fields := map[string]any{}
	signatures := []any{}
	for _, key := range []string{"reasoning_signature", "reasoning_opaque", "encrypted_content"} {
		if isSignature(msg[key]) {
			fields[key] = msg[key]
			signatures = append(signatures, msg[key])
		}
	}
	if details, ok := msg[reasoningDetails].([]any); ok && len(details) > 0 {
		hasSigned := false
		for _, d := range details {
			hasSigned = hasSigned || signedDetail(d)
		}
		if policy.PreserveDetails || hasSigned {
			if len(details) > maxThinkingItems {
				return nil
			}
			for _, raw := range details {
				part := tsMap(raw)
				if part == nil || isArray(raw) {
					return nil
				}
				if !signedDetail(part) {
					continue
				}
				key := "signature"
				if t := tsString(part["type"]); t != "" {
					key = detailSignatureFields[t]
				}
				if key == "" || !isSignature(part[key]) {
					return nil
				}
				signatures = append(signatures, part[key])
			}
			fields[reasoningDetails] = details
		}
	}
	if blocks, ok := msg[thinkingBlocks].([]any); ok && len(blocks) > 0 {
		for _, block := range blocks {
			value := claudeSignedValue(block)
			if !isSignature(value) {
				return nil
			}
			signatures = append(signatures, value)
		}
		fields[thinkingBlocks] = blocks
	}
	callFields := []map[string]any{}
	if calls, ok := msg["tool_calls"].([]any); ok {
		for _, raw := range calls {
			call := tsMap(raw)
			if call == nil {
				continue
			}
			f := toolMetadata(call)
			if id, ok := call["id"].(string); ok {
				if i := strings.Index(id, signedIDDelimiter); i >= 0 {
					value := id[i+len(signedIDDelimiter):]
					if isSignature(value) {
						f["suffix"] = value
					}
				}
			}
			for _, v := range f {
				signatures = append(signatures, v)
			}
			callFields = append(callFields, f)
		}
	}
	blocks := []storedBlock{}
	if content, ok := msg["content"].([]any); ok {
		for index, raw := range content {
			p := tsMap(raw)
			if tsString(p["type"]) != "thinking" || !isArray(p["thinking"]) || !isSignature(p["signature"]) {
				continue
			}
			signatures = append(signatures, p["signature"])
			blocks = append(blocks, storedBlock{Index: index, Block: p})
		}
	}
	if len(signatures) == 0 && fields[reasoningDetails] == nil {
		return nil
	}
	if text := tsString(msg[reasoningContent]); text != "" {
		for _, key := range []string{"reasoning_opaque", "encrypted_content"} {
			if fields[key] != nil {
				fields[reasoningContent] = text
				break
			}
		}
	}
	return &turnPayload{Fields: fields, Calls: callFields, Blocks: blocks, Signatures: signatures}
}

func geminiPayload(msg map[string]any) *turnPayload {
	entries := []map[string]any{}
	signatures := []any{}
	ordinal := 0
	parts, _ := msg["parts"].([]any)
	for _, raw := range parts {
		part := tsMap(raw)
		if part == nil {
			continue
		}
		key := thoughtField(part)
		entry := map[string]any{}
		if key != "" {
			value := part[key]
			if !isSignature(value) {
				return nil
			}
			signatures = append(signatures, value)
			entry[key] = value
		}
		if fc := tsMap(part["functionCall"]); fc != nil {
			entry["ordinal"] = ordinal
			ordinal++
			entry["id"] = fc["id"]
		} else if tsBool(part["thought"]) {
			if key == "" {
				continue
			}
			entry["thought"] = true
			entry["text"] = part["text"]
		} else if text, ok := part["text"].(string); ok {
			entry["length"] = utf8.RuneCountInString(text)
		} else if key == "" || len(part) != 1 {
			return nil
		}
		entries = append(entries, entry)
	}
	if len(signatures) == 0 {
		return nil
	}
	return &turnPayload{Entries: entries, Signatures: signatures}
}

func applyGemini(turn map[string]any, payload *turnPayload) map[string]any {
	partsAll, _ := turn["parts"].([]any)
	for _, raw := range partsAll {
		p := tsMap(raw)
		if thoughtField(p) != "" || tsBool(p["thought"]) {
			return turn
		}
	}
	calls := []any{}
	for _, raw := range partsAll {
		if tsMap(raw)["functionCall"] != nil {
			calls = append(calls, raw)
		}
	}
	var text strings.Builder
	for _, raw := range partsAll {
		text.WriteString(tsString(tsMap(raw)["text"]))
	}
	textValue := text.String()
	textRunes := []rune(textValue)
	parts := []any{}
	cursor := 0
	for _, entry := range payload.Entries {
		part := tsCopy(entry)
		if ordinal, ok := tsIntOK(entry["ordinal"]); ok {
			if ordinal < 0 || ordinal >= len(calls) {
				return turn
			}
			call := tsMap(calls[ordinal])
			fc := tsMap(call["functionCall"])
			if id := tsString(entry["id"]); id != "" && tsString(fc["id"]) != "" && id != tsString(fc["id"]) {
				return turn
			}
			merged := tsCopy(call)
			for k, v := range part {
				merged[k] = v
			}
			parts = append(parts, merged)
			continue
		}
		if length, ok := tsIntOK(entry["length"]); ok {
			if cursor+length > len(textRunes) {
				return turn
			}
			part["text"] = string(textRunes[cursor : cursor+length])
			cursor += length
		}
		parts = append(parts, part)
	}
	if cursor != len(textRunes) {
		return turn
	}
	result := tsCopy(turn)
	result["parts"] = parts
	return result
}

func applyChat(msg map[string]any, payload *turnPayload, policy ThinkingPolicy) map[string]any {
	if policy.TextOnly && strings.TrimSpace(tsString(msg[reasoningContent])) != "" {
		return msg
	}
	result := tsCopy(msg)
	for k, v := range payload.Fields {
		result[k] = v
	}
	if policy.PreserveDetails {
		if details, ok := msg[reasoningDetails].([]any); ok && len(details) > 0 {
			result[reasoningDetails] = details
		}
	}
	if len(payload.Calls) > 0 {
		calls, _ := msg["tool_calls"].([]any)
		restored := make([]any, len(calls))
		for i, raw := range calls {
			call := withToolMetadata(raw, payload.Calls[i])
			if suffix := tsString(payload.Calls[i]["suffix"]); suffix != "" {
				call["id"] = tsString(call["id"]) + signedIDDelimiter + suffix
			}
			restored[i] = call
		}
		result["tool_calls"] = restored
	}
	if len(payload.Blocks) > 0 {
		var content []any
		if list, ok := msg["content"].([]any); ok {
			content = append([]any{}, list...)
		} else {
			content = []any{map[string]any{"type": "text", "text": msg["content"]}}
		}
		for _, entry := range payload.Blocks {
			if entry.Index > len(content) {
				return msg
			}
			content = append(content, nil)
			copy(content[entry.Index+1:], content[entry.Index:])
			content[entry.Index] = entry.Block
		}
		result["content"] = content
	}
	return result
}

// PrepareSignedTurns restores stored signatures for chat/responses/gemini history.
func PrepareSignedTurns(body map[string]any, scope *ThinkingScope) {
	if scope == nil || (scope.Policy.Adapter != "chat" && !scope.Gemini) || (!scope.Capture && !scope.Gemini) {
		return
	}
	target := body
	if scope.Gemini && tsMap(body["request"]) != nil {
		target = tsCopy(tsMap(body["request"]))
		body["request"] = target
	}
	key := "messages"
	if scope.Gemini {
		key = "contents"
	}
	list, ok := target[key].([]any)
	if !ok {
		return
	}
	prefix := ""
	if scope.Capture {
		prefix = HistorySeed(scope, target)
	}
	signedIDs := map[string]string{}
	out := make([]any, len(list))
	for i, raw := range list {
		msg := tsMap(raw)
		if msg == nil {
			out[i] = raw
			continue
		}
		assistant := tsString(msg["role"]) == "assistant"
		if scope.Gemini {
			assistant = tsString(msg["role"]) == "model"
		}
		clean := msg
		if scope.Gemini {
			if parts, ok := msg["parts"].([]any); ok {
				clean = tsCopy(msg)
				cleanParts := make([]any, len(parts))
				for j, pRaw := range parts {
					value := thoughtValue(pRaw)
					if value == nil || (assistant && scope.AllowHistory && isSignature(value) && IssuerMatches(value, scope) != false) {
						cleanParts[j] = pRaw
						continue
					}
					copy := tsCopy(tsMap(pRaw))
					for _, field := range thoughtFields {
						delete(copy, field)
					}
					cleanParts[j] = copy
				}
				clean["parts"] = cleanParts
			}
		}
		if prefix == "" {
			out[i] = clean
			continue
		}
		visible := turnMarker(clean, scope.Gemini)
		if visible == nil {
			prefix = ""
			out[i] = clean
			continue
		}
		prefix = digest([]any{prefix, visible})
		if !assistant {
			if tsString(msg["role"]) == "tool" {
				if signed, ok := signedIDs[tsString(msg["tool_call_id"])]; ok {
					delete(signedIDs, tsString(msg["tool_call_id"]))
					copy := tsCopy(clean)
					copy["tool_call_id"] = signed
					out[i] = copy
					continue
				}
			}
			out[i] = clean
			continue
		}
		if !scope.Replay {
			out[i] = clean
			continue
		}
		saved := readTurnPayload(readThinking(thinkingTurnKind, prefix))
		if saved == nil {
			out[i] = clean
			continue
		}
		if scope.Gemini {
			out[i] = applyGemini(clean, saved)
			continue
		}
		if scope.Policy.TextOnly {
			if tools, ok := target["tools"].([]any); !ok || len(tools) == 0 {
				out[i] = clean
				continue
			}
			if tsString(tsMap(target["thinking"])["type"]) == "disabled" {
				out[i] = clean
				continue
			}
		}
		restored := applyChat(clean, saved, scope.Policy)
		if calls, ok := restored["tool_calls"].([]any); ok {
			cleanCalls, _ := clean["tool_calls"].([]any)
			for j, callRaw := range calls {
				callID := tsString(tsMap(callRaw)["id"])
				if j < len(cleanCalls) {
					oldID := tsString(tsMap(cleanCalls[j])["id"])
					if oldID != "" && callID != oldID {
						signedIDs[oldID] = callID
					}
				}
			}
		}
		out[i] = restored
	}
	target[key] = out
	scope.Prefix = prefix
}

func readTurnPayload(value any) *turnPayload {
	switch v := value.(type) {
	case *turnPayload:
		return v
	case map[string]any:
		out := &turnPayload{}
		if fields := tsMap(v["fields"]); fields != nil {
			out.Fields = fields
		}
		if calls, ok := v["calls"].([]any); ok {
			for _, c := range calls {
				out.Calls = append(out.Calls, tsMap(c))
			}
		}
		if blocks, ok := v["blocks"].([]any); ok {
			for _, b := range blocks {
				bm := tsMap(b)
				index, _ := tsIntOK(bm["index"])
				out.Blocks = append(out.Blocks, storedBlock{Index: index, Block: tsMap(bm["block"])})
			}
		}
		if entries, ok := v["entries"].([]any); ok {
			for _, e := range entries {
				out.Entries = append(out.Entries, tsMap(e))
			}
		}
		return out
	default:
		return nil
	}
}
