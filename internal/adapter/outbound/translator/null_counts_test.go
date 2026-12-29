package translator

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

func TestNullTokenCounts(t *testing.T) {
	in := `{"choices":[{"delta":{"content":"\"audio_tokens\": null"}}],"usage":{"total_tokens":3,"completion_tokens_details":{"audio_tokens":null,"reasoning_tokens": null},"prompt_tokens_details":null}}`
	want := `{"choices":[{"delta":{"content":"\"audio_tokens\": null"}}],"usage":{"total_tokens":3,"completion_tokens_details":{"audio_tokens":0,"reasoning_tokens":0},"prompt_tokens_details":null}}`
	got, err := New().NewStreamTranslator(shared.FormatOpenAI, shared.FormatOpenAI, "m").Event(port.SSEEvent{Data: in})
	if err != nil || string(got) != "data: "+want+"\n\n" {
		t.Errorf("stream: %s %v", got, err)
	}
	if b, _, err := New().TranslateResponse(shared.FormatOpenAI, shared.FormatOpenAI, "m", []byte(in)); err != nil || string(b) != want {
		t.Errorf("answer: %s %v", b, err)
	}
}
