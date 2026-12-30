package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/tokensaver"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// requestDetail collects what the Usage page's Details tab shows about one
// attempt (9router requestDetailsRepo.js). It is only stored when the operator
// turned it on in Settings, and never holds prompts or answers: 9router stores
// them but its API hides them again.
type requestDetail struct {
	s       *ChatService
	req     *request
	started time.Time
	asked   string // the model with its reasoning level: levels differ in speed
	d       usage.Detail
}

func (s *ChatService) newDetail(req *request, ref catalog.ModelRef, connID string, stream bool) *requestDetail {
	return &requestDetail{s: s, req: req, started: s.d.Clock.Now(), d: usage.Detail{Provider: ref.Provider, Model: ref.Model,
		ConnectionID: connID, Endpoint: req.cmd.Endpoint, Stream: stream}}
}

func (r *requestDetail) setPxpipe(ev *tokensaver.PxpipeEvent) {
	if ev != nil {
		b, _ := json.Marshal(ev)
		r.d.Pxpipe = string(b)
	}
}

func (r *requestDetail) save(status int, tokens usage.TokenUsage, ttft time.Duration) {
	on, keep := r.req.settings.DetailLog()
	if !on || r.s.d.Usage == nil {
		return
	}
	now := r.s.d.Clock.Now()
	var id [4]byte
	_, _ = rand.Read(id[:])
	d := r.d
	d.ID = now.UTC().Format("2006-01-02T15:04:05.000Z") + "-" + hex.EncodeToString(id[:])
	d.Timestamp, d.Status, d.Tokens = now, status, tokens
	d.TTFTMs, d.LatencyMs = ttft.Milliseconds(), now.Sub(r.started).Milliseconds()
	if status < 400 && ttft == 0 { // a JSON answer arrives at once
		d.TTFTMs = d.LatencyMs
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.s.d.Usage.SaveDetail(ctx, d, keep); err != nil {
		r.s.d.Logger.Error("save request detail", "err", err)
	}
}

// timed notes how fast the model answered; first is 0 for a JSON answer.
func (r *requestDetail) timed(tokens usage.TokenUsage, first time.Duration) {
	now := r.s.d.Clock.Now()
	r.s.speeds.Add(r.asked, routing.SpeedSample{First: first, Total: now.Sub(r.started), Tokens: tokens.Completion}, now)
}

// inputEstimate guesses the prompt size at ~4 characters per token.
func (r *requestDetail) inputEstimate() int64 {
	return int64(countChars(r.req.cmd.Body)+3) / 4
}

// answerChars counts the text one upstream event adds to the answer.
func answerChars(m map[string]any) int {
	n := 0
	for _, c := range asSlice(m["choices"]) { // OpenAI
		d := asMap(asMap(c)["delta"])
		n += len(asString(d["content"])) + len(asString(d["reasoning_content"]))
		for _, t := range asSlice(d["tool_calls"]) {
			n += len(asString(asMap(asMap(t)["function"])["arguments"]))
		}
	}
	switch d := m["delta"].(type) {
	case string: // Responses
		n += len(d)
	case map[string]any: // Claude
		n += len(asString(d["text"])) + len(asString(d["thinking"])) + len(asString(d["partial_json"]))
	}
	if r := asMap(m["response"]); r["candidates"] != nil { // Gemini CLI envelope
		m = r
	}
	for _, c := range asSlice(m["candidates"]) {
		for _, p := range asSlice(asMap(asMap(c)["content"])["parts"]) {
			n += len(asString(asMap(p)["text"]))
		}
	}
	return n
}
