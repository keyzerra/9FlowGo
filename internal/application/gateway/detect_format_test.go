package gateway

import (
	"encoding/json"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func TestDetectFormat(t *testing.T) {
	for body, want := range map[string]shared.Format{
		`{"messages":[{"role":"user","content":"hi"}]}`:              shared.FormatOpenAI,
		`{"system":"s","messages":[{"role":"user","content":"hi"}]}`: shared.FormatClaude,
		`{"system":"s","user":"u","messages":[]}`:                    shared.FormatOpenAI, // only OpenAI has "user"
		`{"system":"s"}`: shared.FormatOpenAI,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"a"},{"type":"tool_result","tool_use_id":"x"}]}]}`:               shared.FormatClaude,
		`{"model":"a/b","messages":[{"role":"user","content":[{"type":"text","text":"a"},{"type":"tool_result","tool_use_id":"x"}]}]}`: shared.FormatOpenAI,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"a"},{"type":"image_url","image_url":{"url":"u"}}]}]}`:           shared.FormatOpenAI,
		`{"input":"hi"}`:  shared.FormatOpenAIResponses,
		`{"input":[]}`:    shared.FormatOpenAIResponses,
		`{"input":""}`:    shared.FormatOpenAI,
		`{"contents":[]}`: shared.FormatGemini,
		`{"userAgent":"antigravity","request":{"contents":[1]}}`: shared.FormatAntigravity,
	} {
		var b map[string]any
		if err := json.Unmarshal([]byte(body), &b); err != nil {
			t.Fatal(err)
		}
		if got := DetectFormat(b); got != want {
			t.Errorf("%s: %s, want %s", body, got, want)
		}
	}
}
