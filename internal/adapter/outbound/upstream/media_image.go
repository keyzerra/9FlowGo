package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Image generation adapters, from 9router open-sse/handlers/imageProviders.
// Every adapter returns the OpenAI images shape {created, data:[{url|b64_json}]}.

func (r *mediaReq) image(ctx context.Context) (*port.UpstreamResponse, error) {
	prompt := str(r.body, "prompt")
	if prompt == "" {
		return nil, badRequest("Missing required field: prompt")
	}
	var (
		out map[string]any
		err error
	)
	switch r.call.Provider.ID {
	case "gemini":
		out, err = r.imageGemini(ctx, prompt)
	case "sdwebui":
		out, err = r.imageSDWebUI(ctx, prompt)
	case "comfyui":
		out, err = r.imagePlain(ctx, map[string]any{"prompt": prompt})
	case "fal-ai":
		out, err = r.imageFal(ctx, prompt)
	case "stability-ai":
		out, err = r.imageStability(ctx, prompt)
	case "black-forest-labs":
		out, err = r.imageBFL(ctx, prompt)
	case "runwayml":
		out, err = r.imageRunway(ctx, prompt)
	case "nanobanana":
		out, err = r.imageNanoBanana(ctx, prompt)
	case "huggingface":
		out, err = r.imageHuggingFace(ctx, prompt)
	case "cloudflare-ai":
		out, err = r.imageCloudflare(ctx, prompt)
	case "codex":
		var stream *port.UpstreamResponse
		if out, stream, err = r.codexImage(ctx, prompt); stream != nil {
			return stream, nil
		}
	case "topaz":
		return nil, badRequest("Provider 'topaz' does not support image generation")
	case "veoaifree-web":
		out, err = webImage(r.veoaifreeImage(ctx))
	case "uc-web":
		out, err = webImage(r.ucImage(ctx))
	case "grok-web":
		out, err = webImage(r.grokImage(ctx))
	case "chatgpt-web":
		out, err = webImage(r.chatgptWebImage(ctx))
	case "gemini-web":
		out, err = webImage(r.geminiWebImage(ctx))
	case "muse-web":
		out, err = webImage(r.museWebMedia(ctx))
	default:
		out, err = r.imageOpenAI(ctx, prompt)
	}
	if err != nil {
		return nil, err
	}
	return r.imageAnswer(ctx, out)
}

// webImage reads the answer of an adapter that already built its response.
func webImage(res *port.UpstreamResponse, err error) (map[string]any, error) {
	var ue *upstreamErr
	if errors.As(err, &ue) {
		ue.remote = true
	}
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := readLimited(res.Body)
	if err != nil {
		return nil, err
	}
	if res.Status >= 400 {
		return nil, &upstreamErr{status: res.Status, msg: extractUpstreamMessage(b, res.Status), remote: true}
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil {
		return nil, badGateway("Invalid image response")
	}
	return out, nil
}

// imageAnswer writes the images as JSON, or the first one as bytes
// (?response_format=binary).
func (r *mediaReq) imageAnswer(ctx context.Context, out map[string]any) (*port.UpstreamResponse, error) {
	// Adapters that build the answer themselves leave the counters aside.
	reported := obj(out["_usage"])
	delete(out, "_usage")
	usage := reported
	if usage == nil {
		usage = obj(out["usage"])
	}
	if r.call.Headers["x-image-binary"] == "1" {
		first := obj(firstOf(arr(out["data"])))
		b64 := str(first, "b64_json")
		if b64 == "" && str(first, "url") != "" {
			b64 = r.downloadBase64(ctx, str(first, "url"))
		}
		if raw, err := base64.StdEncoding.DecodeString(b64); err == nil && len(raw) > 0 {
			name, ct := strings.ToLower(firstNonEmpty(str(r.body, "output_format"), "png")), "image/png"
			switch name {
			case "jpeg", "jpg":
				name, ct = "jpg", "image/jpeg"
			case "webp":
				ct = "image/webp"
			}
			res := rawResult(http.StatusOK, ct, raw)
			res.Headers = map[string]string{"Content-Disposition": `inline; filename="image.` + name + `"`}
			if r.call.Provider.ID == "codex" {
				for k, v := range codexUsageHeaders(usage) {
					res.Headers[k] = v
				}
			}
			if res.Usage = usage; usage == nil {
				res.Usage = map[string]any{} // still counted as one image
			}
			return res, nil
		}
	}
	res, err := jsonResult(out)
	if err == nil {
		res.Usage = reported
	}
	return res, err
}

// downloadBase64 fetches an image the provider answered with a link to.
func (r *mediaReq) downloadBase64(ctx context.Context, link string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil || checkUpstreamURL(link) != nil {
		return ""
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, err := readLimited(resp.Body)
	if err != nil || resp.StatusCode >= 400 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(b)
}

func firstOf(a []any) any {
	if len(a) == 0 {
		return nil
	}
	return a[0]
}

func sizeToAspect(size string) string {
	switch size {
	case "1024x1792":
		return "9:16"
	case "1792x1024":
		return "16:9"
	case "1024x1536":
		return "2:3"
	case "1536x1024":
		return "3:2"
	}
	return "1:1"
}

var sizeRe = regexp.MustCompile(`^(\d{2,5})x(\d{2,5})$`)

func sizeWH(size string) (int, int, bool) {
	m := sizeRe.FindStringSubmatch(strings.TrimSpace(size))
	if m == nil {
		return 0, 0, false
	}
	var w, h int
	fmt.Sscan(m[1], &w)
	fmt.Sscan(m[2], &h)
	return w, h, true
}

func (r *mediaReq) postJSON(ctx context.Context, rawURL string, v any, extra map[string]string) (map[string]any, error) {
	resp, b, err := r.doJSON(ctx, http.MethodPost, rawURL, v, extra)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Invalid JSON response from " + r.call.Provider.ID}
	}
	return out, nil
}

func (r *mediaReq) getJSON(ctx context.Context, rawURL string, extra map[string]string) (map[string]any, error) {
	resp, b, err := r.doJSON(ctx, http.MethodGet, rawURL, nil, extra)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Invalid JSON response from " + r.call.Provider.ID}
	}
	return out, nil
}

// pollJSON reads a job's state; name is the provider in the error text.
func (r *mediaReq) pollJSON(ctx context.Context, name, rawURL string, extra map[string]string) (map[string]any, error) {
	resp, b, err := r.doJSON(ctx, http.MethodGet, rawURL, nil, extra)
	if err != nil {
		return nil, badGateway("%s", err.Error())
	}
	if resp.StatusCode >= 400 {
		return nil, badGateway("%s status %d", name, resp.StatusCode)
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil {
		return nil, badGateway("Invalid JSON response from %s", r.call.Provider.ID)
	}
	return out, nil
}

func (r *mediaReq) imageOpenAI(ctx context.Context, prompt string) (map[string]any, error) {
	full := map[string]any{"model": r.call.Model, "prompt": prompt, "n": 1, "size": "1024x1024"}
	if n, ok := num(r.body, "n"); ok && n > 0 {
		full["n"] = int(n)
	}
	for _, k := range []string{"size", "quality", "style", "response_format", "output_format", "watermark", "prompt_extend", "background", "moderation"} {
		v, ok := r.body[k]
		if !ok || v == nil || v == "" {
			continue
		}
		// These are not part of the Images API: only for providers that list them.
		if (k == "watermark" || k == "prompt_extend" || k == "background" || k == "moderation") && !slices.Contains(r.cfg.BodyFields, k) {
			continue
		}
		full[k] = v
	}
	if full["response_format"] == "binary" {
		delete(full, "response_format")
	}
	if len(r.cfg.BodyFields) > 0 {
		req := map[string]any{}
		for _, f := range r.cfg.BodyFields {
			if v, ok := full[f]; ok {
				req[f] = v
			}
		}
		full = req
	}
	return r.postJSON(ctx, r.baseURL(), full, nil)
}

func (r *mediaReq) imagePlain(ctx context.Context, body map[string]any) (map[string]any, error) {
	return r.postJSON(ctx, r.baseURL(), body, map[string]string{"Authorization": ""})
}

func (r *mediaReq) imageGemini(ctx context.Context, prompt string) (map[string]any, error) {
	model := strings.TrimPrefix(r.call.Model, "models/")
	if !safeModelPath.MatchString(model) || strings.Contains(model, "..") {
		return nil, badRequest("invalid model id")
	}
	parts := []any{map[string]any{"text": prompt}}
	if refs := imageRefs(r.body); len(refs) > 0 {
		if m := dataURLRe.FindStringSubmatch(refs[0]); m != nil && strings.HasPrefix(m[1], "image/") {
			parts = append([]any{map[string]any{"inlineData": map[string]any{"mimeType": m[1], "data": m[2]}}}, parts...)
		} else if !strings.HasPrefix(refs[0], "http") && len(refs[0]) > 100 {
			parts = append([]any{map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": refs[0]}}}, parts...)
		}
	}
	body := map[string]any{
		"contents":         []any{map[string]any{"parts": parts}},
		"generationConfig": map[string]any{"responseModalities": []any{"TEXT", "IMAGE"}},
	}
	raw, err := r.postJSON(ctx, r.baseURL()+"/"+model+":generateContent", body, googleKey(r.call.Secret))
	if err != nil {
		return nil, err
	}
	var data []any
	cand := obj(firstOf(arr(raw["candidates"])))
	for _, p := range arr(obj(cand["content"])["parts"]) {
		if d := str(obj(obj(p)["inlineData"]), "data"); d != "" {
			data = append(data, map[string]any{"b64_json": d})
		}
	}
	if len(data) == 0 {
		data = []any{map[string]any{"b64_json": "", "revised_prompt": prompt}}
	}
	out := map[string]any{"created": nowSec(), "data": data}
	if u := obj(raw["usageMetadata"]); u != nil {
		out["_usage"] = u
	}
	return out, nil
}

// googleKey sends an API key the way Google wants it: as a bearer it would be
// taken for an OAuth token and refused.
func googleKey(key string) map[string]string {
	return map[string]string{"x-goog-api-key": key, "Authorization": ""}
}

func (r *mediaReq) imageSDWebUI(ctx context.Context, prompt string) (map[string]any, error) {
	w, h, ok := sizeWH(firstNonEmpty(str(r.body, "size"), "1024x1024"))
	if !ok {
		w, h = 512, 512
	}
	n := 1
	if v, ok := num(r.body, "n"); ok && v > 0 {
		n = int(v)
	}
	raw, err := r.postJSON(ctx, r.baseURL(), map[string]any{"prompt": prompt, "width": w, "height": h, "steps": 20, "batch_size": n}, map[string]string{"Authorization": ""})
	if err != nil {
		return nil, err
	}
	var data []any
	for _, img := range arr(raw["images"]) {
		data = append(data, map[string]any{"b64_json": img})
	}
	return map[string]any{"created": nowSec(), "data": data}, nil
}

func (r *mediaReq) safeModelSegment() (string, error) {
	m := r.call.Model
	if m == "" || strings.Contains(m, "..") || strings.Contains(m, "//") || strings.ContainsAny(m, "?#\\") {
		return "", badRequest("invalid model id %q", m)
	}
	return m, nil
}

func (r *mediaReq) imageFal(ctx context.Context, prompt string) (map[string]any, error) {
	model, err := r.safeModelSegment()
	if err != nil {
		return nil, err
	}
	req := map[string]any{"prompt": prompt, "num_images": 1}
	if n, ok := num(r.body, "n"); ok && n > 0 {
		req["num_images"] = int(n)
	}
	if s := str(r.body, "size"); s != "" {
		req["image_size"] = sizeToAspect(s)
	}
	if refs := imageRefs(r.body); len(refs) > 0 {
		req["image_url"] = refs[0]
	}
	auth := map[string]string{"Authorization": "Key " + r.call.Secret}
	sub, err := r.postJSON(ctx, r.baseURL()+"/"+model, req, auth)
	if err != nil {
		return nil, err
	}
	statusURL, responseURL := str(sub, "status_url"), str(sub, "response_url")
	if checkUpstreamURL(statusURL) != nil || checkUpstreamURL(responseURL) != nil {
		return nil, badGateway("Fal: no status URL returned")
	}
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	for {
		if err := waitPoll(ctx); err != nil {
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Fal polling timeout"}
		}
		s, err := r.pollJSON(ctx, "Fal", statusURL, auth)
		if err != nil {
			return nil, err
		}
		switch str(s, "status") {
		case "COMPLETED":
			res, err := r.pollJSON(ctx, "Fal", responseURL, auth)
			if err != nil {
				return nil, err
			}
			imgs := arr(res["images"])
			if imgs == nil && res["image"] != nil {
				imgs = []any{res["image"]}
			}
			var data []any
			for _, im := range imgs {
				u := str(obj(im), "url")
				if s, ok := im.(string); ok {
					u = s
				}
				data = append(data, map[string]any{"url": u})
			}
			return map[string]any{"created": nowSec(), "data": data}, nil
		case "FAILED":
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: firstNonEmpty(str(s, "error"), "Fal generation failed")}
		}
	}
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func (r *mediaReq) imageStability(ctx context.Context, prompt string) (map[string]any, error) {
	model := r.call.Model
	endpoint := "core"
	switch {
	case strings.Contains(model, "ultra"):
		endpoint = "ultra"
	case strings.Contains(model, "sd3"):
		endpoint = "sd3"
	}
	of := strings.ToLower(str(r.body, "output_format"))
	if of == "" {
		of = "png"
	}
	req := map[string]any{"prompt": prompt, "output_format": of}
	if s := str(r.body, "size"); s != "" {
		req["aspect_ratio"] = sizeToAspect(s)
	}
	if s := str(r.body, "style"); s != "" {
		req["style_preset"] = s
	}
	if strings.Contains(model, "sd3") {
		req["model"] = model
	}
	raw, err := r.postJSON(ctx, r.baseURL()+"/"+endpoint, req, nil)
	if err != nil {
		return nil, err
	}
	if img := str(raw, "image"); img != "" {
		return map[string]any{"created": nowSec(), "data": []any{map[string]any{"b64_json": img}}}, nil
	}
	return map[string]any{"created": nowSec(), "data": []any{}}, nil
}

func (r *mediaReq) imageBFL(ctx context.Context, prompt string) (map[string]any, error) {
	model, err := r.safeModelSegment()
	if err != nil {
		return nil, err
	}
	req := map[string]any{"prompt": prompt}
	if w, h, ok := sizeWH(str(r.body, "size")); ok {
		req["width"], req["height"] = w, h
	}
	if refs := imageRefs(r.body); len(refs) > 0 {
		req["image_prompt"] = refs[0]
	}
	auth := map[string]string{"x-key": r.call.Secret, "Authorization": ""}
	sub, err := r.postJSON(ctx, r.baseURL()+"/"+model, req, auth)
	if err != nil {
		return nil, err
	}
	poll := str(sub, "polling_url")
	if checkUpstreamURL(poll) != nil {
		return nil, badGateway("BFL: no polling_url returned")
	}
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	for {
		if err := waitPoll(ctx); err != nil {
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: "BFL polling timeout"}
		}
		s, err := r.pollJSON(ctx, "BFL", poll, auth)
		if err != nil {
			return nil, err
		}
		switch str(s, "status") {
		case "Ready":
			if sample := str(obj(s["result"]), "sample"); sample != "" {
				return map[string]any{"created": nowSec(), "data": []any{map[string]any{"url": sample}}}, nil
			}
			return map[string]any{"created": nowSec(), "data": []any{}}, nil
		case "Error", "Failed":
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: firstNonEmpty(str(s, "error"), "BFL generation failed")}
		}
	}
}

func (r *mediaReq) imageRunway(ctx context.Context, prompt string) (map[string]any, error) {
	model := r.call.Model
	isVideo := !strings.Contains(model, "image")
	ratio := sizeToAspect(str(r.body, "size"))
	refs := imageRefs(r.body)
	path := "text_to_image"
	req := map[string]any{"promptText": prompt, "model": model, "ratio": ratio}
	if isVideo {
		path = "image_to_video"
		req["duration"] = 5
		if len(refs) > 0 {
			req["promptImage"] = refs[0]
		}
	} else if len(refs) > 0 {
		req["referenceImages"] = []any{map[string]any{"uri": refs[0]}}
	}
	hdr := map[string]string{"X-Runway-Version": "2024-11-06"}
	sub, err := r.postJSON(ctx, r.baseURL()+"/"+path, req, hdr)
	if err != nil {
		return nil, err
	}
	id := str(sub, "id")
	if id == "" {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Runway: no task id returned"}
	}
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	for {
		if err := waitPoll(ctx); err != nil {
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Runway polling timeout"}
		}
		s, err := r.pollJSON(ctx, "Runway", r.baseURL()+"/tasks/"+url.PathEscape(id), hdr)
		if err != nil {
			return nil, err
		}
		switch str(s, "status") {
		case "SUCCEEDED":
			var data []any
			for _, u := range arr(s["output"]) {
				data = append(data, map[string]any{"url": u})
			}
			return map[string]any{"created": nowSec(), "data": data}, nil
		case "FAILED", "CANCELLED":
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: firstNonEmpty(str(s, "failure"), "Runway task failed")}
		}
	}
}

func (r *mediaReq) imageNanoBanana(ctx context.Context, prompt string) (map[string]any, error) {
	refs := imageRefs(r.body)
	n := 1
	if v, ok := num(r.body, "n"); ok && v > 0 {
		n = int(v)
	}
	req := map[string]any{"prompt": prompt, "type": "TEXTTOIAMGE", "numImages": n,
		"image_size": sizeToAspect(str(r.body, "size")), "callBackUrl": "https://localhost/callback"}
	if len(refs) > 0 {
		req["type"] = "IMAGETOIAMGE"
		if len(refs) > 1 && str(r.body, "image") != "" {
			refs = append(refs[1:len(refs):len(refs)], refs[0]) // "images" first
		}
		req["imageUrls"] = refs
	}
	sub, err := r.postJSON(ctx, r.baseURL(), req, nil)
	if err != nil {
		return nil, err
	}
	if c, _ := num(sub, "code"); c != 200 {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: firstNonEmpty(str(sub, "msg"), "NanoBanana submit failed")}
	}
	task := str(obj(sub["data"]), "taskId")
	if task == "" {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "NanoBanana: no taskId returned"}
	}
	poll := r.cfg.PollURL + "?taskId=" + url.QueryEscape(task)
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	for {
		if err := waitPoll(ctx); err != nil {
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: "NanoBanana polling timeout"}
		}
		s, err := r.pollJSON(ctx, "NanoBanana", poll, nil)
		if err != nil {
			return nil, err
		}
		d := obj(s["data"])
		switch flag, _ := num(d, "successFlag"); flag {
		case 1:
			resp := obj(d["response"])
			if u := firstNonEmpty(str(resp, "resultImageUrl"), str(resp, "originImageUrl")); u != "" {
				return map[string]any{"created": nowSec(), "data": []any{map[string]any{"url": u, "revised_prompt": prompt}}}, nil
			}
			return map[string]any{"created": nowSec(), "data": []any{}}, nil
		case 2, 3:
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: firstNonEmpty(str(d, "errorMessage"), "NanoBanana generation failed")}
		}
	}
}

// imageHuggingFace routes through the HF inference router (model map) or a
// connection-level custom endpoint.
func (r *mediaReq) imageHuggingFace(ctx context.Context, prompt string) (map[string]any, error) {
	model, err := r.safeModelSegment()
	if err != nil {
		return nil, err
	}
	custom := strings.TrimSpace(r.call.Options["baseUrl"]) != ""
	var (
		target    string
		task      = "text-to-image"
		imgField  = "image_urls"
		falRouter bool
	)
	if custom {
		target = r.baseURL() + "/" + model
	} else {
		entry, ok := r.cfg.ModelMap[model]
		if !ok {
			return nil, badRequest("HuggingFace: no router mapping for model %q; set a custom base URL on the connection", model)
		}
		path := ""
		switch e := entry.(type) {
		case string:
			path = e
		case map[string]any:
			path = str(e, "path")
			if t := str(e, "task"); t != "" {
				task = t
			}
			if f := str(e, "imageField"); f != "" {
				imgField = f
			}
		}
		target = strings.TrimRight(r.cfg.BaseURL, "/") + "/" + path
		falRouter = strings.HasPrefix(path, "fal-ai/")
	}
	refs := imageRefs(r.body)
	var req map[string]any
	if !falRouter {
		if task == "image-to-image" {
			if len(refs) == 0 {
				return nil, badRequest("HuggingFace: model %q requires a source image. Send it as \"image\" (or \"images\") in the request body.", model)
			}
			b64, _, err := r.imageBase64(ctx, refs[0])
			if err != nil {
				return nil, err
			}
			req = map[string]any{"inputs": b64, "parameters": map[string]any{"prompt": prompt}}
		} else {
			req = map[string]any{"inputs": prompt}
		}
	} else {
		req = map[string]any{"prompt": prompt, "sync_mode": true}
		if n, ok := num(r.body, "n"); ok && n > 1 {
			req["num_images"] = int(n)
		}
		if w, h, ok := sizeWH(str(r.body, "size")); ok {
			req["image_size"] = map[string]any{"width": w, "height": h}
		}
		if task == "image-to-image" {
			if len(refs) == 0 {
				return nil, badRequest("HuggingFace: model %q requires a source image. Send it as \"image\" (or \"images\") in the request body.", model)
			}
			fal := func(v string) string {
				if strings.HasPrefix(v, "http") || strings.HasPrefix(v, "data:") {
					return v
				}
				return "data:image/png;base64," + v
			}
			if imgField == "image_url" {
				req["image_url"] = fal(refs[0])
			} else {
				list := make([]any, len(refs))
				for i, v := range refs {
					list[i] = fal(v)
				}
				req[imgField] = list
			}
		}
	}
	resp, b, err := r.doJSON(ctx, http.MethodPost, target, req, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		var j map[string]any
		_ = json.Unmarshal(b, &j)
		imgs := arr(j["images"])
		if imgs == nil && j["image"] != nil {
			imgs = []any{j["image"]}
		}
		var data []any
		for _, im := range imgs {
			u := str(obj(im), "url")
			if s, ok := im.(string); ok {
				u = s
			}
			if m := dataURLRe.FindStringSubmatch(u); m != nil {
				data = append(data, map[string]any{"b64_json": m[2]})
			} else if strings.HasPrefix(u, "http") {
				if b64 := r.downloadBase64(ctx, u); b64 != "" {
					data = append(data, map[string]any{"b64_json": b64})
				}
			}
		}
		if len(data) == 0 {
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: "HuggingFace: provider returned no image"}
		}
		return map[string]any{"created": nowSec(), "data": data}, nil
	}
	return map[string]any{"created": nowSec(), "data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(b)}}}, nil
}

var cfMultipart = map[string]bool{
	"@cf/black-forest-labs/flux-2-dev":      true,
	"@cf/black-forest-labs/flux-2-klein-4b": true,
	"@cf/black-forest-labs/flux-2-klein-9b": true,
}

func (r *mediaReq) imageCloudflare(ctx context.Context, prompt string) (map[string]any, error) {
	acct := r.call.Options["accountId"]
	if !safeAccountID.MatchString(acct) {
		return nil, badRequest("cloudflare-ai requires accountId in providerSpecificData")
	}
	model := r.call.Model
	if !safeModelPath.MatchString(model) || strings.Contains(model, "..") {
		return nil, badRequest("invalid model id")
	}
	target := strings.TrimRight(r.cfg.BaseURL, "/") + "/" + acct + "/ai/run/" + model
	dims := map[string]any{}
	if w, h, ok := sizeWH(str(r.body, "size")); ok {
		dims["width"], dims["height"] = w, h
	}
	for _, k := range []string{"width", "height"} {
		if v, ok := num(r.body, k); ok {
			dims[k] = int(v)
		}
	}
	opt := []string{"negative_prompt", "guidance", "seed", "num_steps", "steps", "strength"}
	var resp *http.Response
	var b []byte
	var err error
	if cfMultipart[model] {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("prompt", prompt)
		for k, v := range dims {
			_ = mw.WriteField(k, fmt.Sprint(v))
		}
		for _, k := range opt {
			if v, ok := r.body[k]; ok && v != nil && v != "" {
				_ = mw.WriteField(k, fmt.Sprint(v))
			}
		}
		mw.Close()
		h := http.Header{}
		h.Set("Content-Type", mw.FormDataContentType())
		r.authHeaders(h)
		resp, b, err = r.do(ctx, http.MethodPost, target, h, buf.Bytes())
	} else {
		req := map[string]any{"prompt": prompt}
		for k, v := range dims {
			req[k] = v
		}
		for _, k := range opt {
			if v, ok := r.body[k]; ok && v != nil && v != "" {
				req[k] = v
			}
		}
		if s := str(r.body, "image"); s != "" {
			b64, _, err := r.imageBase64(ctx, s)
			if err != nil {
				return nil, err
			}
			req["image_b64"] = b64
			req["image"] = bytesArray(b64)
		}
		for _, k := range []string{"mask_image", "maskImage", "mask"} {
			if s := str(r.body, k); s != "" {
				b64, _, err := r.imageBase64(ctx, s)
				if err != nil {
					return nil, err
				}
				req["mask_b64"] = b64
				req["mask"] = bytesArray(b64)
				req["mask_image"] = req["mask"]
				break
			}
		}
		resp, b, err = r.doJSON(ctx, http.MethodPost, target, req, nil)
	}
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "image/") {
		return map[string]any{"created": nowSec(), "data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(b)}}}, nil
	}
	var j any
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Invalid JSON response from cloudflare-ai"}
	}
	return normalizeCloudflareImage(j), nil
}

func bytesArray(b64 string) []int {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil
	}
	out := make([]int, len(raw))
	for i, c := range raw {
		out[i] = int(c)
	}
	return out
}

func normalizeCloudflareImage(v any) map[string]any {
	m := obj(v)
	if m != nil && m["created"] != nil && arr(m["data"]) != nil {
		return m
	}
	var result any = v
	if m != nil && m["result"] != nil {
		result = m["result"]
	}
	rm := obj(result)
	for _, item := range arr(rm["responses"]) {
		if im := obj(item); im != nil && im["success"] != false && im["result"] != nil {
			return normalizeCloudflareImage(im["result"])
		}
	}
	img := ""
	if s, ok := result.(string); ok {
		img = s
	} else {
		img = firstNonEmpty(str(rm, "image"), str(obj(firstOf(arr(rm["data"]))), "b64_json"), str(obj(firstOf(arr(rm["data"]))), "url"))
	}
	var data []any
	switch {
	case img == "":
	case dataURLRe.MatchString(img):
		data = append(data, map[string]any{"b64_json": dataURLRe.FindStringSubmatch(img)[2]})
	case strings.HasPrefix(img, "http://") || strings.HasPrefix(img, "https://"):
		data = append(data, map[string]any{"url": img})
	default:
		data = append(data, map[string]any{"b64_json": img})
	}
	if data == nil {
		data = []any{}
	}
	return map[string]any{"created": nowSec(), "data": data}
}
