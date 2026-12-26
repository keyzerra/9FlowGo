// Port of 9router open-sse/executors/chatgpt-web/imageGenHttp.js — ChatGPT Web
// image generation over plain HTTP (picture_v2): sentinel → prepare → conversation
// SSE → conversation poll → file download.
package upstream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

const (
	cgptImgMaxSSEBytes      = 16 << 20
	cgptImgMaxConversation  = 32 << 20
	cgptImgSSEDeadlineMS    = 90000
	cgptImgSSERequestMS     = cgptImgSSEDeadlineMS + 15000
	cgptImgPollInitialWait  = 5000
	cgptImgPollInterval     = 5000
	cgptImgPollTimeout      = 240000
	cgptImgDownloadTimeout  = 90000
	cgptImgPrepareTimeoutMS = 60000
	cgptImgPollFetchMS      = 30000
)

var (
	cgptFileServiceRe = regexp.MustCompile(`file-service://([A-Za-z0-9_-]+)`)
	cgptFileIDRe      = regexp.MustCompile(`\bfile_00000000[a-f0-9]{24}\b`)
	cgptSedimentRe    = regexp.MustCompile(`sediment://([A-Za-z0-9_-]+)`)
	cgptContentPolicy = regexp.MustCompile(`(?i)(content policy|violat(?:es|ed|ion)|can't create|cannot create|i can't generate|i cannot generate|not able to create|unable to create|safety)`)
	cgptIsErrorRe     = regexp.MustCompile(`"is_error"\s*:\s*true`)
	cgptImgRateLimit  = regexp.MustCompile(`ChatGPTAgentToolRateLimitException|Free plan limit for image generation`)
)

func collectChatGptIds(text string, fileIDs, sedimentIDs *[]string) {
	add := func(list *[]string, v string) {
		if v == "" {
			return
		}
		for _, x := range *list {
			if x == v {
				return
			}
		}
		*list = append(*list, v)
	}
	for _, m := range cgptFileServiceRe.FindAllStringSubmatch(text, -1) {
		add(fileIDs, m[1])
	}
	for _, m := range cgptFileIDRe.FindAllString(text, -1) {
		add(fileIDs, m)
	}
	for _, m := range cgptSedimentRe.FindAllStringSubmatch(text, -1) {
		add(sedimentIDs, m[1])
	}
}

// cgptImgGet does a GET with sentinel/auth/cookie headers.
func (r *mediaReq) cgptImgGet(ctx context.Context, url, accessToken, userAgent, cookie string, sentinel map[string]string, accept string, timeoutMS int) (*http.Response, error) {
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", accept)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	for k, v := range sentinel {
		req.Header.Set(k, v)
	}
	resp, err := r.e.send(ctx, r.call, req)
	if err != nil {
		cancel()
		return nil, err
	}
	// Caller closes body; cancel the timeout context when the body is closed.
	resp.Body = &cancelOnCloseBody{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

// cgptImgConversation runs prepare → conversation SSE for one image prompt.
func (r *mediaReq) cgptImgConversation(ctx context.Context, prompt, sizeHint, accessToken, userAgent, cookie string, sentinel map[string]string) (string, []string, []string, error) {
	prepBody, _ := json.Marshal(map[string]any{
		"action":                "next",
		"fork_from_shared_post": false,
		"parent_message_id":     randomUUID(),
		"model":                 "auto",
		"client_prepare_state":  "success",
		"timezone_offset_min":   0,
		"timezone":              "UTC",
		"conversation_mode":     map[string]any{"kind": "primary_assistant"},
		"system_hints":          []any{"picture_v2"},
		"partial_query": map[string]any{
			"id":      randomUUID(),
			"author":  map[string]any{"role": "user"},
			"content": map[string]any{"content_type": "text", "parts": []any{prompt}},
		},
		"supports_buffering":     true,
		"supported_encodings":    []any{"v1"},
		"client_contextual_info": map[string]any{"app_name": "chatgpt.com"},
	})
	prepResp, err := r.e.cgptPostJSON(ctx, r.call, cgptPrepareURL, accessToken, userAgent, cookie, sentinel, nil, prepBody, "application/json", cgptImgPrepareTimeoutMS)
	if err != nil {
		return "", nil, nil, err
	}
	prepRaw, _ := io.ReadAll(io.LimitReader(prepResp.Body, 1<<20))
	prepResp.Body.Close()
	if prepResp.StatusCode < 200 || prepResp.StatusCode >= 300 {
		status := prepResp.StatusCode
		if status == 0 {
			status = http.StatusBadGateway
		}
		return "", nil, nil, cgptErr(status, fmt.Sprintf("ChatGPT prepare failed (HTTP %d)", prepResp.StatusCode))
	}
	conduitToken := ""
	var prepJSON map[string]any
	if json.Unmarshal(prepRaw, &prepJSON) == nil {
		conduitToken, _ = prepJSON["conduit_token"].(string)
	}

	text := prompt
	if sizeHint != "" {
		text = prompt + " (aspect ratio " + sizeHint + ")"
	}
	convBody, _ := json.Marshal(map[string]any{
		"action": "next",
		"messages": []any{map[string]any{
			"id":          randomUUID(),
			"author":      map[string]any{"role": "user"},
			"create_time": float64(time.Now().UnixMilli()) / 1000,
			"content":     map[string]any{"content_type": "text", "parts": []any{text}},
			"metadata": map[string]any{
				"developer_mode_connector_ids": []any{},
				"selected_github_repos":        []any{},
				"selected_all_github_repos":    false,
				"system_hints":                 []any{"picture_v2"},
				"serialization_metadata":       map[string]any{"custom_symbol_offsets": []any{}},
			},
		}},
		"parent_message_id":        randomUUID(),
		"model":                    "auto",
		"client_prepare_state":     "sent",
		"timezone_offset_min":      0,
		"timezone":                 "UTC",
		"conversation_mode":        map[string]any{"kind": "primary_assistant"},
		"enable_message_followups": true,
		"system_hints":             []any{"picture_v2"},
		"supports_buffering":       true,
		"supported_encodings":      []any{"v1"},
		"client_contextual_info": map[string]any{
			"is_dark_mode": false, "time_since_loaded": 1200,
			"page_height": 1072, "page_width": 1724, "pixel_ratio": 1.2,
			"screen_height": 1440, "screen_width": 2560, "app_name": "chatgpt.com",
		},
		"paragen_cot_summary_display_override": "allow",
		"force_parallel_switch":                "auto",
	})
	convResp, err := r.e.cgptPostJSON(ctx, r.call, cgptConversationURL, accessToken, userAgent, cookie, sentinel, map[string]string{
		"X-Conduit-Token":     conduitToken,
		"X-Oai-Turn-Trace-Id": randomUUID(),
	}, convBody, "text/event-stream", cgptImgSSERequestMS)
	if err != nil {
		return "", nil, nil, err
	}
	defer convResp.Body.Close()
	if convResp.StatusCode < 200 || convResp.StatusCode >= 300 {
		status := convResp.StatusCode
		if status == 0 {
			status = http.StatusBadGateway
		}
		return "", nil, nil, cgptErr(status, fmt.Sprintf("ChatGPT conversation failed (HTTP %d)", convResp.StatusCode))
	}
	sseText := cgptReadSSE(convResp.Body, cgptImgMaxSSEBytes)
	conversationID := ""
	if m := cgptConversationIDRe.FindStringSubmatch(sseText); m != nil {
		conversationID = m[1]
	}
	var fileIDs, sedimentIDs []string
	collectChatGptIds(sseText, &fileIDs, &sedimentIDs)
	return conversationID, fileIDs, sedimentIDs, nil
}

type cgptImgIDs struct {
	fileIDs     []string
	sedimentIDs []string
}

// cgptImgPoll polls the conversation document until image ids appear.
func (r *mediaReq) cgptImgPoll(ctx context.Context, conversationID string, initial cgptImgIDs, accessToken, userAgent, cookie string, sentinel map[string]string) (cgptImgIDs, error) {
	started := time.Now()
	fileIDs := append([]string{}, initial.fileIDs...)
	sedimentIDs := append([]string{}, initial.sedimentIDs...)
	select {
	case <-ctx.Done():
		return cgptImgIDs{}, ctx.Err()
	case <-time.After(time.Duration(cgptImgPollInitialWait) * time.Millisecond):
	}
	filterFileIDs := func(in []string) []string {
		out := make([]string, 0, len(in))
		for _, id := range in {
			if id != "file_upload" {
				out = append(out, id)
			}
		}
		return out
	}
	for time.Since(started) <= time.Duration(cgptImgPollTimeout)*time.Millisecond {
		if ctx.Err() != nil {
			return cgptImgIDs{}, ctx.Err()
		}
		resp, err := r.cgptImgGet(ctx, cgptConvDocURL+conversationID, accessToken, userAgent, cookie, sentinel, "application/json", cgptImgPollFetchMS)
		if err != nil || resp == nil {
			select {
			case <-ctx.Done():
				return cgptImgIDs{}, ctx.Err()
			case <-time.After(time.Duration(cgptImgPollInterval) * time.Millisecond):
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			select {
			case <-ctx.Done():
				return cgptImgIDs{}, ctx.Err()
			case <-time.After(time.Duration(cgptImgPollInterval) * time.Millisecond):
			}
			continue
		}
		if resp.ContentLength > cgptImgMaxConversation {
			resp.Body.Close()
			return cgptImgIDs{}, cgptErr(http.StatusBadGateway, "ChatGPT conversation document is unexpectedly large")
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, cgptImgMaxConversation+1))
		resp.Body.Close()
		if len(raw) > cgptImgMaxConversation {
			return cgptImgIDs{}, cgptErr(http.StatusBadGateway, "ChatGPT conversation document is unexpectedly large")
		}
		text := string(raw)
		collectChatGptIds(text, &fileIDs, &sedimentIDs)
		if len(fileIDs) > 0 || len(sedimentIDs) > 0 {
			return cgptImgIDs{fileIDs: filterFileIDs(fileIDs), sedimentIDs: sedimentIDs}, nil
		}
		if cgptContentPolicy.MatchString(text) && cgptIsErrorRe.MatchString(text) {
			return cgptImgIDs{}, cgptErr(http.StatusBadRequest, "ChatGPT refused the image request (content policy)")
		}
		if cgptImgRateLimit.MatchString(text) {
			return cgptImgIDs{}, cgptErr(http.StatusTooManyRequests, "ChatGPT account has hit its image generation quota — add another account or wait for the reset")
		}
		select {
		case <-ctx.Done():
			return cgptImgIDs{}, ctx.Err()
		case <-time.After(time.Duration(cgptImgPollInterval) * time.Millisecond):
		}
	}
	return cgptImgIDs{}, cgptErr(http.StatusGatewayTimeout, "ChatGPT image generation timed out")
}

// cgptImgDownloadURL fetches a generated image and returns base64 + mime.
func (r *mediaReq) cgptImgDownloadURL(ctx context.Context, url, accessToken, userAgent, cookie string, sentinel map[string]string) (string, string, error) {
	resp, err := r.cgptImgGet(ctx, url, accessToken, userAgent, cookie, sentinel, "application/json", cgptImgDownloadTimeout)
	if err != nil || resp == nil {
		return "", "", fmt.Errorf("download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil || len(raw) == 0 {
		return "", "", fmt.Errorf("empty download")
	}
	mime := "image/png"
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		mime = strings.TrimSpace(strings.Split(ct, ";")[0])
	}
	return base64.StdEncoding.EncodeToString(raw), mime, nil
}

// cgptImgResolve turns file/sediment ids into a downloaded {b64, mime}.
func (r *mediaReq) cgptImgResolve(ctx context.Context, conversationID string, ids cgptImgIDs, accessToken, userAgent, cookie string, sentinel map[string]string) (string, string, error) {
	resolveMeta := func(metaURL string) (string, string, bool) {
		resp, err := r.cgptImgGet(ctx, metaURL, accessToken, userAgent, cookie, sentinel, "application/json", 60000)
		if err != nil || resp == nil {
			return "", "", false
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", "", false
		}
		var body map[string]any
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
			return "", "", false
		}
		url, _ := body["download_url"].(string)
		if url == "" {
			url, _ = body["url"].(string)
		}
		if url == "" {
			return "", "", false
		}
		b64, mime, err := r.cgptImgDownloadURL(ctx, url, accessToken, userAgent, cookie, sentinel)
		if err != nil {
			return "", "", false
		}
		return b64, mime, true
	}
	for _, fileID := range ids.fileIDs {
		if b64, mime, ok := resolveMeta(cgptWebURL + "/backend-api/files/" + fileID + "/download"); ok {
			return b64, mime, nil
		}
	}
	for _, sedimentID := range ids.sedimentIDs {
		if b64, mime, ok := resolveMeta(cgptWebURL + "/backend-api/conversation/" + conversationID + "/attachment/" + sedimentID + "/download"); ok {
			return b64, mime, nil
		}
	}
	return "", "", cgptErr(http.StatusBadGateway, "ChatGPT image generation produced no downloadable file")
}

// cgptImgGenerateOne runs the full picture_v2 pipeline for one image.
func (r *mediaReq) cgptImgGenerateOne(ctx context.Context, prompt, sizeHint, accessToken, userAgent, cookie string) (string, string, error) {
	sentinel, err := r.e.cgptFetchSentinelHeaders(ctx, r.call, accessToken, userAgent)
	if err != nil {
		return "", "", err
	}
	conversationID, fileIDs, sedimentIDs, err := r.cgptImgConversation(ctx, prompt, sizeHint, accessToken, userAgent, cookie, sentinel)
	if err != nil {
		return "", "", err
	}
	if conversationID == "" && len(fileIDs) == 0 && len(sedimentIDs) == 0 {
		return "", "", cgptErr(http.StatusBadGateway, "ChatGPT image conversation produced no conversation id")
	}
	ids := cgptImgIDs{fileIDs: fileIDs, sedimentIDs: sedimentIDs}
	if len(fileIDs) == 0 && len(sedimentIDs) == 0 {
		ids, err = r.cgptImgPoll(ctx, conversationID, ids, accessToken, userAgent, cookie, sentinel)
		if err != nil {
			return "", "", err
		}
	}
	return r.cgptImgResolve(ctx, conversationID, ids, accessToken, userAgent, cookie, sentinel)
}

// chatgptWebImage handles image generation for the chatgpt-web provider.
func (r *mediaReq) chatgptWebImage(ctx context.Context) (*port.UpstreamResponse, error) {
	prompt := str(r.body, "prompt")
	if prompt == "" {
		return nil, badRequest("prompt is required for image generation")
	}
	n := 1
	if v, ok := num(r.body, "n"); ok && v >= 1 {
		n = int(v)
	}
	if n < 1 {
		n = 1
	}
	if n > 4 {
		n = 4
	}
	size := str(r.body, "size")

	rawCookie := firstNonEmpty(psdString(r.call, "storageState"), r.call.Secret)
	cookie, err := cgptReadCookieHeader(rawCookie)
	if err != nil {
		return nil, cgptErr(http.StatusServiceUnavailable, cgptBrowserRequiredMsg)
	}
	userAgent := cgptUserAgent(r.call)

	var media []map[string]any
	for i := 0; i < n; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		accessToken, err := r.e.cgptFetchAccessToken(ctx, r.call, cookie, userAgent)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "turnstile") {
				return nil, cgptErr(http.StatusServiceUnavailable, cgptBrowserRequiredMsg)
			}
			return nil, err
		}
		b64, mime, err := r.cgptImgGenerateOne(ctx, prompt, size, accessToken, userAgent, cookie)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "turnstile") {
				return nil, cgptErr(http.StatusServiceUnavailable, cgptBrowserRequiredMsg)
			}
			return nil, err
		}
		media = append(media, map[string]any{"b64": b64, "mime": mime})
	}
	if len(media) == 0 {
		return nil, badRequest("prompt is required for image generation")
	}
	return executorImageResult(media)
}
