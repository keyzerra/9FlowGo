package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Text-to-speech adapters, from 9router open-sse/handlers/ttsProviders.
// Input: {model, input, voice?, response_format?, language?, style?, ...}.
// Output: audio bytes, or {audio, format} JSON when response_format=json.

type ttsAudio struct {
	b64    string
	format string
	// raw, when set, is passed through unchanged (with ct).
	raw []byte
	ct  string
}

func (r *mediaReq) tts(ctx context.Context) (*port.UpstreamResponse, error) {
	text := strings.TrimSpace(str(r.body, "input"))
	if text == "" {
		return nil, badRequest("Missing required field: input")
	}
	respFormat := strings.ToLower(str(r.body, "response_format"))
	if respFormat == "" {
		respFormat = "mp3"
	}
	var (
		a   *ttsAudio
		err error
	)
	id := r.call.Provider.ID
	switch {
	case id == "elevenlabs":
		a, err = r.ttsElevenLabs(ctx, text, respFormat)
	case id == "gemini":
		a, err = r.ttsGemini(ctx, text)
	case id == "xai":
		a, err = r.ttsXAI(ctx, text, respFormat)
	case id == "xiaomi-mimo":
		a, err = r.ttsMiMo(ctx, text)
	case id == "edge-tts":
		a, err = r.ttsEdge(ctx, text)
	case id == "google-tts":
		a, err = r.ttsGoogle(ctx, text)
	case id == "local-device":
		a, err = r.ttsLocal(ctx, text)
	case id == "aws-polly":
		a, err = r.ttsPolly(ctx, text, respFormat)
	case id == "openai" || id == "openrouter" || id == "selfhosted-tts" || id == "ollama-local" ||
		r.cfg.Format == "openai" || r.cfg.Format == "openai-speech" || r.cfg.Format == "":
		a, err = r.ttsOpenAI(ctx, text, respFormat)
	default:
		a, err = r.ttsGeneric(ctx, text)
	}
	if err != nil {
		return nil, err
	}
	if a.raw != nil && respFormat != "json" {
		return rawResult(http.StatusOK, a.ct, a.raw), nil
	}
	if a.raw != nil {
		a.b64 = base64.StdEncoding.EncodeToString(a.raw)
	}
	if respFormat == "json" {
		return jsonResult(map[string]any{"audio": a.b64, "format": a.format})
	}
	raw, err := base64.StdEncoding.DecodeString(a.b64)
	if err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "upstream returned invalid audio"}
	}
	return rawResult(http.StatusOK, "audio/"+a.format, raw), nil
}

// voiceOf splits "model/voice" against the provider's known TTS models; the
// body's "voice" wins over the default.
func (r *mediaReq) voiceOf(defModel, defVoice string) (string, string) {
	if v := str(r.body, "voice"); v != "" {
		defVoice = v
	}
	model := r.call.Model
	if model == "" {
		return defModel, defVoice
	}
	var known []string
	for _, m := range r.call.Provider.Models {
		if m.Kind == "tts" {
			known = append(known, m.ID)
		}
	}
	for _, m := range r.cfg.Models {
		known = append(known, m.ID)
	}
	best := ""
	for _, id := range known {
		if (model == id || strings.HasPrefix(model, id+"/")) && len(id) > len(best) {
			best = id
		}
	}
	if best != "" {
		if model == best {
			return best, defVoice
		}
		return best, model[len(best)+1:]
	}
	if i := strings.LastIndex(model, "/"); i > 0 {
		return model[:i], model[i+1:]
	}
	if defModel != "" {
		return defModel, firstNonEmpty(defVoice, model)
	}
	return model, defVoice
}

// ttsJSON is postJSON with the synthesis error rule.
func (r *mediaReq) ttsJSON(ctx context.Context, target string, body any, extra map[string]string) (map[string]any, error) {
	v, err := r.postJSON(ctx, target, body, extra)
	var ue *upstreamErr
	if errors.As(err, &ue) {
		return nil, badGateway("%s", ue.msg)
	}
	return v, err
}

func audioFormat(ct, def string) string {
	switch {
	case strings.Contains(ct, "wav"):
		return "wav"
	case strings.Contains(ct, "mpeg"), strings.Contains(ct, "mp3"):
		return "mp3"
	case strings.Contains(ct, "ogg"):
		return "ogg"
	case strings.Contains(ct, "pcm"):
		return "pcm"
	}
	return def
}

func (r *mediaReq) audioPost(ctx context.Context, target string, body any, extra map[string]string, defFormat string) (*ttsAudio, error) {
	resp, b, err := r.doJSON(ctx, http.MethodPost, target, body, extra)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, ttsRefused(b, resp.StatusCode)
	}
	if len(b) < 100 {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Upstream returned empty audio"}
	}
	return &ttsAudio{b64: base64.StdEncoding.EncodeToString(b), format: audioFormat(resp.Header.Get("Content-Type"), defFormat)}, nil
}

// openRouterVoices are the first voices OpenRouter offers per model vendor;
// a model without preset voices gets none.
func openRouterVoice(model string) any {
	switch {
	case strings.HasPrefix(model, "elevenlabs/"):
		return "george"
	case strings.HasPrefix(model, "openai/"):
		return "alloy"
	}
	return nil
}

// voiceNamed returns the body's voice when list knows it: a client's default
// ("alloy") must not reach a provider that would refuse it.
func (r *mediaReq) voiceNamed(list, def string) string {
	v := str(r.body, "voice")
	if v != "" && slices.Contains(strings.Fields(list), v) {
		return v
	}
	return def
}

func (r *mediaReq) ttsOpenAI(ctx context.Context, text, respFormat string) (*ttsAudio, error) {
	id := r.call.Provider.ID
	model := r.call.Model
	f := respFormat
	if f == "json" {
		f = "mp3"
	}
	h := map[string]string{"Accept": "*/*"}
	if r.call.Secret != "" {
		h["Authorization"] = "Bearer " + r.call.Secret
	}
	body := map[string]any{"input": text, "response_format": f}
	target := r.cfg.BaseURL
	switch id {
	case "openrouter":
		// Ids are vendor/model[/voice]; a bare word is a voice.
		var voice any
		if parts := strings.SplitN(model, "/", 3); len(parts) == 1 {
			model, voice = r.cfg.DefaultModel, model
			if voice == "" {
				voice = nil
			}
		} else if len(parts) == 3 {
			model, voice = parts[0]+"/"+parts[1], parts[2]
		}
		if voice == nil {
			if voice = openRouterVoice(model); str(r.body, "voice") != "" {
				voice = str(r.body, "voice")
			}
		}
		if body["model"] = model; voice != nil {
			body["voice"] = voice
		}
	case "selfhosted-tts", "ollama-local":
		return r.ttsLocalServer(ctx, text, respFormat, h)
	default:
		body["model"], body["voice"] = r.cfg.DefaultModel, firstNonEmpty(str(r.body, "voice"), "alloy")
		m, voice, split := strings.Cut(model, "/")
		switch _, known := r.call.Provider.Model(model); {
		case split:
			body["model"], body["voice"] = m, voice
		case known:
			body["model"] = model
		case model != "":
			body["voice"] = model
		}
		for _, k := range []string{"speed", "instructions"} {
			if v, ok := r.body[k]; ok {
				body[k] = v
			}
		}
	}
	resp, b, err := r.doJSON(ctx, http.MethodPost, target, body, h)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, ttsRefused(b, resp.StatusCode)
	}
	ct := firstNonEmpty(resp.Header.Get("Content-Type"), "audio/"+f)
	if id != "openrouter" && f == "mp3" {
		ct = "audio/mp3"
	}
	return &ttsAudio{raw: b, ct: ct, format: audioFormat(ct, f)}, nil
}

// ttsRefused is a synthesis error: whatever the provider answered, the
// original reports 502 with its text.
func ttsRefused(b []byte, status int) error {
	return badGateway("%s", extractUpstreamMessage(b, status))
}

// ttsLocalServer calls an OpenAI-compatible server of the user
// (ttsProviders/selfhostedTts.js, ollamaLocal.js).
func (r *mediaReq) ttsLocalServer(ctx context.Context, text, respFormat string, h map[string]string) (*ttsAudio, error) {
	ollama := r.call.Provider.ID == "ollama-local"
	host := strings.TrimSuffix(strings.TrimSuffix(r.baseURL(), "/v1/audio/speech"), "/v1")
	model, voice, f := "kokoro", "af_heart", respFormat
	if f == "json" {
		f = "mp3"
	}
	if ollama {
		model, voice, f = "phonon:multilingual", firstNonEmpty(str(r.body, "voice"), "default"), "wav"
		if respFormat == "pcm" {
			f = "pcm"
		}
	}
	parts := strings.FieldsFunc(r.call.Model, func(c rune) bool { return c == '/' })
	switch {
	case len(parts) >= 2:
		model, voice = parts[0], strings.Join(parts[1:], "/")
	case len(parts) == 1 && ollama && !strings.HasPrefix(parts[0], "phonon"):
		voice = parts[0]
	case len(parts) == 1:
		model = parts[0]
	}
	send := func(model, voice string) (*http.Response, []byte, error) {
		return r.doJSON(ctx, http.MethodPost, host+"/v1/audio/speech",
			map[string]any{"model": model, "input": text, "voice": voice, "response_format": f}, h)
	}
	resp, b, err := send(model, voice)
	if err != nil {
		if ollama {
			return nil, badGateway("Cannot connect to Ollama at %s. Please ensure Ollama is running (e.g. 'ollama serve').", host)
		}
		return nil, err
	}
	if ollama && resp.StatusCode == http.StatusNotFound && strings.HasPrefix(model, "phonon") {
		if alt := r.otherPhonon(ctx, host, model); alt != "" {
			if resp, b, err = send(alt, voice); err != nil {
				return nil, err
			}
			model = alt
		}
	}
	// A checkpoint without the voice still speaks with its default one.
	if ollama && resp.StatusCode == http.StatusBadRequest && voice != "default" &&
		bytes.Contains(b, []byte("voice")) && bytes.Contains(b, []byte("not found")) {
		if r2, b2, err := send(model, "default"); err == nil && r2.StatusCode < 400 {
			resp, b = r2, b2
		}
	}
	if resp.StatusCode >= 400 {
		return nil, ttsRefused(b, resp.StatusCode)
	}
	if ollama {
		if len(b) < 100 {
			return nil, badGateway("Upstream returned empty audio")
		}
		def := respFormat
		if def == "json" {
			def = "wav" // what was asked of Ollama
		}
		f = audioFormat(resp.Header.Get("Content-Type"), def)
	}
	return &ttsAudio{raw: b, ct: "audio/" + f, format: f}, nil
}

// otherPhonon finds another installed phonon tag.
func (r *mediaReq) otherPhonon(ctx context.Context, host, model string) string {
	if resp, b, err := r.do(ctx, http.MethodGet, host+"/api/tags", nil, nil); err == nil && resp.StatusCode < 400 {
		var v map[string]any
		_ = json.Unmarshal(b, &v)
		for _, m := range arr(v["models"]) {
			if name := firstNonEmpty(str(obj(m), "name"), str(obj(m), "model")); strings.HasPrefix(name, "phonon") && name != model {
				return name
			}
		}
	}
	return map[string]string{"phonon": "phonon:multilingual", "phonon:multilingual": "phonon:latest"}[model]
}

var elevenFormats = map[string][2]string{
	"mp3":  {"mp3_44100_128", "mp3"},
	"opus": {"opus_48000_128", "opus"},
	"wav":  {"wav_24000", "wav"},
	"pcm":  {"pcm_24000", "pcm"},
}

func (r *mediaReq) ttsElevenLabs(ctx context.Context, text, respFormat string) (*ttsAudio, error) {
	modelID, voiceID := "eleven_flash_v2_5", r.call.Model
	if strings.Contains(voiceID, "/") {
		parts := strings.SplitN(voiceID, "/", 2)
		modelID, voiceID = parts[0], parts[1]
	} else if strings.HasPrefix(voiceID, "eleven_") && str(r.body, "voice") != "" {
		modelID, voiceID = voiceID, str(r.body, "voice")
	}
	if voiceID == "" {
		return nil, badRequest("ElevenLabs needs a voice id (model \"eleven_model/voiceId\" or \"voice\")")
	}
	out, ok := elevenFormats[respFormat]
	if !ok {
		out = elevenFormats["mp3"]
	}
	body := map[string]any{"text": text, "model_id": modelID}
	if l := str(r.body, "language"); l != "" {
		body["language_code"] = l
	}
	for _, k := range []string{"voice_settings", "seed", "apply_text_normalization", "previous_text", "next_text", "pronunciation_dictionary_locators"} {
		if v, ok := r.body[k]; ok {
			body[k] = v
		}
	}
	target := "https://api.elevenlabs.io/v1/text-to-speech/" + url.PathEscape(voiceID) + "?output_format=" + out[0]
	resp, b, err := r.doJSON(ctx, http.MethodPost, target, body, map[string]string{"Accept": "*/*"})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		st := resp.StatusCode
		if st == 404 || st == 422 {
			st = http.StatusBadRequest
		}
		var v map[string]any
		_ = json.Unmarshal(b, &v)
		return nil, &upstreamErr{status: st, msg: firstNonEmpty(str(obj(v["detail"]), "message"), extractUpstreamMessage(b, resp.StatusCode))}
	}
	if len(b) < 1024 {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "ElevenLabs TTS returned empty audio"}
	}
	return &ttsAudio{b64: base64.StdEncoding.EncodeToString(b), format: out[1]}, nil
}

// pcmToWav wraps 24 kHz mono 16-bit PCM in a WAV header (Gemini TTS).
func pcmToWav(pcm []byte) []byte {
	const rate, ch, bits = 24000, 1, 16
	var h bytes.Buffer
	h.WriteString("RIFF")
	binary.Write(&h, binary.LittleEndian, uint32(36+len(pcm)))
	h.WriteString("WAVEfmt ")
	binary.Write(&h, binary.LittleEndian, uint32(16))
	binary.Write(&h, binary.LittleEndian, uint16(1))
	binary.Write(&h, binary.LittleEndian, uint16(ch))
	binary.Write(&h, binary.LittleEndian, uint32(rate))
	binary.Write(&h, binary.LittleEndian, uint32(rate*ch*bits/8))
	binary.Write(&h, binary.LittleEndian, uint16(ch*bits/8))
	binary.Write(&h, binary.LittleEndian, uint16(bits))
	h.WriteString("data")
	binary.Write(&h, binary.LittleEndian, uint32(len(pcm)))
	h.Write(pcm)
	return h.Bytes()
}

const geminiVoiceNames = "Zephyr Puck Charon Kore Fenrir Leda Orus Aoede Callirrhoe Autonoe Enceladus Iapetus Umbriel Algieba " +
	"Despina Erinome Algenib Rasalgethi Laomedeia Achernar Alnilam Schedar Gacrux Pulcherrima Achird Zubenelgenubi " +
	"Vindemiatrix Sadachbia Sadaltager Sulafat"

const mimoVoiceNames = "mimo_default 冰糖 茉莉 苏打 白桦 Mia Chloe Milo Dean"

var styleRe = regexp.MustCompile(`:\s`)

func (r *mediaReq) ttsGemini(ctx context.Context, text string) (*ttsAudio, error) {
	def := "gemini-3.1-flash-tts-preview"
	if len(r.cfg.Models) > 0 {
		def = r.cfg.Models[0].ID
	}
	model, voice := def, r.voiceNamed(geminiVoiceNames, "Kore")
	if in := r.call.Model; in != "" {
		voice = in // an unknown id is a voice of the default model
		for _, m := range r.call.Provider.Models {
			if m.Kind != "tts" {
				continue
			}
			if in == m.ID {
				model, voice = in, r.voiceNamed(geminiVoiceNames, "Kore")
				break
			}
			if v, ok := strings.CutPrefix(in, m.ID+"/"); ok {
				model, voice = m.ID, v
				break
			}
		}
	}
	if !safeModelPath.MatchString(model) || strings.Contains(model, "..") {
		return nil, badRequest("invalid model id")
	}
	prompt := text
	if !styleRe.MatchString(text) {
		if l := str(r.body, "language"); l != "" {
			prompt = "Say in " + l + ": " + text
		} else {
			prompt = "Say: " + text
		}
	}
	body := map[string]any{
		"contents": []any{map[string]any{"parts": []any{map[string]any{"text": prompt}}}},
		"generationConfig": map[string]any{
			"responseModalities": []any{"AUDIO"},
			"speechConfig":       map[string]any{"voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]any{"voiceName": voice}}},
		},
	}
	raw, err := r.ttsJSON(ctx, r.cfg.BaseURL+"/"+model+":generateContent", body, googleKey(r.call.Secret))
	if err != nil {
		return nil, err
	}
	cand := obj(firstOf(arr(raw["candidates"])))
	for _, p := range arr(obj(cand["content"])["parts"]) {
		if d := str(obj(obj(p)["inlineData"]), "data"); d != "" {
			pcm, err := base64.StdEncoding.DecodeString(d)
			if err != nil {
				break
			}
			return &ttsAudio{b64: base64.StdEncoding.EncodeToString(pcmToWav(pcm)), format: "wav"}, nil
		}
	}
	reason := firstNonEmpty(str(cand, "finishReason"), str(obj(raw["promptFeedback"]), "blockReason"), "unknown")
	return nil, &upstreamErr{status: http.StatusBadGateway, msg: fmt.Sprintf("Gemini TTS returned no audio (finishReason: %s, voice: %s, model: %s)", reason, voice, model)}
}

var xaiAudioTypes = map[string]string{"mp3": "audio/mpeg", "wav": "audio/wav", "pcm": "audio/pcm", "mulaw": "audio/basic", "ulaw": "audio/basic", "alaw": "audio/alaw"}

func (r *mediaReq) ttsXAI(ctx context.Context, text, respFormat string) (*ttsAudio, error) {
	def := r.cfg.DefaultModel
	if r.call.Model != def && !strings.HasPrefix(r.call.Model, def+"/") {
		return nil, badRequest("Unsupported Grok speech model")
	}
	_, voice := r.voiceOf(def, r.cfg.DefaultVoice)
	if v := str(r.body, "voice_id"); v != "" {
		voice = v
	}
	of := obj(r.body["output_format"])
	codec := str(of, "codec")
	if codec == "" {
		codec = respFormat
		if codec == "json" {
			codec = "mp3"
		}
	}
	ct, ok := xaiAudioTypes[codec]
	if !ok {
		return nil, badRequest("Unsupported Grok speech output format")
	}
	outFmt := map[string]any{"codec": codec}
	for k, v := range of {
		outFmt[k] = v
	}
	lang := firstNonEmpty(str(r.body, "language"), "auto")
	body := map[string]any{"text": text, "voice_id": voice, "language": lang, "output_format": outFmt}
	for _, k := range []string{"speed", "optimize_streaming_latency", "text_normalization", "with_timestamps", "replace"} {
		if v, ok := r.body[k]; ok {
			body[k] = v
		}
	}
	resp, b, err := r.doJSON(ctx, http.MethodPost, r.baseURL(), body, map[string]string{"Accept": "*/*"})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	if r.body["with_timestamps"] == true {
		return &ttsAudio{raw: b, ct: "application/json", format: codec}, nil
	}
	return &ttsAudio{raw: b, ct: ct, format: codec}, nil
}

func (r *mediaReq) ttsMiMo(ctx context.Context, text string) (*ttsAudio, error) {
	named := r.voiceNamed(mimoVoiceNames, "mimo_default")
	delete(r.body, "voice")
	model, voice := r.voiceOf("mimo-v2.5-tts", named)
	var instr []string
	if l := str(r.body, "language"); l != "" {
		instr = append(instr, "Speak in "+l+".")
	}
	if s := str(r.body, "style"); s != "" {
		instr = append(instr, s)
	}
	msgs := []any{map[string]any{"role": "assistant", "content": text}}
	if len(instr) > 0 {
		msgs = append([]any{map[string]any{"role": "user", "content": strings.Join(instr, " ")}}, msgs...)
	}
	raw, err := r.ttsJSON(ctx, r.baseURL(), map[string]any{"model": model, "stream": false, "messages": msgs,
		"audio": map[string]any{"format": "wav", "voice": voice}}, nil)
	if err != nil {
		return nil, err
	}
	audio := obj(obj(obj(firstOf(arr(raw["choices"])))["message"])["audio"])
	if str(audio, "data") == "" {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "MiMo TTS returned no audio"}
	}
	return &ttsAudio{b64: str(audio, "data"), format: firstNonEmpty(str(audio, "format"), "wav")}, nil
}

// ttsLocal uses the OS speech engine (macOS "say" + ffmpeg). Text is passed
// after "--" so it can never be read as an option.
func (r *mediaReq) ttsLocal(ctx context.Context, text string) (*ttsAudio, error) {
	if runtime.GOOS != "darwin" {
		return nil, configErr("local-device TTS needs macOS (say)")
	}
	dir, err := os.MkdirTemp("", "9flow-go-tts-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	aiff, mp3 := filepath.Join(dir, "out.aiff"), filepath.Join(dir, "out.mp3")
	args := []string{"-o", aiff}
	if v := r.call.Model; v != "" && !strings.HasPrefix(v, "-") {
		args = append(args, "-v", v)
	}
	args = append(args, "--", text)
	if out, err := exec.CommandContext(ctx, "say", args...).CombinedOutput(); err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "say failed: " + strings.TrimSpace(string(out))}
	}
	if out, err := exec.CommandContext(ctx, "ffmpeg", "-y", "-i", aiff, "-codec:a", "libmp3lame", "-qscale:a", "4", mp3).CombinedOutput(); err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "ffmpeg failed: " + lastLine(string(out))}
	}
	b, err := os.ReadFile(mp3)
	if err != nil {
		return nil, err
	}
	return &ttsAudio{b64: base64.StdEncoding.EncodeToString(b), format: "mp3"}, nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[i+1:]
	}
	return s
}

// ttsPolly calls AWS Polly SynthesizeSpeech with SigV4 (connection options
// region + accessKeyId; the secret is the secret access key).
func (r *mediaReq) ttsPolly(ctx context.Context, text, respFormat string) (*ttsAudio, error) {
	region := firstNonEmpty(r.call.Options["region"], "us-east-1")
	if !validRegion(region) {
		return nil, configErr("invalid AWS region %q", region)
	}
	keyID := r.call.Options["accessKeyId"]
	if keyID == "" {
		return nil, configErr("aws-polly needs connection option 'accessKeyId'")
	}
	engine, voice := "neural", "Joanna"
	if m := r.call.Model; m != "" {
		if i := strings.Index(m, "/"); i > 0 {
			engine, voice = m[:i], m[i+1:]
		} else {
			voice = m
		}
	}
	if v := str(r.body, "voice"); v != "" {
		voice = v
	}
	of := "mp3"
	switch respFormat {
	case "ogg", "opus":
		of = "ogg_vorbis"
	case "pcm":
		of = "pcm"
	}
	body, _ := json.Marshal(map[string]any{"Text": text, "OutputFormat": of, "VoiceId": voice, "Engine": engine})
	target := "https://polly." + region + ".amazonaws.com/v1/speech"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	signV4(req, body, awsCredentials{AccessKeyID: keyID, SecretAccessKey: r.call.Secret, SessionToken: r.call.Options["sessionToken"]},
		region, "polly", r.e.now())
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := readLimited(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	f := map[string]string{"mp3": "mp3", "ogg_vorbis": "ogg", "pcm": "pcm"}[of]
	return &ttsAudio{b64: base64.StdEncoding.EncodeToString(b), format: f}, nil
}

// ttsGeneric covers the registry "format" handlers (genericFormats.js).
func (r *mediaReq) ttsGeneric(ctx context.Context, text string) (*ttsAudio, error) {
	def := ""
	for _, m := range r.call.Provider.Models {
		if m.Kind == "tts" {
			def = m.ID
			break
		}
	}
	if def == "" && len(r.cfg.Models) > 0 {
		def = r.cfg.Models[0].ID
	}
	model, voice := r.voiceOf(def, "")
	base := r.baseURL()
	switch r.cfg.Format {
	case "deepgram":
		u, err := url.Parse(base)
		if err != nil {
			return nil, configErr("bad base URL")
		}
		q := u.Query()
		q.Set("model", firstNonEmpty(model, "aura-asteria-en"))
		u.RawQuery = q.Encode()
		return r.audioPost(ctx, u.String(), map[string]any{"text": text}, map[string]string{"Authorization": "Token " + r.call.Secret}, "mp3")
	case "nvidia-tts":
		return r.audioPost(ctx, base, map[string]any{"input": map[string]any{"text": text}, "voice": firstNonEmpty(voice, "default"), "model": model}, nil, "wav")
	case "huggingface-tts":
		if model == "" || strings.Contains(model, "..") {
			return nil, badRequest("Invalid HuggingFace model ID")
		}
		return r.audioPost(ctx, base+"/"+model, map[string]any{"inputs": text}, nil, "wav")
	case "inworld":
		raw, err := r.ttsJSON(ctx, base, map[string]any{"text": text, "voiceId": firstNonEmpty(voice, "Alex"),
			"modelId": firstNonEmpty(model, "inworld-tts-1.5-mini"), "audioConfig": map[string]any{"audioEncoding": "MP3"}},
			map[string]string{"Authorization": "Basic " + r.call.Secret})
		if err != nil {
			return nil, err
		}
		if str(raw, "audioContent") == "" {
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Inworld TTS returned no audio"}
		}
		return &ttsAudio{b64: str(raw, "audioContent"), format: "mp3"}, nil
	case "cartesia":
		body := map[string]any{"model_id": firstNonEmpty(model, "sonic-2"), "transcript": text,
			"output_format": map[string]any{"container": "mp3", "bit_rate": 128000, "sample_rate": 44100}}
		if voice != "" {
			body["voice"] = map[string]any{"mode": "id", "id": voice}
		}
		return r.audioPost(ctx, base, body, map[string]string{"X-API-Key": r.call.Secret, "Authorization": "", "Cartesia-Version": "2024-06-10"}, "mp3")
	case "playht":
		user, key, _ := strings.Cut(r.call.Secret, ":")
		if key == "" {
			key, user = user, ""
		}
		return r.audioPost(ctx, base, map[string]any{"text": text,
			"voice":        firstNonEmpty(voice, "s3://voice-cloning-zero-shot/d9ff78ba-d016-47f6-b0ef-dd630f59414e/female-cs/manifest.json"),
			"voice_engine": firstNonEmpty(model, "PlayDialog"), "output_format": "mp3", "speed": 1},
			map[string]string{"Accept": "audio/mpeg", "X-USER-ID": user, "Authorization": "Bearer " + key}, "mp3")
	case "coqui":
		body := map[string]any{"text": text}
		if voice != "" {
			body["speaker_id"] = voice
		}
		return r.audioPost(ctx, base, body, nil, "wav")
	case "tortoise":
		return r.audioPost(ctx, base, map[string]any{"text": text, "voice": firstNonEmpty(voice, "random")}, nil, "wav")
	case "minimax-tts":
		return r.ttsMiniMax(ctx, base, text, model, voice)
	case "fish-audio":
		body := map[string]any{"text": text, "format": "mp3"}
		if voice != "" {
			body["reference_id"] = voice
		}
		return r.audioPost(ctx, base, body, map[string]string{"model": firstNonEmpty(model, "s2.1-pro-free")}, "mp3")
	case "hyperbolic":
		raw, err := r.ttsJSON(ctx, base, map[string]any{"text": text}, nil)
		if err != nil {
			return nil, err
		}
		return &ttsAudio{b64: str(raw, "audio"), format: "mp3"}, nil
	}
	return nil, badRequest("Provider '%s' does not support TTS via this route.", r.call.Provider.ID)
}

var hexRe = regexp.MustCompile(`^[0-9a-fA-F]+$`)

func (r *mediaReq) ttsMiniMax(ctx context.Context, base, text, model, voice string) (*ttsAudio, error) {
	resp, b, err := r.doJSON(ctx, http.MethodPost, base, map[string]any{
		"model": firstNonEmpty(model, "speech-2.8-hd"), "text": text, "stream": false, "language_boost": "auto", "output_format": "hex",
		"voice_setting": map[string]any{"voice_id": firstNonEmpty(voice, "English_expressive_narrator"), "speed": 1, "vol": 1, "pitch": 0},
		"audio_setting": map[string]any{"sample_rate": 32000, "bitrate": 128000, "format": "mp3", "channel": 1},
	}, nil)
	if err != nil {
		return nil, err
	}
	var data map[string]any
	_ = json.Unmarshal(b, &data)
	br := obj(data["base_resp"])
	if br == nil {
		br = obj(data["baseResp"])
	}
	msg := firstNonEmpty(str(br, "status_msg"), str(br, "statusMsg"), str(data, "message"))
	if resp.StatusCode >= 400 {
		return nil, badGateway("%s", firstNonEmpty(msg, strings.TrimSpace(string(b)), fmt.Sprintf("MiniMax TTS error (%d)", resp.StatusCode)))
	}
	if c, _ := num(br, "status_code"); c != 0 {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: firstNonEmpty(msg, "MiniMax TTS upstream error")}
	}
	h := strings.TrimSpace(str(obj(data["data"]), "audio"))
	if h == "" || len(h)%2 != 0 || !hexRe.MatchString(h) {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "MiniMax TTS returned invalid audio"}
	}
	raw, _ := hex.DecodeString(h)
	f := firstNonEmpty(str(obj(data["extra_info"]), "audio_format"), "mp3")
	return &ttsAudio{b64: base64.StdEncoding.EncodeToString(raw), format: f}, nil
}
