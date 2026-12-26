package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Speech-to-text adapters, from 9router open-sse/handlers/sttCore.js. The
// client sends OpenAI-style multipart (file, model, language, prompt,
// response_format, ...); the reply is {text} JSON unless asked otherwise.

func readLimited(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, maxMediaBody))
}

type sttForm struct {
	values   map[string][]string
	file     []byte
	fileName string
	fileType string
}

func (f *sttForm) get(k string) string {
	if v := f.values[k]; len(v) > 0 {
		return strings.TrimSpace(v[0])
	}
	return ""
}

func parseSTTForm(body []byte, contentType string) (*sttForm, error) {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(mt, "multipart/") || params["boundary"] == "" {
		return nil, badRequest("expected multipart/form-data")
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	f := &sttForm{values: map[string][]string{}}
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, badRequest("invalid multipart body")
		}
		b, err := io.ReadAll(io.LimitReader(p, maxMediaBody))
		if err != nil {
			return nil, err
		}
		if p.FormName() == "file" {
			f.file, f.fileName, f.fileType = b, p.FileName(), p.Header.Get("Content-Type")
			continue
		}
		f.values[p.FormName()] = append(f.values[p.FormName()], string(b))
	}
	if len(f.file) == 0 {
		return nil, badRequest("Missing required field: file")
	}
	if f.fileName == "" {
		f.fileName = "audio.wav"
	}
	return f, nil
}

var audioTypes = map[string]string{"mp3": "audio/mpeg", "mp4": "audio/mp4", "m4a": "audio/mp4", "wav": "audio/wav", "ogg": "audio/ogg",
	"flac": "audio/flac", "webm": "audio/webm", "aac": "audio/aac", "opus": "audio/opus"}

func (f *sttForm) audioType() string {
	if t := strings.ToLower(f.fileType); strings.HasPrefix(t, "audio/") {
		return t
	}
	if t, ok := audioTypes[strings.TrimPrefix(strings.ToLower(path.Ext(f.fileName)), ".")]; ok {
		return t
	}
	return "application/octet-stream"
}

func (r *mediaReq) stt(ctx context.Context) (*port.UpstreamResponse, error) {
	f, err := parseSTTForm(r.call.Body, r.call.ContentType)
	if err != nil {
		return nil, err
	}
	if r.cfg.AuthType != "none" && r.call.Secret == "" && !r.call.Provider.NoAuth {
		return nil, &upstreamErr{status: http.StatusUnauthorized, msg: "No credentials for STT provider: " + r.call.Provider.ID}
	}
	format := r.cfg.Format
	if m, ok := r.call.Provider.Model(r.call.Model); ok && m.Transport != "" {
		format = m.Transport
	}
	switch format {
	case "codex-transcribe":
		return r.sttCodex(ctx, f)
	case "xai-stt":
		return r.sttXAI(ctx, f)
	case "deepgram":
		return r.sttDeepgram(ctx, f)
	case "assemblyai":
		return r.sttAssembly(ctx, f)
	case "nvidia-asr":
		return r.sttMultipartText(ctx, f, "model")
	case "huggingface-asr":
		return r.sttHuggingFace(ctx, f)
	case "gemini-stt":
		return r.sttGemini(ctx, f)
	case "elevenlabs-stt":
		return r.sttElevenLabs(ctx, f)
	case "gemini-live":
		return r.sttGeminiLive(ctx, f)
	}
	return r.sttOpenAI(ctx, f)
}

func textResult(s string) *port.UpstreamResponse {
	return rawResult(http.StatusOK, "text/plain; charset=utf-8", []byte(s))
}

// multipartBody builds a multipart body with the file and fields.
func multipartBody(f *sttForm, fileField string, fields [][2]string) ([]byte, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, kv := range fields {
		_ = mw.WriteField(kv[0], kv[1])
	}
	h := make(map[string][]string)
	h["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name=%q; filename=%q`, fileField, f.fileName)}
	h["Content-Type"] = []string{f.audioType()}
	w, _ := mw.CreatePart(h)
	_, _ = w.Write(f.file)
	mw.Close()
	return buf.Bytes(), mw.FormDataContentType()
}

func (r *mediaReq) sendMultipart(ctx context.Context, target string, body []byte, ct string) (*http.Response, []byte, error) {
	h := http.Header{}
	h.Set("Content-Type", ct)
	h.Set("Accept", "application/json")
	r.authHeaders(h)
	return r.do(ctx, http.MethodPost, target, h, body)
}

func (r *mediaReq) sttOpenAI(ctx context.Context, f *sttForm) (*port.UpstreamResponse, error) {
	fields := [][2]string{{"model", r.call.Model}}
	for _, k := range []string{"language", "prompt", "response_format", "temperature"} {
		if v := f.get(k); v != "" {
			fields = append(fields, [2]string{k, v})
		}
	}
	for _, v := range append(f.values["timestamp_granularities[]"], f.values["timestamp_granularities"]...) {
		fields = append(fields, [2]string{"timestamp_granularities[]", v})
	}
	body, ct := multipartBody(f, "file", fields)
	target := r.baseURL()
	// A saved address is the endpoint itself; a bare server gets the usual path.
	if u, err := url.Parse(target); err == nil && r.call.Options["baseUrl"] != "" && (u.Path == "" || u.Path == "/v1") {
		target = strings.TrimSuffix(target, "/v1") + "/v1/audio/transcriptions"
	}
	resp, b, err := r.sendMultipart(ctx, target, body, ct)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	return rawResult(http.StatusOK, firstNonEmpty(resp.Header.Get("Content-Type"), "application/json"), b), nil
}

func (r *mediaReq) sttXAI(ctx context.Context, f *sttForm) (*port.UpstreamResponse, error) {
	rf := strings.ToLower(f.get("response_format"))
	if rf == "" {
		rf = "json"
	}
	if (rf != "json" && rf != "text" && rf != "verbose_json") || f.get("stream") == "true" {
		return nil, badRequest("xAI file transcription supports json, text, and verbose_json without streaming")
	}
	for _, v := range append(f.values["timestamp_granularities"], f.values["timestamp_granularities[]"]...) {
		if v != "word" {
			return nil, badRequest("xAI file transcription supports word timestamps")
		}
	}
	fields := [][2]string{{"model", r.call.Model}}
	for _, k := range []string{"language", "format", "multichannel", "channels", "diarize", "filler_words", "vad_threshold", "show_redacted_text", "keyterm", "redact"} {
		vals := f.values[k]
		if k != "keyterm" && k != "redact" && len(vals) > 1 {
			return nil, badRequest("Invalid xAI transcription parameter: %s", k)
		}
		for _, v := range vals {
			if strings.TrimSpace(v) == "" {
				return nil, badRequest("Invalid xAI transcription parameter: %s", k)
			}
			fields = append(fields, [2]string{k, v})
		}
	}
	body, ct := multipartBody(f, "file", fields)
	resp, b, err := r.sendMultipart(ctx, r.baseURL(), body, ct)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, &upstreamErr{status: resp.StatusCode, msg: "xAI transcription request failed"}
	}
	var data map[string]any
	if json.Unmarshal(b, &data) != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "xAI did not return a transcript"}
	}
	text, ok := data["text"].(string)
	if !ok {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "xAI did not return a transcript"}
	}
	switch rf {
	case "text":
		return textResult(text), nil
	case "verbose_json":
		for _, w := range arr(data["words"]) {
			if wm := obj(w); wm != nil {
				if t, ok := wm["text"].(string); ok {
					wm["word"] = t
				}
			}
		}
	}
	return jsonResult(data)
}

func (r *mediaReq) sttDeepgram(ctx context.Context, f *sttForm) (*port.UpstreamResponse, error) {
	u, err := url.Parse(r.baseURL())
	if err != nil {
		return nil, configErr("bad base URL")
	}
	q := u.Query()
	q.Set("model", r.call.Model)
	q.Set("smart_format", "true")
	q.Set("punctuate", "true")
	if l := f.get("language"); l != "" {
		q.Set("language", l)
	} else {
		q.Set("detect_language", "true")
	}
	u.RawQuery = q.Encode()
	h := http.Header{}
	h.Set("Content-Type", f.audioType())
	r.authHeaders(h)
	resp, b, err := r.do(ctx, http.MethodPost, u.String(), h, f.file)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	var data map[string]any
	if json.Unmarshal(b, &data) != nil {
		return nil, badGateway("Invalid JSON response from %s", r.call.Provider.ID)
	}
	alt := obj(firstOf(arr(obj(firstOf(arr(obj(data["results"])["channels"])))["alternatives"])))
	return jsonResult(map[string]any{"text": str(alt, "transcript")})
}

func (r *mediaReq) sttAssembly(ctx context.Context, f *sttForm) (*port.UpstreamResponse, error) {
	h := http.Header{}
	h.Set("Content-Type", "application/octet-stream")
	r.authHeaders(h)
	resp, b, err := r.do(ctx, http.MethodPost, "https://api.assemblyai.com/v2/upload", h, f.file)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	var up map[string]any
	_ = json.Unmarshal(b, &up)
	uploadURL := str(up, "upload_url")
	if checkUpstreamURL(uploadURL) != nil {
		return nil, badGateway("AssemblyAI: no upload URL returned")
	}
	sub, err := r.postJSON(ctx, r.baseURL(), map[string]any{"audio_url": uploadURL, "speech_models": []any{r.call.Model}, "language_detection": true}, nil)
	if err != nil {
		return nil, err
	}
	id := str(sub, "id")
	if id == "" {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "AssemblyAI: no transcript id"}
	}
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	for {
		t := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, &upstreamErr{status: http.StatusGatewayTimeout, msg: "AssemblyAI timeout after 120s"}
		case <-t.C:
		}
		s, err := r.getJSON(ctx, r.baseURL()+"/"+url.PathEscape(id), nil)
		if err != nil {
			continue
		}
		switch str(s, "status") {
		case "completed":
			return jsonResult(map[string]any{"text": str(s, "text")})
		case "error":
			return nil, &upstreamErr{status: http.StatusInternalServerError, msg: firstNonEmpty(str(s, "error"), "AssemblyAI failed")}
		}
	}
}

func (r *mediaReq) sttMultipartText(ctx context.Context, f *sttForm, modelField string) (*port.UpstreamResponse, error) {
	body, ct := multipartBody(f, "file", [][2]string{{modelField, r.call.Model}})
	resp, b, err := r.sendMultipart(ctx, r.baseURL(), body, ct)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	var data map[string]any
	if json.Unmarshal(b, &data) != nil {
		return nil, badGateway("Invalid JSON response from %s", r.call.Provider.ID)
	}
	return jsonResult(map[string]any{"text": firstNonEmpty(str(data, "text"), str(data, "transcript"))})
}

func (r *mediaReq) sttHuggingFace(ctx context.Context, f *sttForm) (*port.UpstreamResponse, error) {
	m := r.call.Model
	if m == "" || strings.Contains(m, "..") || strings.Contains(m, "//") || strings.ContainsAny(m, "?#") {
		return nil, badRequest("Invalid model ID")
	}
	h := http.Header{}
	h.Set("Content-Type", f.audioType())
	r.authHeaders(h)
	resp, b, err := r.do(ctx, http.MethodPost, r.baseURL()+"/"+m, h, f.file)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	var data map[string]any
	if json.Unmarshal(b, &data) != nil {
		return nil, badGateway("Invalid JSON response from %s", r.call.Provider.ID)
	}
	return jsonResult(map[string]any{"text": str(data, "text")})
}

func (r *mediaReq) sttGemini(ctx context.Context, f *sttForm) (*port.UpstreamResponse, error) {
	m := r.call.Model
	if !safeModelPath.MatchString(m) || strings.Contains(m, "..") {
		return nil, badRequest("invalid model id")
	}
	prompt := f.get("prompt")
	if prompt == "" {
		prompt = "Generate a transcript of the speech. Return only the transcribed text, no commentary."
	}
	if l := f.get("language"); l != "" {
		prompt += " Language: " + l + "."
	}
	raw, err := r.postJSON(ctx, r.baseURL()+"/"+m+":generateContent", map[string]any{
		"contents": []any{map[string]any{"parts": []any{
			map[string]any{"text": prompt},
			map[string]any{"inline_data": map[string]any{"mime_type": f.audioType(), "data": base64.StdEncoding.EncodeToString(f.file)}},
		}}},
	}, nil)
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	for _, p := range arr(obj(obj(firstOf(arr(raw["candidates"])))["content"])["parts"]) {
		sb.WriteString(str(obj(p), "text"))
	}
	return jsonResult(map[string]any{"text": sb.String()})
}

func (r *mediaReq) sttElevenLabs(ctx context.Context, f *sttForm) (*port.UpstreamResponse, error) {
	fields := [][2]string{{"model_id", r.call.Model}}
	if l := f.get("language"); l != "" {
		fields = append(fields, [2]string{"language_code", l})
	}
	if g := f.get("timestamps_granularity"); g == "word" || g == "character" || g == "none" {
		fields = append(fields, [2]string{"timestamps_granularity", g})
	}
	if f.get("tag_audio_events") == "true" {
		fields = append(fields, [2]string{"tag_audio_events", "true"})
	}
	if f.get("diarize") == "true" {
		fields = append(fields, [2]string{"diarize", "true"})
	} else if n := f.get("num_speakers"); n != "" {
		var k int
		if _, err := fmt.Sscan(n, &k); err == nil && k >= 1 && k <= 32 {
			fields = append(fields, [2]string{"num_speakers", fmt.Sprint(k)})
		}
	}
	fmtName := strings.ToLower(f.get("response_format"))
	if fmtName == "" {
		fmtName = "json"
	}
	rawFormat := map[string]string{"srt": r.cfg.ResponseFormats["subtitles"], "vtt": r.cfg.ResponseFormats["captions"]}[fmtName]
	extra := rawFormat
	if extra == "" && fmtName == "verbose_json" {
		extra = r.cfg.ResponseFormats["segments"]
	}
	if extra != "" {
		j, _ := json.Marshal([]any{map[string]any{"format": extra}})
		fields = append(fields, [2]string{"additional_formats", string(j)})
	}
	body, ct := multipartBody(f, "file", fields)
	resp, b, err := r.sendMultipart(ctx, r.baseURL(), body, ct)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	var data map[string]any
	if json.Unmarshal(b, &data) != nil {
		return nil, badGateway("Invalid JSON response from %s", r.call.Provider.ID)
	}
	text := str(data, "text")
	var segments any
	if extra != "" {
		for _, af := range arr(data["additional_formats"]) {
			if str(obj(af), "format") == extra {
				c := str(obj(af), "content")
				if extra == "seg_json" {
					var v any
					if json.Unmarshal([]byte(c), &v) == nil {
						segments = v
					}
				} else {
					segments = c
				}
			}
		}
	}
	if rawFormat != "" {
		if s, ok := segments.(string); ok {
			return textResult(s), nil
		}
		return textResult(text), nil
	}
	switch fmtName {
	case "verbose_json":
		out := map[string]any{"text": text, "language": data["language_code"]}
		for _, k := range []string{"language_probability", "words", "num_speakers"} {
			if v, ok := data[k]; ok && v != nil {
				out[k] = v
			}
		}
		if segments != nil {
			out["segments"] = segments
		}
		return jsonResult(out)
	case "text":
		return textResult(text), nil
	}
	return jsonResult(map[string]any{"text": text})
}
