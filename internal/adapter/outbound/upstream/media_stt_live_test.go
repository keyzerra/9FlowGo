package upstream

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func TestGeminiLiveSTT(t *testing.T) {
	var gotSetup map[string]any
	var audioFrames int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "gk" || !strings.HasSuffix(r.URL.Path, "BidiGenerateContent") {
			http.Error(w, "bad", 400)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := context.Background()
		_, b, _ := c.Read(ctx)
		_ = json.Unmarshal(b, &gotSetup)
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"setupComplete":{}}`))
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var f map[string]any
			_ = json.Unmarshal(b, &f)
			ri, _ := f["realtimeInput"].(map[string]any)
			if _, ok := ri["audio"]; ok {
				audioFrames++
				continue
			}
			if ri["audioStreamEnd"] == true {
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"serverContent":{"inputTranscription":{"text":"hello "}}}`))
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"serverContent":{"inputTranscription":{"text":"world"},"turnComplete":true}}`))
				_, _, _ = c.Read(ctx)
				return
			}
		}
	}))
	defer srv.Close()

	r := &mediaReq{e: &HTTPExecutor{}, client: srv.Client()}
	r.call.Model = "gemini-2.5-flash-native-audio-preview-09-17"
	r.call.Secret = "gk"
	r.cfg.BaseURL = srv.URL + "/v1beta/models"
	pcm := make([]byte, liveChunkBytes*2+10)
	f := &sttForm{values: map[string][]string{"response_format": {"verbose_json"}, "language": {"id"}}, file: pcm, fileType: livePCMMime}
	resp, err := r.sttGeminiLive(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Text     string
		Segments []map[string]any
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.Text != "hello world" || len(out.Segments) != 2 {
		t.Fatalf("result: %+v", out)
	}
	if audioFrames != 3 {
		t.Fatalf("audio frames: %d", audioFrames)
	}
	setup, _ := gotSetup["setup"].(map[string]any)
	if setup["model"] != "models/gemini-2.5-flash-native-audio-preview-09-17" || setup["systemInstruction"] == nil {
		t.Fatalf("setup: %v", gotSetup)
	}
}

func TestGeminiLiveRejectsOddPCM(t *testing.T) {
	r := &mediaReq{e: &HTTPExecutor{}, client: http.DefaultClient}
	if _, err := r.sttGeminiLive(context.Background(), &sttForm{file: []byte{1, 2, 3}, fileType: livePCMMime}); err == nil {
		t.Fatal("odd PCM length must be rejected")
	}
}
