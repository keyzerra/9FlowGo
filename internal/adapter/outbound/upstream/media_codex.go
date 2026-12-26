package upstream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// ChatGPT (Codex) image generation and transcription with an OAuth account,
// from 9router open-sse/handlers/imageProviders/codex.js, codexStt.js and
// codexSttAudio.js.

const (
	codexImageMainModel     = "gpt-6-sol"
	codexImageFallbackModel = "gpt-5.6-terra"
	codexImageModelSuffix   = "-image"
)

// codexToolImageModels run on the Images API, or as the image tool's model
// when the request asks for something the API does not honour.
var codexToolImageModels = []string{"gpt-image-1.5", "gpt-image-2", "gpt-image-2.5", "gpt-image-2.5-flare",
	"gpt-image-2.5-sunburst", "gpt-image-2.6-flare", "gpt-image-2.6-sunburst"}

var codexModelUnsupportedRe = regexp.MustCompile(`(?i)model is not supported when using Codex`)

func codexAccount(call port.UpstreamCall) string {
	return firstNonEmpty(psdString(call, "workspaceId"), psdString(call, "chatgptAccountId"), psdString(call, "accountId"))
}

func codexImageRefs(body map[string]any) []string {
	var refs []string
	add := func(v any) {
		s, _ := v.(string)
		if s == "" {
			return
		}
		if l := strings.ToLower(s); !strings.HasPrefix(l, "data:image/") && !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "https://") {
			s = "data:image/png;base64," + s
		}
		refs = append(refs, s)
	}
	for _, v := range arr(body["images"]) {
		add(v)
	}
	add(body["image"])
	return refs
}

// codexNative reports whether the Images API can honour the request: it
// answers one auto-sized PNG whatever n, size and output_format say.
func codexNative(model string, b map[string]any) bool {
	n, hasN := num(b, "n")
	in := func(k string, vals ...string) bool {
		return isEmptyJS(b[k]) || slices.Contains(vals, str(b, k))
	}
	return slices.Contains(codexToolImageModels, model) && (b["n"] == nil || hasN && n == 1) && in("size", "auto") &&
		(isEmptyJS(b["output_format"]) || strings.EqualFold(str(b, "output_format"), "png")) &&
		in("background", "auto", "opaque") && in("quality", "auto", "low", "medium", "high") && b["output_compression"] == nil
}

// codexImage serves one image request; the client may ask for a stream.
func (r *mediaReq) codexImage(ctx context.Context, prompt string) (map[string]any, *port.UpstreamResponse, error) {
	b, model := r.body, r.call.Model
	refs := codexImageRefs(b)
	stream := r.call.Headers["x-image-stream"] == "1"
	or := func(k, def string) any {
		if isEmptyJS(b[k]) {
			return def
		}
		return b[k]
	}
	if codexNative(model, b) {
		req := map[string]any{"model": model, "prompt": prompt, "n": 1, "size": "auto", "quality": or("quality", "auto"), "background": or("background", "auto")}
		target := r.cfg.BaseURL
		if len(refs) > 0 {
			images := make([]any, len(refs))
			for i, u := range refs {
				images[i] = map[string]any{"image_url": u}
			}
			req["images"] = images
			target = strings.TrimSuffix(target, "/generations") + "/edits"
		} else {
			req["output_format"] = "png"
		}
		raw, err := r.postJSON(ctx, target, req, r.codexImageHeaders("application/json"))
		if err != nil {
			return nil, nil, err
		}
		data := arr(raw["data"])
		if !slices.ContainsFunc(data, func(v any) bool { return str(obj(v), "b64_json") != "" || str(obj(v), "url") != "" }) {
			return nil, nil, badGateway("%s", firstNonEmpty(str(obj(raw["error"]), "message"), "Codex Images API returned no image."))
		}
		created := raw["created"]
		if isEmptyJS(created) {
			created = nowSec()
		}
		out := map[string]any{"created": created, "data": data}
		if u := obj(raw["usage"]); u != nil {
			out["usage"] = u
		}
		if stream {
			r.reportUsage(obj(raw["usage"]))
			j, _ := json.Marshal(out)
			return nil, rawResult(http.StatusOK, "text/event-stream", []byte("event: done\ndata: "+string(j)+"\n\n")), nil
		}
		return out, nil, nil
	}

	tool := map[string]any{"type": "image_generation", "output_format": strings.ToLower(fmt.Sprint(or("output_format", "png")))}
	host, choice := strings.TrimSuffix(model, codexImageModelSuffix), any("auto")
	hosted := slices.Contains(codexToolImageModels, model)
	if hosted {
		host, choice = codexImageMainModel, map[string]any{"type": "image_generation"}
		tool["model"], tool["action"] = model, "generate"
		if len(refs) > 0 {
			tool["action"] = "edit"
		}
	}
	for _, k := range []string{"size", "quality", "background"} {
		if !isEmptyJS(b[k]) {
			tool[k] = b[k]
		}
	}
	content := []any{}
	for i, u := range refs {
		content = append(content, map[string]any{"type": "input_text", "text": fmt.Sprintf("<image name=image%d>", i+1)},
			map[string]any{"type": "input_image", "image_url": u, "detail": or("image_detail", "high")},
			map[string]any{"type": "input_text", "text": "</image>"})
	}
	content = append(content, map[string]any{"type": "input_text", "text": prompt})
	req := map[string]any{"model": host, "instructions": "",
		"input": []any{map[string]any{"type": "message", "role": "user", "content": content}},
		"tools": []any{tool}, "tool_choice": choice, "parallel_tool_calls": false,
		"prompt_cache_key": copilotRequestID(), "stream": true, "store": false, "reasoning": nil}
	send := func() (*http.Response, error) {
		raw, err := json.Marshal(req)
		if err != nil {
			return nil, err
		}
		hr, err := http.NewRequestWithContext(ctx, http.MethodPost, r.call.Provider.BaseURL, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		for k, v := range r.codexImageHeaders("text/event-stream, application/json") {
			hr.Header.Set(k, v)
		}
		return r.client.Do(hr)
	}
	resp, err := send()
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode == http.StatusBadRequest && hosted {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		// Some ChatGPT accounts lack the default host model.
		if codexModelUnsupportedRe.Match(text) {
			req["model"] = codexImageFallbackModel
			if resp, err = send(); err != nil {
				return nil, nil, err
			}
		} else {
			return nil, nil, failed(resp, text)
		}
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, nil, failed(resp, text)
	}
	if stream {
		return nil, r.codexImageStream(resp.Body), nil
	}
	defer resp.Body.Close()
	b64, usage, err := readCodexImage(resp.Body, nil)
	if err != nil {
		return nil, nil, badGateway("%s", err.Error())
	}
	return codexImageResult(b64, usage), nil, nil
}

func codexImageResult(b64 string, usage map[string]any) map[string]any {
	out := map[string]any{"created": nowSec(), "data": []any{map[string]any{"b64_json": b64}}}
	if usage != nil {
		out["usage"] = usage
	}
	return out
}

func (r *mediaReq) codexImageHeaders(accept string) map[string]string {
	h := map[string]string{"Accept": accept, "Content-Type": "application/json", "Authorization": "Bearer " + r.call.Secret,
		"originator": "codex_cli_rs", "session_id": copilotRequestID(), "x-client-request-id": copilotRequestID()}
	for k, v := range r.call.Provider.Headers {
		h[http.CanonicalHeaderKey(k)] = v
	}
	if acc := firstNonEmpty(psdString(r.call, "chatgptAccountId"), codexTokenAccount(psdString(r.call, "idToken"))); acc != "" {
		h["chatgpt-account-id"] = acc
	}
	return h
}

func codexTokenAccount(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	return str(obj(v["https://api.openai.com/auth"]), "chatgpt_account_id")
}

// codexStreamError is an error event of the stream.
type codexStreamError struct {
	message string
	details map[string]any // code, type, param
}

func (e *codexStreamError) Error() string { return e.message }

// readCodexImage reads the Responses stream up to its end and returns the
// final image. on, when set, receives progress and partial images.
func readCodexImage(body io.Reader, on func(event string, data map[string]any)) (b64 string, usage map[string]any, err error) {
	var upstreamMsg, text string
	received, lastProgress := 0, time.Time{}
	rd := bufio.NewReaderSize(body, 64<<10)
	event, data := "", ""
	handle := func() error {
		if event == "" {
			return nil
		}
		if on != nil && time.Since(lastProgress) > 200*time.Millisecond {
			lastProgress = time.Now()
			on("progress", map[string]any{"stage": event, "bytesReceived": received})
		}
		var v map[string]any
		valid := data != "" && json.Unmarshal([]byte(data), &v) == nil
		if (event == "error" || event == "response.failed") && data != "" {
			e := obj(v["error"])
			if e == nil {
				e = obj(obj(v["response"])["error"])
			}
			if e == nil {
				e = v
			}
			se := &codexStreamError{message: firstNonEmpty(str(e, "message"), "Codex upstream failed ("+event+")"), details: map[string]any{}}
			for _, k := range []string{"code", "type", "param"} {
				if s := str(e, k); s != "" {
					se.details[k] = s
				}
			}
			return se
		}
		if !valid {
			return nil
		}
		switch event {
		case "response.image_generation_call.partial_image":
			if p := str(v, "partial_image_b64"); on != nil && p != "" {
				out := map[string]any{"b64_json": p}
				if i, ok := v["partial_image_index"]; ok {
					out["index"] = i
				}
				on("partial_image", out)
			}
		case "response.output_text.delta":
			text += str(v, "delta")
		case "response.output_item.done":
			item := obj(v["item"])
			switch item["type"] {
			case "image_generation_call":
				if s := str(item, "result"); s != "" {
					b64 = s
				} else if m := codexItemError(item); m != "" {
					upstreamMsg = m
				}
			case "message":
				var parts []string
				for _, c := range arr(item["content"]) {
					s, _ := c.(string)
					if s = firstNonEmpty(s, str(obj(c), "text"), str(obj(c), "output_text")); s != "" {
						parts = append(parts, s)
					}
				}
				text = firstNonEmpty(strings.Join(parts, " "), text)
			}
		case "response.completed", "response.done":
			resp := obj(v["response"])
			if u := obj(resp["usage"]); u != nil {
				usage = u
			} else if u := obj(v["usage"]); u != nil {
				usage = u
			}
			items := arr(resp["output"])
			if items == nil {
				items = arr(v["output"])
			}
			for _, it := range items {
				if s := str(obj(it), "result"); s != "" && obj(it)["type"] == "image_generation_call" {
					b64 = s
				}
			}
		}
		return nil
	}
	for {
		line, rerr := rd.ReadString('\n')
		received += len(line)
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "" && rerr == nil:
			if err := handle(); err != nil {
				return "", nil, err
			}
			event, data = "", ""
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(line[6:])
		case strings.HasPrefix(line, "data:"):
			data += strings.TrimSpace(line[5:])
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", nil, rerr
		}
	}
	if b64 != "" {
		return b64, usage, nil
	}
	if upstreamMsg == "" && text != "" {
		upstreamMsg = `Codex returned text instead of an image: "` + jsSlice(strings.TrimSpace(text), 300) + `"`
	}
	return "", nil, errors.New(firstNonEmpty(upstreamMsg, "Codex completed without an image. No upstream image result was provided."))
}

func codexItemError(item map[string]any) string {
	if m := str(obj(item["error"]), "message"); m != "" {
		return m
	}
	return firstNonEmpty(str(item, "error"), str(item, "message"))
}

// codexImageStream pipes progress, partial images and the result to the client.
func (r *mediaReq) codexImageStream(body io.ReadCloser) *port.UpstreamResponse {
	pr, pw := io.Pipe()
	send := func(event string, data map[string]any) {
		j, _ := json.Marshal(data)
		if _, err := fmt.Fprintf(pw, "event: %s\ndata: %s\n\n", event, j); err != nil {
			body.Close() // the client left
		}
	}
	go func() {
		defer pw.Close()
		defer body.Close()
		b64, usage, err := readCodexImage(body, send)
		if err != nil {
			out := map[string]any{"message": r.scrub(err.Error())}
			var se *codexStreamError
			if errors.As(err, &se) {
				for k, v := range se.details {
					out[k] = v
				}
			}
			send("error", out)
			return
		}
		r.reportUsage(usage)
		send("done", codexImageResult(b64, usage))
	}()
	return &port.UpstreamResponse{Status: http.StatusOK, ContentType: "text/event-stream", Body: pr,
		Headers: map[string]string{"Cache-Control": "no-cache, no-transform", "X-Accel-Buffering": "no"}}
}

func (r *mediaReq) reportUsage(u map[string]any) {
	if r.call.OnImage != nil {
		r.call.OnImage(u)
	}
}

// codexUsageHeaders carry the token counts next to a binary image.
func codexUsageHeaders(u map[string]any) map[string]string {
	h := map[string]string{}
	var names []string
	for _, f := range []struct{ header, key string }{{"X-Usage-Prompt-Tokens", "input_tokens"},
		{"X-Usage-Completion-Tokens", "output_tokens"}, {"X-Usage-Total-Tokens", "total_tokens"}} {
		n, ok := u[f.key].(float64)
		if !ok {
			if f.key != "total_tokens" {
				return nil
			}
			continue
		}
		h[f.header] = strconv.FormatInt(int64(n), 10)
		names = append(names, f.header)
	}
	h["Access-Control-Expose-Headers"] = strings.Join(names, ", ")
	return h
}

// ---------- transcription ----------

const (
	codexAudioBytes   = 25 << 20
	codexAudioSeconds = 120
	codexAudioRate    = 24000
)

// codexSTTSlots bounds the conversions running at once.
var codexSTTSlots = make(chan struct{}, 2)

var printableRe = regexp.MustCompile(`^[\x21-\x7e]+$`)

func (r *mediaReq) sttCodex(ctx context.Context, f *sttForm) (*port.UpstreamResponse, error) {
	account := codexAccount(r.call)
	if !r.call.Bearer || !printableRe.MatchString(r.call.Secret) || !printableRe.MatchString(account) || len(account) > 256 {
		return nil, &upstreamErr{status: http.StatusUnauthorized, msg: "A valid Codex OAuth account is required"}
	}
	for k, v := range f.values {
		if !slices.Contains([]string{"model", "response_format", "language", "prompt", "temperature"}, k) || len(v) != 1 {
			return nil, badRequest("Unsupported or duplicate form field")
		}
	}
	format := "json"
	if v := f.values["response_format"]; len(v) > 0 && v[0] != "" {
		format = v[0]
	}
	if format != "json" && format != "text" {
		return nil, badRequest("Only json and text response formats are supported")
	}
	for _, k := range []string{"language", "prompt", "temperature"} {
		if v := f.values[k]; len(v) > 0 && v[0] != "" {
			return nil, badRequest("%s is not supported by Codex transcription", k)
		}
	}
	if len(f.file) > codexAudioBytes {
		return nil, &upstreamErr{status: http.StatusRequestEntityTooLarge, msg: "Audio exceeds 25 MiB"}
	}
	select {
	case codexSTTSlots <- struct{}{}:
		defer func() { <-codexSTTSlots }()
	default:
		return nil, &upstreamErr{status: http.StatusServiceUnavailable, msg: "Transcription capacity reached"}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	wav, err := codexWav(ctx, f.file)
	if err != nil {
		return nil, err
	}
	body, ct := multipartBody(&sttForm{file: wav, fileName: "audio.wav", fileType: "audio/wav"}, "file", nil)
	h := http.Header{}
	h.Set("Content-Type", ct)
	h.Set("Authorization", "Bearer "+r.call.Secret)
	h.Set("ChatGPT-Account-Id", account)
	h.Set("User-Agent", r.call.Provider.Headers["User-Agent"])
	resp, b, err := r.do(ctx, http.MethodPost, r.cfg.BaseURL, h, body)
	if err != nil {
		if ctx.Err() != nil {
			return nil, &upstreamErr{status: http.StatusGatewayTimeout, msg: "Codex transcription failed"}
		}
		return nil, badGateway("Codex transcription failed")
	}
	if resp.StatusCode >= 400 {
		return nil, &upstreamErr{status: resp.StatusCode, msg: "Codex transcription failed"}
	}
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	text, ok := v["text"].(string)
	if !ok || len(b) > 1<<20 {
		return nil, badGateway("Invalid transcription response")
	}
	if format == "text" {
		return textResult(text), nil
	}
	return jsonResult(map[string]any{"text": text})
}

// codexWav converts any supported audio to 24 kHz mono WAV with ffmpeg.
func codexWav(ctx context.Context, audio []byte) ([]byte, error) {
	dir, err := os.MkdirTemp("", "9flow-go-stt-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "input")
	if err := os.WriteFile(in, audio, 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-threads", "1",
		"-protocol_whitelist", "file,pipe", "-format_whitelist", "wav,mp3,mov,matroska,webm,ogg,flac,aac",
		"-i", in, "-map", "0:a:0", "-vn", "-t", fmt.Sprint(codexAudioSeconds+0.01),
		"-threads", "1", "-ac", "1", "-ar", fmt.Sprint(codexAudioRate), "-c:a", "pcm_s16le", "-f", "s16le", "pipe:1")
	pcm, err := cmd.Output()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return nil, &upstreamErr{status: http.StatusServiceUnavailable, msg: "ffmpeg is required for transcription"}
	case ctx.Err() != nil:
		return nil, &upstreamErr{status: http.StatusGatewayTimeout, msg: "Audio conversion timed out"}
	case len(pcm) > codexAudioSeconds*codexAudioRate*2:
		return nil, badRequest("Audio duration exceeds %d seconds", codexAudioSeconds)
	case err != nil || len(pcm) == 0:
		return nil, badRequest("Invalid or unsupported audio")
	}
	return pcmToWav(pcm), nil
}
