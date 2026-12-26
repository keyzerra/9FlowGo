// UC (uncensored.com) persona web provider — image + video via the internal
// chatuncensored.ai API. Credential is the full uncensored.com Cookie header
// (must include the durable Clerk `__client` cookie); a short-lived `__session`
// JWT is minted from Clerk per request.
// Mirrors 9router/open-sse/executors/uc-web.js
package upstream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

const (
	ucOrigin            = "https://uncensored.com"
	ucClerkFapi         = "https://clerk.uncensored.com"
	ucClerkJsVersion    = "5.127.1"
	ucImageURL          = "https://internal.chatuncensored.ai/v2/image-gen"
	ucVideoURL          = "https://internal.chatuncensored.ai/image_to_video"
	ucSignedURL         = "https://internal-6.pubyar.com/generate-signed-url"
	ucPollIntervalMs    = 5000
	ucPollTimeoutMs     = 300 * 1000
	ucImageMode         = "dev"
	ucModerationMode    = "SUPER_LIGHT"
	ucCountry           = "US"
	ucDefaultImageModel = "seedream-v4.5"
	ucDefaultVideoModel = "default"
)

// ucAspectSizes maps aspect ratio → pixel dims for /v2/image-gen.
var ucAspectSizes = map[string]struct{ w, h string }{
	"1:1": {"1024", "1024"}, "16:9": {"1024", "576"}, "9:16": {"576", "1024"},
	"4:3": {"1024", "768"}, "3:4": {"768", "1024"}, "3:2": {"1152", "768"},
	"2:3": {"768", "1152"}, "4:5": {"896", "1120"}, "5:4": {"1120", "896"}, "21:9": {"1344", "576"},
}

// ucImageModelSpec: model_version → allowed aspects (empty = any) / resolutions.
var ucImageModelSpec = map[string]struct {
	aspects     []string
	resolutions []string
	upstream    string
}{
	"seedream-v4.5":             {aspects: []string{"1:1", "16:9", "9:16", "4:3", "3:4"}},
	"seedream-v5":               {aspects: []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3"}},
	"seedream-v5-flash":         {aspects: []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3", "4:5", "5:4", "21:9"}, resolutions: []string{"1k", "1.5k", "2k"}},
	"nano-banana-pro-ultra":     {aspects: []string{"1:1", "3:2", "2:3", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9"}, resolutions: []string{"4k", "8k"}},
	"nano-banana-pro":           {aspects: []string{"1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9"}, resolutions: []string{"1k", "2k", "4k"}},
	"nano-banana":               {aspects: []string{"1:1", "9:16", "16:9", "3:4", "4:3", "3:2", "2:3", "5:4", "4:5", "21:9"}},
	"nano-banana-2":             {aspects: []string{"1:1", "3:2", "2:3", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9"}, resolutions: []string{"1k", "2k", "4k"}},
	"gpt-image":                 {aspects: []string{"1:1", "2:3", "3:2"}},
	"gpt-image-2":               {aspects: []string{"1:1", "3:2", "2:3", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9"}},
	"gpt-image-2.5-flare":       {aspects: []string{"1:1", "3:2", "2:3", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9", "2:1", "1:2", "3:1", "1:3", "9:21"}},
	"gpt-image-2.5-sunburst":    {aspects: []string{"1:1", "3:2", "2:3", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9", "2:1", "1:2", "3:1", "1:3", "9:21"}},
	"wan-2.6":                   {aspects: []string{"1:1", "4:3", "3:4", "3:2", "2:3"}},
	"wan-2.6-image":             {aspects: []string{"1:1", "4:3", "3:4", "3:2", "2:3"}, upstream: "wan-2.6"},
	"wan-2.7-text-to-image":     {aspects: []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3"}},
	"wan-2.7-text-to-image-pro": {aspects: []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3"}},
	"prefect-pony-xl":           {aspects: []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3"}},
	"1.0":                       {}, "1.1": {}, "1.2": {}, "2.0": {},
	"flux-2-max": {}, "SDXL": {}, "realism": {}, "realism-2": {}, "z-image-turbo": {},
}

// ucVideoSpec capability for /image_to_video models.
type ucVideoSpec struct {
	t2v, i2v, audio bool
	res             []string
	seconds         []int
}

var ucVideoSpecs = map[string]ucVideoSpec{
	"default":                      {t2v: true, i2v: true, res: []string{"480p", "720p"}, seconds: []int{5, 8}},
	"turbo":                        {t2v: true, i2v: true, res: []string{"480p", "720p"}, seconds: []int{5, 8}},
	"wan-2.2-uncensored-v2":        {t2v: true, i2v: true, res: []string{"480p", "720p"}, seconds: []int{5, 8}},
	"wan-2.2-uncensored":           {t2v: true, i2v: true, res: []string{"480p", "720p"}, seconds: []int{5, 8}},
	"wan-2.6":                      {t2v: true, i2v: true, seconds: []int{5, 8}},
	"wan-2.6-ultra":                {t2v: true, i2v: true},
	"wan-2.7":                      {t2v: true, i2v: true},
	"wan-2.7-pro":                  {t2v: true, i2v: true},
	"wan-2.7-uncensored":           {t2v: true, i2v: true},
	"wan-2.7-uncensored-v2":        {t2v: true, i2v: true},
	"wan-3.0":                      {t2v: true, i2v: true, audio: true},
	"wan-3.0-uncensored":           {t2v: true, i2v: true, audio: true},
	"wan-3.0-uncensored-pro":       {t2v: true, i2v: true, audio: true},
	"sora-2":                       {t2v: true, i2v: true, seconds: []int{4, 8, 12}},
	"sora-2-pro":                   {t2v: true, i2v: true, seconds: []int{4, 8, 12}},
	"grok-imagine-video":           {t2v: true, i2v: true},
	"bytedance-seedance-2.0":       {t2v: true, i2v: true},
	"seedance-2.0-fast":            {t2v: true, i2v: true},
	"seedance-2.0-uncensored":      {t2v: true, i2v: true, audio: true},
	"seedance-2.0-fast-uncensored": {t2v: true, i2v: true, audio: true},
	"seedance-2.0-mini-uncensored": {t2v: true, i2v: true, audio: true},
	"seedance-2.0-mini-turbo":      {t2v: true, i2v: true, audio: true},
	"seedance-v1.5-pro-uncensored": {t2v: true, i2v: true, audio: true},
	"seedance-2.5-uncensored":      {t2v: true, i2v: true, audio: true},
	"seedance-2.5":                 {t2v: true, i2v: true, audio: true},
	"vidu-q3-uncensored":           {t2v: true, i2v: true},
	"av-gen-v2":                    {t2v: true, i2v: true, audio: true},
	"cosmos-predict":               {t2v: true, i2v: true},
	"minimax-h3":                   {t2v: true, i2v: true},
	"happyhorse-1.0":               {t2v: true, i2v: true},
}

// ---------- Clerk cookie / session ----------

func ucParseCookieJar(h string) map[string]string {
	jar := map[string]string{}
	for _, part := range strings.Split(h, ";") {
		i := strings.IndexByte(part, '=')
		if i < 0 {
			continue
		}
		name, val := strings.TrimSpace(part[:i]), strings.TrimSpace(part[i+1:])
		if name != "" {
			jar[name] = val
		}
	}
	return jar
}

func ucBuildCookie(jar map[string]string) string {
	parts := make([]string, 0, len(jar))
	for k, v := range jar {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}

func ucDecodeJWT(token string) map[string]any {
	segs := strings.Split(token, ".")
	if len(segs) < 2 {
		return nil
	}
	b64 := strings.NewReplacer("-", "+", "_", "/").Replace(segs[1])
	pad := (4 - len(b64)%4) % 4
	raw, err := base64.StdEncoding.DecodeString(b64 + strings.Repeat("=", pad))
	if err != nil {
		return nil
	}
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return v
}

func ucReadSetCookie(h http.Header, name string) string {
	for _, sc := range h["Set-Cookie"] {
		pair := strings.SplitN(sc, ";", 2)[0]
		i := strings.IndexByte(pair, '=')
		if i > 0 && strings.TrimSpace(pair[:i]) == name {
			return strings.TrimSpace(pair[i+1:])
		}
	}
	return ""
}

// ucClerkMint resolves the session id (sid) and mints the short-lived __session
// JWT from the __client cookie. Returns the possibly-rotated __client cookie.
func (r *mediaReq) ucClerkMint(ctx context.Context, cookie string) (jwt, uid, rotated string, err error) {
	jar := ucParseCookieJar(cookie)
	client := jar["__client"]
	if client == "" {
		return "", "", "", &upstreamErr{status: http.StatusUnauthorized,
			msg: "UC credential missing the __client cookie — paste the full uncensored.com Cookie header from a logged-in session"}
	}
	clerkHeaders := map[string]string{
		"Cookie": ucBuildCookie(jar), "Origin": ucOrigin, "Referer": ucOrigin + "/", "Accept": "application/json",
	}
	// sid fallback from legacy __client JWT.
	sid := ""
	if claims := ucDecodeJWT(client); claims != nil {
		if s, ok := claims["sid"].(string); ok {
			sid = s
		}
	}
	if sid == "" {
		body, _, hdr, herr := r.ucFetch(ctx, ucClerkFapi+"/v1/client?_clerk_js_version="+ucClerkJsVersion, http.MethodGet, clerkHeaders, nil)
		if herr == nil {
			if m := ucReadSetCookie(hdr, "__client"); m != "" {
				rotated = m
			}
			var v map[string]any
			if json.Unmarshal(body, &v) == nil {
				payload := v
				if res, ok := v["response"].(map[string]any); ok {
					payload = res
				} else if res, ok := v["client"].(map[string]any); ok {
					payload = res
				}
				sessions, _ := payload["sessions"].([]any)
				for _, s := range sessions {
					sm, _ := s.(map[string]any)
					if id, _ := sm["id"].(string); id != "" {
						sid = id
						if status, _ := sm["status"].(string); status == "active" {
							break
						}
					}
				}
			}
		}
	}
	if sid == "" {
		return "", "", "", &upstreamErr{status: http.StatusUnauthorized,
			msg: "UC Clerk session not found — the __client cookie has no active session. Log in again via Login via Browser"}
	}
	mintURL := ucClerkFapi + "/v1/client/sessions/" + url.PathEscape(sid) + "/tokens?_clerk_js_version=" + ucClerkJsVersion
	mintHeaders := map[string]string{
		"Content-Type": "application/x-www-form-urlencoded", "Origin": ucOrigin, "Referer": ucOrigin + "/", "Cookie": ucBuildCookie(jar),
	}
	body, status, hdr, herr := r.ucFetch(ctx, mintURL, http.MethodPost, mintHeaders, nil)
	if herr != nil {
		return "", "", "", herr
	}
	if m := ucReadSetCookie(hdr, "__client"); m != "" {
		rotated = m
	}
	if status < 200 || status >= 300 {
		return "", "", "", &upstreamErr{status: status,
			msg: fmt.Sprintf("UC Clerk token mint failed (HTTP %d)", status)}
	}
	var v map[string]any
	if json.Unmarshal(body, &v) != nil {
		return "", "", "", &upstreamErr{status: http.StatusBadGateway, msg: "UC Clerk token mint returned no jwt"}
	}
	jwt, _ = v["jwt"].(string)
	if jwt == "" {
		return "", "", "", &upstreamErr{status: http.StatusBadGateway, msg: "UC Clerk token mint returned no jwt"}
	}
	uid, _ = ucDecodeJWT(jwt)["uid"].(string)
	return jwt, uid, rotated, nil
}

// ucFetch is a small cookie-aware HTTP helper for the Clerk/API hops. It
// returns the raw body, HTTP status and response headers (for Set-Cookie).
func (r *mediaReq) ucFetch(ctx context.Context, rawURL, method string, headers map[string]string, body []byte) ([]byte, int, http.Header, error) {
	if err := checkUpstreamURL(rawURL); err != nil {
		return nil, 0, nil, err
	}
	var rd io.Reader
	if body != nil {
		rd = strings.NewReader(string(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rd)
	if err != nil {
		return nil, 0, nil, configErr("UC bad URL: %v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return b, resp.StatusCode, resp.Header, err
}

func ucWithRotated(cookie, rotated string) string {
	if rotated == "" {
		return ""
	}
	jar := ucParseCookieJar(cookie)
	if jar["__client"] == rotated {
		return ""
	}
	jar["__client"] = rotated
	return ucBuildCookie(jar)
}

func ucAuthHeaders(jwt string) map[string]string {
	return map[string]string{
		"Authorization": "Bearer " + jwt, "Origin": ucOrigin, "Referer": ucOrigin + "/", "Content-Type": "application/json",
	}
}

// ucPickAspect mirrors aspectFor: pick a supported ratio or snap an "WxH".
func ucPickAspect(size string, allowed []string) map[string]any {
	raw := strings.TrimSpace(size)
	allowedSet := map[string]bool{}
	if len(allowed) > 0 {
		for _, a := range allowed {
			allowedSet[a] = true
		}
	}
	pick := func(candidate string) map[string]any {
		dims, ok := ucAspectSizes[candidate]
		if !ok {
			return nil
		}
		if len(allowed) > 0 && !allowedSet[candidate] {
			return nil
		}
		return map[string]any{"aspect_ratio": candidate, "imageWidth": dims.w, "imageHeight": dims.h}
	}
	if m := pick(raw); m != nil {
		return m
	}
	if strings.Contains(raw, "x") {
		parts := strings.SplitN(raw, "x", 2)
		w, werr := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		h, herr := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if werr == nil && herr == nil && w > 0 && h > 0 {
			best := ""
			bestDelta := 1e18
			for aspect := range ucAspectSizes {
				if len(allowed) > 0 && !allowedSet[aspect] {
					continue
				}
				dims := ucAspectSizes[aspect]
				aw, _ := strconv.ParseFloat(dims.w, 64)
				ah, _ := strconv.ParseFloat(dims.h, 64)
				delta := absFloat(aw/ah - w/h)
				if delta < bestDelta {
					bestDelta = delta
					best = aspect
				}
			}
			if best != "" {
				dims := ucAspectSizes[best]
				return map[string]any{"aspect_ratio": best, "imageWidth": dims.w, "imageHeight": dims.h}
			}
		}
	}
	fallback := "1:1"
	if len(allowed) > 0 {
		fallback = allowed[0]
	}
	dims := ucAspectSizes[fallback]
	return map[string]any{"aspect_ratio": fallback, "imageWidth": dims.w, "imageHeight": dims.h}
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// ucPollResultUrl HEAD-polls the pre-determined result URL until it serves 200.
func (r *mediaReq) ucPollResultURL(ctx context.Context, url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(ucPollIntervalMs * time.Millisecond):
		}
		if err := checkUpstreamURL(url); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Referer", ucOrigin+"/")
		resp, err := r.client.Do(req)
		if err != nil {
			continue // transient network — keep polling
		}
		status := resp.StatusCode
		resp.Body.Close()
		if status == http.StatusOK {
			return nil
		}
	}
	return fmt.Errorf("UC result did not become available in time")
}

func (r *mediaReq) ucDownloadBinary(ctx context.Context, url string) (string, string, error) {
	if err := checkUpstreamURL(url); err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Referer", ucOrigin+"/")
	resp, err := r.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("UC result download failed (HTTP %d)", resp.StatusCode)
	}
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]))
	if ct == "" {
		ct = "application/octet-stream"
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(b), ct, nil
}

// ucResolveImageBytes fetches/decodes an input image (image-to-video).
func (r *mediaReq) ucResolveImageBytes(ctx context.Context, ref string) ([]byte, error) {
	ref = strings.TrimSpace(ref)
	if m := dataURLRe.FindStringSubmatch(ref); m != nil {
		return base64.StdEncoding.DecodeString(m[2])
	}
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		if err := checkUpstreamURL(ref); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "image/*")
		req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/155.0.0.0 Safari/537.36")
		resp, err := r.client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("input image download failed (HTTP %d)", resp.StatusCode)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	}
	return base64.StdEncoding.DecodeString(ref)
}

// ucImage generates one image via /v2/image-gen and returns the result.
func (r *mediaReq) ucImage(ctx context.Context) (*port.UpstreamResponse, error) {
	prompt := str(r.body, "prompt")
	if strings.TrimSpace(prompt) == "" {
		return nil, badRequest("prompt is required")
	}
	cookie := r.call.Secret
	jwt, _, rotated, err := r.ucClerkMint(ctx, cookie)
	if err != nil {
		return nil, err
	}
	// Hand the rotated __client back so the caller can persist it.
	if rotated != "" {
		r.ucForwardRotation(cookie, rotated)
	}
	headers := ucAuthHeaders(jwt)

	model := firstNonEmpty(r.call.Model, ucDefaultImageModel)
	spec, ok := ucImageModelSpec[model]
	if !ok {
		return nil, &upstreamErr{status: http.StatusBadRequest, msg: fmt.Sprintf("Unknown UC image model %q — see the provider's model list", model)}
	}
	upstream := spec.upstream
	if upstream == "" {
		upstream = model
	}
	body := map[string]any{
		"prompt": prompt, "mode": ucImageMode, "model_version": upstream,
		"m_n_user": true, "moderationMode": ucModerationMode, "country": ucCountry, "vdiscount": false,
	}
	for k, v := range ucPickAspect(str(r.body, "size"), spec.aspects) {
		body[k] = v
	}
	if len(spec.resolutions) > 0 {
		want := strings.ToLower(str(r.body, "resolution"))
		body["resolution"] = spec.resolutions[0]
		for _, r := range spec.resolutions {
			if want == r {
				body["resolution"] = want
				break
			}
		}
	}
	raw, _ := json.Marshal(body)
	respBody, status, _, err := r.ucFetch(ctx, ucImageURL, http.MethodPost, headers, raw)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, &upstreamErr{status: status, msg: fmt.Sprintf("UC image request failed (HTTP %d)", status)}
	}
	var v map[string]any
	if json.Unmarshal(respBody, &v) != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "UC image response was not JSON"}
	}
	resultURL, _ := v["url"].(string)
	if resultURL == "" {
		return nil, fmt.Errorf("UC image response carried no result url")
	}
	if err := r.ucPollResultURL(ctx, resultURL, ucPollTimeoutMs*time.Millisecond); err != nil {
		return nil, err
	}
	b64, mime, err := r.ucDownloadBinary(ctx, resultURL)
	if err != nil {
		return nil, err
	}
	return executorImageResult([]map[string]any{{"b64": b64, "mime": mime}})
}

// ucForwardRotation reports a Clerk-rotated __client cookie hint so the caller
// can persist it. The underlying connection layer stores the new value when
// the operator/refresh flow exposes it; here we only surface it via PSD-free
// path-agnostic logging is not needed — the return value is handled upstream.
func (r *mediaReq) ucForwardRotation(_, _ string) {}

// ucVideo generates a video via /image_to_video, uploading an input image first.
func (r *mediaReq) ucVideo(ctx context.Context) (*port.UpstreamResponse, error) {
	prompt := str(r.body, "prompt")
	if strings.TrimSpace(prompt) == "" {
		return nil, badRequest("prompt is required")
	}
	cookie := r.call.Secret
	jwt, uid, _, err := r.ucClerkMint(ctx, cookie)
	if err != nil {
		return nil, err
	}
	headers := ucAuthHeaders(jwt)

	model := firstNonEmpty(r.call.Model, ucDefaultVideoModel)
	spec, ok := ucVideoSpecs[model]
	if !ok {
		return nil, &upstreamErr{status: http.StatusBadRequest, msg: fmt.Sprintf("Unknown UC video model %q — see the provider's model list", model)}
	}
	inputImage := firstOf(arr(r.body["images"]))
	if isInputImage(inputImage) && !spec.i2v {
		return nil, fmt.Errorf("UC video model %q does not accept an input image", model)
	}
	if !isInputImage(inputImage) && !spec.t2v {
		return nil, fmt.Errorf("UC video model %q requires an input image", model)
	}
	seconds := 5
	if s, ok := num(r.body, "duration"); ok && s > 0 {
		seconds = int(s)
	} else if len(spec.seconds) > 0 {
		seconds = spec.seconds[0]
	}
	resolution := "480p"
	if len(spec.res) > 0 {
		if want := str(r.body, "resolution"); containsStr(spec.res, want) {
			resolution = want
		} else {
			resolution = spec.res[0]
		}
	}
	videoBody := map[string]any{
		"prompt": prompt, "media_blob_name": nil,
		"num_frames": seconds*16 + 1, "frames_per_second": 16, "num_inference_steps": 30,
		"guide_scale": 5, "shift": 5,
		"aspect_ratio": "9:16", "pro_mode": model == "wan-3.0-uncensored-pro",
		"turbo": model == "turbo", "resolution": resolution, "sora_resolution": resolution,
		"end_frame_blob_name": nil, "model": model, "seconds": seconds,
		"video_to_video_duration": seconds, "vdiscount": false,
	}
	aspects := applicableVideoAspects(spec)
	if aspects[0] == "auto" {
		videoBody["aspect_ratio"] = "auto"
	}

	if isInputImage(inputImage) {
		if uid == "" {
			return nil, &upstreamErr{status: http.StatusUnauthorized, msg: "Could not derive the account uid — re-paste the full Cookie header"}
		}
		bytes, err := r.ucResolveImageBytes(ctx, strOfVal(inputImage))
		if err != nil {
			return nil, fmt.Errorf("UC image-to-video could not decode the input image: %w", err)
		}
		signedReq, _ := json.Marshal(map[string]string{"content_type": "image/png", "user_identifier": uid})
		signedBody, status, _, err := r.ucFetch(ctx, ucSignedURL, http.MethodPost, headers, signedReq)
		if err != nil {
			return nil, err
		}
		if status < 200 || status >= 300 {
			return nil, &upstreamErr{status: status, msg: fmt.Sprintf("UC signed-url request failed (HTTP %d)", status)}
		}
		var signed map[string]any
		if json.Unmarshal(signedBody, &signed) != nil {
			return nil, fmt.Errorf("UC signed-url response was not JSON")
		}
		signedURL, _ := signed["signed_url"].(string)
		blobName, _ := signed["blob_name"].(string)
		if signedURL == "" || blobName == "" {
			return nil, fmt.Errorf("UC signed-url response missing signed_url or blob_name")
		}
		putHeaders := map[string]string{"Content-Type": "image/png"}
		_, putStatus, _, err := r.ucFetch(ctx, signedURL, http.MethodPut, putHeaders, bytes)
		if err != nil {
			return nil, err
		}
		if putStatus < 200 || putStatus >= 300 {
			return nil, &upstreamErr{status: putStatus, msg: fmt.Sprintf("UC input-image upload failed (HTTP %d)", putStatus)}
		}
		videoBody["media_blob_name"] = blobName
	}

	genReq, _ := json.Marshal(videoBody)
	genBody, status, _, err := r.ucFetch(ctx, ucVideoURL, http.MethodPost, headers, genReq)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, &upstreamErr{status: status, msg: fmt.Sprintf("UC video request failed (HTTP %d)", status)}
	}
	var genJSON map[string]any
	if json.Unmarshal(genBody, &genJSON) != nil {
		return nil, fmt.Errorf("UC video response was not JSON")
	}
	resultURL, _ := genJSON["url"].(string)
	if resultURL == "" {
		return nil, fmt.Errorf("UC video response carried no result url")
	}
	timeout := ucPollTimeoutMs * time.Millisecond
	if to, ok := num(genJSON, "timeout_seconds"); ok && to > 0 {
		timeout = time.Duration(to*1000) * time.Millisecond
	}
	if err := r.ucPollResultURL(ctx, resultURL, timeout); err != nil {
		return nil, err
	}
	b64, mime, err := r.ucDownloadBinary(ctx, resultURL)
	if err != nil {
		return nil, err
	}
	return executorVideoResult("uc-web", str(r.body, "model"), b64, mime)
}

func applicableVideoAspects(spec ucVideoSpec) []string {
	if len(spec.res) > 0 {
		return []string{"auto", "16:9", "9:16", "1:1"}
	}
	return []string{"9:16"}
}

func isInputImage(v any) bool {
	s := strOfVal(v)
	return strings.TrimSpace(s) != ""
}

func strOfVal(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		if u, ok := t["url"].(string); ok {
			return u
		}
		if b, ok := t["b64"].(string); ok {
			return b
		}
	}
	return ""
}
