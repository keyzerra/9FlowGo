package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/executors/zed.js — cloud.zed.dev/completions,
// a multi-format proxy (Anthropic / OpenAI Responses / Google / xAI) with an
// NDJSON {event}/{status}/[DONE] stream, converted to OpenAI chunks.

func init() { customExecutors[catalog.ExecutorZed] = (*HTTPExecutor).executeZed }

// Wire values of the `provider` field (Zed's own /models spellings).
const (
	zedAnthropic = "anthropic"
	zedOpenAI    = "open_ai"
	zedGoogle    = "google"
	zedXAI       = "x_ai"
)

// normalizeZedProvider mirrors normalizeZedProvider.
func normalizeZedProvider(value any, model string) string {
	switch strings.ToLower(jsString(value)) {
	case "anthropic":
		return zedAnthropic
	case "openai", "open_ai":
		return zedOpenAI
	case "google", "gemini":
		return zedGoogle
	case "xai", "x_ai", "x-ai":
		return zedXAI
	}
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "claude"):
		return zedAnthropic
	case strings.Contains(m, "gemini"):
		return zedGoogle
	case strings.Contains(m, "grok") || strings.Contains(m, "xai"):
		return zedXAI
	}
	return zedOpenAI
}

func zedProviderFormat(provider string) shared.Format {
	switch provider {
	case zedAnthropic:
		return shared.FormatClaude
	case zedGoogle:
		return shared.FormatGemini
	case zedOpenAI:
		return shared.FormatOpenAIResponses
	}
	return shared.FormatOpenAI
}

func (e *HTTPExecutor) zedResolveProvider(ctx context.Context, call port.UpstreamCall, model string) string {
	cat, err := e.resolveZedModels(ctx, call, false)
	if err != nil {
		return normalizeZedProvider(nil, model)
	}
	raw := cat.rawByID[model]
	if raw == nil {
		if fresh, err := e.resolveZedModels(ctx, call, true); err == nil {
			raw = fresh.rawByID[model]
		}
	}
	return normalizeZedProvider(raw["provider"], model)
}

func zedErrorChunk(model, message string) []byte {
	b, _ := json.Marshal(map[string]any{
		"id": fmt.Sprintf("chatcmpl-zed-error-%d", time.Now().UnixMilli()), "object": "chat.completion.chunk",
		"created": time.Now().Unix(), "model": model,
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "[Zed error] " + message}, "finish_reason": "stop"}},
	})
	return append(append([]byte("data: "), b...), '\n', '\n')
}

// zedStatus mirrors normalizeStatus.
func zedStatus(v any) map[string]any {
	switch s := v.(type) {
	case string:
		return map[string]any{"type": s}
	case map[string]any:
		for k, inner := range s {
			if im, ok := inner.(map[string]any); ok {
				out := map[string]any{"type": k}
				for kk, vv := range im {
					out[kk] = vv
				}
				return out
			}
			break
		}
		return s
	}
	return nil
}

func (e *HTTPExecutor) executeZed(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	if call.Action == port.ActionListModels {
		cat, err := e.resolveZedModels(ctx, call, false)
		if err != nil {
			return errorResponse(http.StatusBadGateway, err.Error()), nil
		}
		return jsonResult(map[string]any{"data": cat.models})
	}
	tr, bad := e.translatorOrErr()
	if bad != nil {
		return bad, nil
	}
	var body map[string]any
	if err := json.Unmarshal(call.Body, &body); err != nil {
		return errorResponse(http.StatusBadRequest, "invalid request body"), nil
	}
	model := call.Model
	provider := e.zedResolveProvider(ctx, call, model)
	format := zedProviderFormat(provider)
	var preq map[string]any
	if format == shared.FormatOpenAI {
		preq = shallowCopy(body)
		preq["model"] = model
		preq["stream"] = call.Stream
	} else {
		r, err := tr.TranslateRequest(shared.FormatOpenAI, format, model, shallowCopy(body), true)
		if err != nil {
			return errorResponse(http.StatusBadRequest, err.Error()), nil
		}
		preq = r
		if format == shared.FormatGemini {
			delete(preq, "safetySettings")
		}
		if format == shared.FormatOpenAIResponses {
			preq["model"] = model
			preq["stream"] = true
		}
		delete(preq, "_toolNameMap")
	}
	threadID := body["thread_id"]
	if threadID == nil {
		if sid := ExtractClientSessionID(call.ClientHeaders, body, "zed", false); sid != "" {
			threadID = sid
		}
	}
	payload := map[string]any{"thread_id": threadID, "prompt_id": body["prompt_id"], "provider": provider, "model": model, "provider_request": preq}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	resp, err := e.zedLLMFetch(ctx, call, http.MethodPost, "/completions", map[string]string{
		"Content-Type": "application/json", "Accept": "application/x-ndjson, text/event-stream, */*",
		"User-Agent": "9router/zed", "x-zed-version": "0.200.0",
		zedHdrSupportsStatus: "true", zedHdrSupportsEnded: "true",
	}, raw)
	if err != nil {
		return errorResponse(http.StatusBadGateway, err.Error()), nil
	}
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		return errorResponse(resp.StatusCode, zedErrorMessage(resp, b)), nil
	}
	return &port.UpstreamResponse{Status: resp.StatusCode, ContentType: "text/event-stream",
		Body: zedWrapStream(resp.Body, tr, format, model)}, nil
}

// zedErrorMessage mirrors ZedExecutor.parseError.
func zedErrorMessage(resp *http.Response, b []byte) string {
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	errObj := asMapAny(v["error"])
	code := firstNonEmptyStr(jsString(v["code"]), jsString(errObj["code"]))
	msg := firstNonEmptyStr(jsString(v["message"]), jsString(errObj["message"]), string(b), resp.Status)
	if code == "trial_blocked" {
		return "Zed trial access is blocked upstream. The account can list hosted models, but Zed is refusing completions until trial/billing access is enabled or unblocked. Zed says: " + msg
	}
	if code != "" {
		return "Zed " + code + ": " + msg
	}
	if msg == "" {
		return fmt.Sprintf("Zed upstream error: %d", resp.StatusCode)
	}
	return msg
}

// zedWrapStream mirrors wrapZedCompletionStream.
func zedWrapStream(upstream io.ReadCloser, tr port.Translator, format shared.Format, model string) io.ReadCloser {
	pr, pw := io.Pipe()
	st := tr.NewStreamTranslator(format, shared.FormatOpenAI, model)
	go func() {
		defer upstream.Close()
		done := false
		write := func(b []byte) bool {
			if len(b) == 0 {
				return true
			}
			_, err := pw.Write(b)
			return err == nil
		}
		finish := func() {
			if done {
				return
			}
			done = true
			tail := st.Finish()
			write(tail)
			if !bytes.Contains(tail, []byte("[DONE]")) {
				write([]byte("data: [DONE]\n\n"))
			}
		}
		sc := bufio.NewScanner(upstream)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		for sc.Scan() && !done {
			text := strings.TrimSpace(strings.TrimSuffix(sc.Text(), "\r"))
			if text == "" {
				continue
			}
			if strings.HasPrefix(text, "data:") {
				text = strings.TrimLeft(text[5:], " \t")
			}
			if text == "[DONE]" {
				finish()
				break
			}
			var parsed map[string]any
			if json.Unmarshal([]byte(text), &parsed) != nil {
				continue
			}
			var event any = parsed
			if ev, ok := parsed["event"]; ok {
				event = ev
			} else if s, ok := parsed["status"]; ok {
				status := zedStatus(s)
				if status["type"] == "failed" || status["failed"] != nil {
					failed := asMapAny(status["failed"])
					if failed == nil {
						failed = status
					}
					msg := firstNonEmptyStr(jsString(failed["message"]), jsString(failed["error"]), jsString(failed["code"]), "request failed")
					write(zedErrorChunk(model, msg))
					finish()
				} else if status["type"] == "stream_ended" {
					finish()
				}
				continue
			}
			if format == shared.FormatOpenAI {
				b, _ := json.Marshal(event)
				if !write(append(append([]byte("data: "), b...), '\n', '\n')) {
					return
				}
				continue
			}
			b, _ := json.Marshal(event)
			ev := port.SSEEvent{Data: string(b)}
			if t, ok := asMapAny(event)["type"].(string); ok && format != shared.FormatGemini {
				ev.Event = t
			}
			out, err := st.Event(ev)
			if err != nil {
				pw.CloseWithError(err)
				return
			}
			if !write(out) {
				return
			}
		}
		finish()
		pw.CloseWithError(sc.Err())
	}()
	return pr
}
