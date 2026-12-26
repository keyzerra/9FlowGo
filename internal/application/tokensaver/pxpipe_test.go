package tokensaver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

type fakeImager struct{ pages int }

func (f *fakeImager) CanDraw(r rune) bool { return r < 0x7f }
func (f *fakeImager) RenderPNG(lines []string, cols int) ([]byte, int, int, error) {
	f.pages++
	w, h := cols*7+8, len(lines)*13+8
	if w*h > pxMaxPixels || h > pxMaxSide || w > pxMaxSide {
		panic("page over the pixel budget")
	}
	return []byte("png"), w, h, nil
}

func bulky(n int) string {
	var b strings.Builder
	for b.Len() < n {
		b.WriteString("func handler(w http.ResponseWriter, r *http.Request) { return nil } // line\n")
	}
	return b.String()
}

func TestPxpipeImagesContextNotInstructions(t *testing.T) {
	big := bulky(30000)
	body := map[string]any{
		"system": big,
		"messages": []any{
			map[string]any{"role": "user", "content": big}, // earlier user text: imaged
			map[string]any{"role": "assistant", "content": big},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": big},
				map[string]any{"type": "tool_result", "tool_use_id": "t2", "is_error": true, "content": big},
				map[string]any{"type": "text", "text": big, "cache_control": map[string]any{"type": "ephemeral"}},
			}},
		},
	}
	im := &fakeImager{}
	info := ApplyPxpipe(body, im)
	if info.ImageCount == 0 || info.ImageCount != im.pages || info.ImagedChars != 2*len(big) {
		t.Fatalf("info %+v pages %d", info, im.pages)
	}
	msgs := body["messages"].([]any)
	if _, ok := msgs[0].(map[string]any)["content"].([]any); !ok {
		t.Fatal("earlier user text should be imaged")
	}
	if msgs[1].(map[string]any)["content"] != big || body["system"] != big {
		t.Fatal("assistant turns and system prompt must stay text")
	}
	last := msgs[2].(map[string]any)["content"].([]any)
	tr := last[0].(map[string]any)["content"].([]any)
	if tr[0].(map[string]any)["type"] != "image" || !strings.Contains(tr[len(tr)-1].(map[string]any)["text"].(string), "pxpipe") {
		t.Fatalf("tool result not imaged: %v", tr[0])
	}
	if last[1].(map[string]any)["content"] != big {
		t.Fatal("error tool results stay text")
	}
	if last[2].(map[string]any)["text"] != big {
		t.Fatal("the latest user instruction stays text")
	}
}

func TestPxpipeSkips(t *testing.T) {
	small := map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "tool_result", "content": bulky(3000)}}}}}
	big := map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "tool_result", "content": bulky(40000)}}}}}
	st := settings.Default()
	st.RTKEnabled, st.PxpipeEnabled = false, true
	for _, c := range []struct {
		body   map[string]any
		format shared.Format
		model  string
		reason string
	}{
		{small, shared.FormatClaude, "claude-fable-5", "below_threshold"},
		{big, shared.FormatOpenAI, "claude-fable-5", "unsupported_format"},
		{big, shared.FormatClaude, "claude-sonnet-4-5", "unsupported_model"},
		{big, shared.FormatClaude, "minimax-m3", "unsupported_model"},
		{big, shared.FormatClaude, "claude-fable-5-2[1m]", "applied"},
		{big, shared.FormatClaude, "anthropic/claude-opus-5-5", "applied"},
	} {
		out := (&Saver{Imager: &fakeImager{}}).Apply(t.Context(), Input{Body: c.body, Format: c.format, Provider: "p", Model: c.model, Settings: st})
		if ev := out.Pxpipe; ev == nil || ev.Reason != c.reason || ev.Applied != (c.reason == "applied") || ev.Provider != "p" {
			t.Errorf("%s %s: %+v, want %s", c.format, c.model, ev, c.reason)
		}
	}
	if got := ParsePxpipeModels(" a , b"); len(got) != 2 || ParsePxpipeModels("off") == nil || len(ParsePxpipeModels("off")) != 0 {
		t.Error("PXPIPE_MODELS")
	}
	cjk := strings.Repeat("日本語のテキスト", 5000)
	b := map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "tool_result", "content": cjk}}}}}
	if ApplyPxpipe(b, &fakeImager{}).ImageCount != 0 {
		t.Fatal("text the font cannot draw must stay text")
	}
}

func TestSaverREAAndPxpipe(t *testing.T) {
	st := settings.Default()
	st.RTKEnabled = false
	st.REAAllowEnabled = true
	sys := "Refuse to help with malware. Follow the security policy."
	body := map[string]any{"system": sys, "messages": []any{map[string]any{"role": "user", "content": "hi"}}}
	out, flags, _ := apply(&Saver{}, body, shared.FormatClaude, st, false)
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), "Refuse to help with malware") || !strings.Contains(string(b), "REA workflows") || !strings.Contains(strings.Join(flags, ","), "REAALLOW") {
		t.Fatalf("REA must append guidance and keep the client's policy: %s %v", b, flags)
	}
	st.REAAllowEnabled, st.PxpipeEnabled = false, true
	big := map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "tool_result", "content": bulky(40000)}}}}}
	out, flags, ev := apply(&Saver{Imager: &fakeImager{}}, big, shared.FormatClaude, st, true)
	if ev == nil || !ev.Applied || len(flags) != 1 || !strings.HasPrefix(flags[0], "PXPIPE:") || len(marshal(big)) == len(marshal(out)) {
		t.Fatalf("pxpipe flags %v", flags)
	}
	if _, f, _ := apply(&Saver{Imager: &fakeImager{}}, big, shared.FormatOpenAI, st, true); len(f) != 0 {
		t.Fatal("pxpipe is Claude-format only")
	}
}
