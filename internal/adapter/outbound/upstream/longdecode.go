package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/utils/geminiLongDecode.js: Gemini long decode
// over REST. One request ("hop") returns at most 64K tokens; when the model
// still has max_output_tokens budget the candidate ends with finishReason
// "CONTINUATION" plus a continuationToken, and the gateway re-sends the
// identical request carrying that token until any other finish reason.

const (
	geminiHopOutputTokens     = 65536
	geminiLongDecodeMaxOutput = 1048576
	geminiFinishContinuation  = "CONTINUATION"
	geminiFinishMaxTokens     = "MAX_TOKENS"
	geminiMaxHops             = 20
)

// geminiLongDecodeCaps mirrors the longDecode capability entries:
// provider "gemini" overrides first, then the model patterns.
func geminiLongDecodeCaps(provider, model string) (ok bool, nonStreamHop int) {
	m := strings.ToLower(model)
	if provider == "gemini" {
		switch m {
		case "gemini-4-carbon":
			return true, 32768
		case "gemini-4-neon":
			return true, 0
		}
	}
	if provider == "antigravity" && strings.Contains(m, "gemini-helium") {
		return false, 0 // Cloud Code's Helium has no long decode
	}
	if strings.Contains(m, "gemini-4-hydrogen") || strings.Contains(m, "gemini-helium") {
		return true, 0
	}
	return false, 0
}

// geminiLongDecodeHops is 0 unless the caller asked for more than one hop
// can return.
func geminiLongDecodeHops(provider, model string, body []byte, stream bool) int {
	ok, nonStream := geminiLongDecodeCaps(provider, model)
	if !ok {
		return 0
	}
	var b struct {
		GenerationConfig struct {
			MaxOutputTokens json.Number `json:"maxOutputTokens"`
		} `json:"generationConfig"`
	}
	if json.Unmarshal(body, &b) != nil {
		return 0
	}
	req, err := b.GenerationConfig.MaxOutputTokens.Float64()
	if err != nil || req == 0 {
		return 0
	}
	limit := geminiHopOutputTokens
	if !stream && nonStream > 0 {
		limit = nonStream
	}
	if req <= float64(limit) {
		return 0
	}
	return max(geminiMaxHops, (geminiLongDecodeMaxOutput+limit-1)/limit)
}

func (e *HTTPExecutor) withGeminiLongDecode(ctx context.Context, call port.UpstreamCall, resp *port.UpstreamResponse) *port.UpstreamResponse {
	if call.Provider.Format != shared.FormatGemini {
		return resp
	}
	maxHops := geminiLongDecodeHops(call.Provider.ID, call.Model, call.Body, call.Stream)
	if maxHops == 0 {
		return resp
	}
	nextHop := func(token string) io.ReadCloser {
		var body map[string]any
		if json.Unmarshal(call.Body, &body) != nil {
			return nil
		}
		body["continuationToken"] = token
		b, _ := json.Marshal(body)
		c := call
		c.Body = b
		r, err := e.executeOnce(ctx, c)
		if err != nil {
			slog.Warn("LONG_DECODE continuation hop error", "err", err)
			return nil
		}
		if r.Status >= 300 {
			detail, _ := io.ReadAll(io.LimitReader(r.Body, 200))
			r.Body.Close()
			slog.Warn("LONG_DECODE continuation hop failed", "status", r.Status, "detail", string(detail))
			return nil
		}
		return r.Body
	}
	if call.Stream {
		out := *resp
		out.Body = continueGeminiStream(ctx, resp.Body, nextHop, maxHops)
		return &out
	}
	out := *resp
	out.Body = continueGeminiJSON(resp.Body, nextHop, maxHops)
	return &out
}

// unwrapGemini returns the inner response of an { response: {...} } envelope.
func unwrapGemini(o map[string]any) (map[string]any, bool) {
	if _, ok := o["candidates"]; !ok {
		if r, ok := o["response"].(map[string]any); ok {
			return r, true
		}
	}
	return o, false
}

func readContinuation(resp map[string]any) (cand map[string]any, token string) {
	cands, _ := resp["candidates"].([]any)
	if len(cands) > 0 {
		cand, _ = cands[0].(map[string]any)
	}
	if cand != nil && cand["finishReason"] == geminiFinishContinuation {
		token, _ = cand["continuationToken"].(string)
		if token == "" {
			token, _ = resp["continuationToken"].(string)
		}
	}
	return cand, token
}

// addGeminiUsage sums numeric usage fields; non-numeric fields keep the latest.
func addGeminiUsage(total map[string]any, usage any) map[string]any {
	out := map[string]any{}
	for k, v := range total {
		out[k] = v
	}
	u, ok := usage.(map[string]any)
	if !ok {
		return out
	}
	for k, v := range u {
		if n, ok := v.(float64); ok {
			prev, _ := out[k].(float64)
			out[k] = prev + n
		} else {
			out[k] = v
		}
	}
	return out
}

func continueGeminiJSON(first io.ReadCloser, nextHop func(string) io.ReadCloser, maxHops int) io.ReadCloser {
	raw, _ := io.ReadAll(first)
	first.Close()
	var root map[string]any
	if json.Unmarshal(raw, &root) != nil || root == nil {
		return io.NopCloser(bytes.NewReader(raw))
	}
	firstResp, isWrapped := unwrapGemini(root)
	cand, token := readContinuation(firstResp)
	var parts []any
	role := "model"
	if cand != nil {
		c, _ := cand["content"].(map[string]any)
		p, _ := c["parts"].([]any)
		parts = append(parts, p...)
		if r, _ := c["role"].(string); r != "" {
			role = r
		}
	}
	usage := addGeminiUsage(nil, firstResp["usageMetadata"])
	last := firstResp
	hops := 1
	for token != "" && hops < maxHops {
		body := nextHop(token)
		if body == nil {
			break
		}
		b, _ := io.ReadAll(body)
		body.Close()
		var next map[string]any
		if json.Unmarshal(b, &next) != nil || next == nil {
			slog.Warn("LONG_DECODE continuation hop returned invalid JSON")
			break
		}
		next, _ = unwrapGemini(next)
		hops++
		cand, token = readContinuation(next)
		if cand != nil {
			c, _ := cand["content"].(map[string]any)
			p, _ := c["parts"].([]any)
			parts = append(parts, p...)
		}
		usage = addGeminiUsage(usage, next["usageMetadata"])
		last = next
	}
	if hops > 1 {
		slog.Info("LONG_DECODE joined hops", "hops", hops)
	}
	cands, _ := last["candidates"].([]any)
	lastCand := map[string]any{}
	if len(cands) > 0 {
		if c, ok := cands[0].(map[string]any); ok {
			for k, v := range c {
				lastCand[k] = v
			}
		}
	}
	content := map[string]any{}
	if c, ok := lastCand["content"].(map[string]any); ok {
		for k, v := range c {
			content[k] = v
		}
	}
	if parts == nil {
		parts = []any{}
	}
	content["role"], content["parts"] = role, parts
	lastCand["content"] = content
	if lastCand["finishReason"] == geminiFinishContinuation {
		lastCand["finishReason"] = geminiFinishMaxTokens
	}
	merged := map[string]any{}
	for k, v := range last {
		merged[k] = v
	}
	newCands := []any{lastCand}
	if len(cands) > 1 {
		newCands = append(newCands, cands[1:]...)
	}
	merged["candidates"] = newCands
	if len(usage) > 0 {
		merged["usageMetadata"] = usage
	}
	var out any = merged
	if isWrapped {
		r := map[string]any{}
		for k, v := range root {
			r[k] = v
		}
		r["response"] = merged
		out = r
	}
	b, _ := json.Marshal(out)
	return io.NopCloser(bytes.NewReader(b))
}

// continueGeminiStream pipes each hop's SSE events through, hides the
// intermediate CONTINUATION finish, starts the next hop when one ends and
// offsets each hop's cumulative usageMetadata by the earlier hops' totals.
func continueGeminiStream(ctx context.Context, first io.ReadCloser, nextHop func(string) io.ReadCloser, maxHops int) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		body := first
		defer func() { body.Close() }()
		var pending string
		usageBase := map[string]any{}
		var hopUsage any
		wrapped := false
		hops := 1
		transform := func(line string) string {
			line = strings.TrimSuffix(line, "\r")
			if !strings.HasPrefix(line, "data:") {
				return line + "\n"
			}
			var obj map[string]any
			if json.Unmarshal([]byte(strings.TrimLeft(line[5:], " \t")), &obj) != nil || obj == nil {
				return line + "\n"
			}
			resp, w := unwrapGemini(obj)
			if w {
				wrapped = true
			}
			cand, token := readContinuation(resp)
			if token != "" {
				pending = token
				delete(cand, "finishReason")
			} else if cand != nil && cand["finishReason"] == geminiFinishContinuation {
				cand["finishReason"] = geminiFinishMaxTokens
			}
			if cand != nil {
				delete(cand, "continuationToken")
			}
			delete(resp, "continuationToken")
			if u, ok := resp["usageMetadata"]; ok && u != nil {
				hopUsage = u
				resp["usageMetadata"] = addGeminiUsage(usageBase, u)
			}
			b, _ := json.Marshal(obj)
			return "data: " + string(b) + "\n"
		}
		truncated := func() string {
			resp := map[string]any{"candidates": []any{map[string]any{"finishReason": geminiFinishMaxTokens, "index": 0}}}
			if u := addGeminiUsage(usageBase, hopUsage); len(u) > 0 {
				resp["usageMetadata"] = u
			}
			var o any = resp
			if wrapped {
				o = map[string]any{"response": resp}
			}
			b, _ := json.Marshal(o)
			return "data: " + string(b) + "\n\n"
		}
		for {
			br := bufio.NewReaderSize(body, 64<<10)
			for {
				line, err := br.ReadString('\n')
				if len(line) > 0 {
					if _, werr := io.WriteString(pw, transform(strings.TrimSuffix(line, "\n"))); werr != nil {
						return
					}
				}
				if err != nil {
					if err != io.EOF {
						pw.CloseWithError(err)
						return
					}
					break
				}
			}
			if pending == "" {
				if hops > 1 {
					slog.Info("LONG_DECODE streamed hops", "hops", hops)
				}
				pw.Close()
				return
			}
			token := pending
			pending = ""
			var next io.ReadCloser
			if hops < maxHops && ctx.Err() == nil {
				next = nextHop(token)
			}
			if next == nil {
				io.WriteString(pw, truncated())
				pw.Close()
				return
			}
			usageBase = addGeminiUsage(usageBase, hopUsage)
			hopUsage = nil
			body.Close()
			body = next
			hops++
		}
	}()
	return pr
}
