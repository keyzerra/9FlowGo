package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/handlers/geminiLiveStt.js + codexSttAudio.js
// (decodePcmAudio): realtime transcription over the Gemini Live
// BidiGenerateContent WebSocket.

const (
	liveSetupTimeout = 10 * time.Second
	liveTurnTimeout  = 60 * time.Second
	liveMaxTimeout   = 300 * time.Second
	liveChunkBytes   = 16384
	liveSampleRate   = 16000
	liveMaxSeconds   = 120
	liveMaxAudio     = 25 << 20
)

var livePCMMime = "audio/pcm;rate=" + strconv.Itoa(liveSampleRate)

func liveTimeout(f *sttForm, key string, def time.Duration) time.Duration {
	n, err := strconv.ParseFloat(f.get(key), 64)
	if err != nil || n <= 0 {
		return def
	}
	d := time.Duration(n * float64(time.Millisecond))
	if d > liveMaxTimeout {
		return liveMaxTimeout
	}
	return d
}

func liveWSURL(base, token string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid Gemini base URL")
	}
	u.Scheme = "wss"
	if strings.HasPrefix(base, "http://") {
		u.Scheme = "ws" // local test servers only
	}
	u.Path = "/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
	u.RawQuery = url.Values{"key": {token}}.Encode()
	return u.String(), nil
}

// decodePCM converts an uploaded audio container to 16-bit mono PCM with
// ffmpeg (same flags and limits as the original).
func decodePCM(ctx context.Context, audio []byte, rate int) ([]byte, error) {
	if len(audio) > liveMaxAudio {
		return nil, &upstreamErr{status: http.StatusRequestEntityTooLarge, msg: "Audio exceeds size limit"}
	}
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
		"-i", in, "-map", "0:a:0", "-vn", "-t", fmt.Sprintf("%.2f", float64(liveMaxSeconds)+0.01),
		"-threads", "1", "-ac", "1", "-ar", strconv.Itoa(rate), "-c:a", "pcm_s16le", "-f", "s16le", "pipe:1")
	var out bytes.Buffer
	cmd.Stdout = &limitWriter{w: &out, n: liveMaxSeconds * rate * 2}
	err = cmd.Run()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return nil, &upstreamErr{status: http.StatusServiceUnavailable, msg: "ffmpeg is required for transcription"}
	case errors.Is(err, errTooLong):
		return nil, badRequest("Audio duration exceeds %d seconds", liveMaxSeconds)
	case ctx.Err() != nil:
		return nil, &upstreamErr{status: http.StatusGatewayTimeout, msg: "Audio conversion timed out"}
	case err != nil || out.Len() == 0:
		return nil, badRequest("Invalid or unsupported audio")
	}
	return out.Bytes(), nil
}

var errTooLong = errors.New("audio too long")

type limitWriter struct {
	w *bytes.Buffer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.w.Len()+len(p) > l.n {
		return 0, errTooLong
	}
	return l.w.Write(p)
}

func (r *mediaReq) sttGeminiLive(ctx context.Context, f *sttForm) (*port.UpstreamResponse, error) {
	if len(f.file) == 0 {
		return nil, badRequest("Empty audio file")
	}
	var pcm []byte
	if strings.ToLower(strings.ReplaceAll(f.fileType, " ", "")) == livePCMMime {
		if len(f.file)%2 != 0 || len(f.file) > liveMaxSeconds*liveSampleRate*2 {
			return nil, badRequest("Invalid PCM audio length")
		}
		pcm = f.file
	} else {
		var err error
		if pcm, err = decodePCM(ctx, f.file, liveSampleRate); err != nil {
			return nil, err
		}
	}
	instruction := firstNonEmptyStr(f.get("prompt"), "Transcribe the spoken audio verbatim.")
	system := f.get("system_instruction")
	if system == "" {
		system = instruction
		if l := f.get("language"); l != "" {
			system += " Language: " + l + "."
		}
	}
	setupTimeout := liveTimeout(f, "setup_timeout_ms", liveSetupTimeout)
	turnTimeout := liveTimeout(f, "turn_timeout_ms", liveTurnTimeout)
	wsURL, err := liveWSURL(r.baseURL(), r.call.Secret)
	if err != nil {
		return nil, err
	}
	model := r.call.Model
	transcriptionOnly := strings.HasPrefix(model, "gemini-3.5-transcribe-live")

	setupCtx, cancelSetup := context.WithTimeout(ctx, setupTimeout)
	defer cancelSetup()
	conn, _, err := websocket.Dial(setupCtx, wsURL, &websocket.DialOptions{HTTPClient: r.client})
	if err != nil {
		if setupCtx.Err() != nil {
			return nil, &upstreamErr{status: http.StatusGatewayTimeout, msg: "Gemini Live timed out waiting for setupComplete"}
		}
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Gemini Live websocket connection failed"}
	}
	defer conn.CloseNow()
	conn.SetReadLimit(8 << 20)

	setup := map[string]any{
		"model":                   "models/" + model,
		"generationConfig":        map[string]any{"responseModalities": []string{map[bool]string{true: "TEXT", false: "AUDIO"}[transcriptionOnly]}},
		"inputAudioTranscription": map[string]any{},
	}
	if !transcriptionOnly {
		setup["systemInstruction"] = map[string]any{"parts": []any{map[string]any{"text": system}}}
	}
	send := func(c context.Context, v any) error {
		b, _ := json.Marshal(v)
		return conn.Write(c, websocket.MessageText, b)
	}
	if err := send(setupCtx, map[string]any{"setup": setup}); err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Gemini Live setup could not be sent"}
	}

	var text strings.Builder
	var chunks []string
	readCtx := setupCtx
	setupDone := false
	var turnCtx context.Context
	for {
		_, data, err := conn.Read(readCtx)
		if err != nil {
			if readCtx.Err() != nil {
				msg := "Gemini Live timed out waiting for setupComplete"
				if setupDone {
					msg = "Gemini Live transcription timed out"
				}
				return nil, &upstreamErr{status: http.StatusGatewayTimeout, msg: msg}
			}
			code := websocket.CloseStatus(err)
			if code == websocket.StatusNormalClosure && strings.TrimSpace(text.String()) != "" {
				break // partial transcript beats a hard error on graceful close
			}
			suffix := ""
			if code != -1 {
				suffix = fmt.Sprintf(" (code %d)", code)
			}
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Gemini Live socket closed before completion" + suffix}
		}
		var frame struct {
			Error *struct {
				Status  string `json:"status"`
				Message string `json:"message"`
			} `json:"error"`
			SetupComplete json.RawMessage `json:"setupComplete"`
			ServerContent *struct {
				InputTranscription *struct {
					Text string `json:"text"`
				} `json:"inputTranscription"`
				TurnComplete bool `json:"turnComplete"`
			} `json:"serverContent"`
		}
		if json.Unmarshal(data, &frame) != nil {
			continue // non-JSON frames carry no Live API semantics
		}
		if frame.Error != nil {
			st := ""
			if frame.Error.Status != "" {
				st = " (" + frame.Error.Status + ")"
			}
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Gemini Live error" + st + ": " + firstNonEmptyStr(frame.Error.Message, "unknown")}
		}
		if frame.SetupComplete != nil && !setupDone {
			setupDone = true
			var cancelTurn context.CancelFunc
			turnCtx, cancelTurn = context.WithTimeout(ctx, turnTimeout)
			defer cancelTurn()
			readCtx = turnCtx
			for off := 0; off < len(pcm); off += liveChunkBytes {
				end := min(off+liveChunkBytes, len(pcm))
				if err := send(turnCtx, map[string]any{"realtimeInput": map[string]any{"audio": map[string]any{
					"mimeType": livePCMMime, "data": base64.StdEncoding.EncodeToString(pcm[off:end])}}}); err != nil {
					return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Gemini Live socket closed while streaming audio"}
				}
			}
			if err := send(turnCtx, map[string]any{"realtimeInput": map[string]any{"audioStreamEnd": true}}); err != nil {
				return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Gemini Live socket closed before audio ended"}
			}
			continue
		}
		sc := frame.ServerContent
		if !setupDone || sc == nil {
			continue
		}
		if sc.InputTranscription != nil && strings.TrimSpace(sc.InputTranscription.Text) != "" {
			text.WriteString(sc.InputTranscription.Text)
			chunks = append(chunks, sc.InputTranscription.Text)
		}
		if sc.TurnComplete {
			break
		}
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
	if strings.EqualFold(f.get("response_format"), "verbose_json") {
		segs := make([]any, len(chunks))
		for i, c := range chunks {
			segs[i] = map[string]any{"id": i, "text": c}
		}
		return jsonResult(map[string]any{"text": text.String(), "segments": segs})
	}
	return jsonResult(map[string]any{"text": text.String()})
}

func firstNonEmptyStr(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
