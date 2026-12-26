package upstream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Async video jobs, from 9router open-sse/handlers/videoCore.js and
// videoProviders/. Default (xAI) shape: the body is forwarded to
// {base}/{action}; polls GET {base}/{id}; JSON passes through. OpenRouter
// posts to the collection root; Vertex (Veo) is translated both ways.
//
// A creation POST is never retried: the job may exist upstream already.

var videoActions = map[string]bool{"generations": true, "edits": true, "extensions": true}

func (r *mediaReq) video(ctx context.Context) (*port.UpstreamResponse, error) {
	if r.call.JobID == "" && !videoActions[r.call.Action] {
		return nil, badRequest("Unknown video action: %s", r.call.Action)
	}
	switch r.call.Provider.ID {
	case "vertex":
		return r.videoVertex(ctx)
	case "veoaifree-web":
		return r.veoaifreeVideo(ctx)
	case "uc-web":
		return r.ucVideo(ctx)
	case "grok-web":
		return r.grokVideo(ctx)
	case "muse-web":
		return r.museWebMedia(ctx)
	case "openrouter":
		if r.call.JobID == "" && r.call.Action != "generations" {
			return nil, badRequest("OpenRouter video supports 'generations' only (got '%s')", r.call.Action)
		}
	}
	base := strings.TrimRight(r.cfg.BaseURL, "/")
	h := http.Header{}
	h.Set("Accept", "application/json")
	r.authHeaders(h)
	if r.call.JobID != "" {
		resp, b, err := r.do(ctx, http.MethodGet, base+"/"+url.PathEscape(r.call.JobID), h, nil)
		return videoResult(resp, b, err)
	}
	target := base + "/" + r.call.Action
	if r.call.Provider.ID == "openrouter" {
		target = base
		if r.call.ContentType != "" && !strings.Contains(r.call.ContentType, "application/json") {
			return nil, badRequest("OpenRouter video requires an application/json body")
		}
	}
	ct := r.call.ContentType
	if ct == "" {
		ct = "application/json"
	}
	h.Set("Content-Type", ct)
	if k := r.call.Headers["idempotency-key"]; k != "" && r.call.Provider.ID != "openrouter" {
		h.Set("Idempotency-Key", k)
	}
	resp, b, err := r.do(ctx, http.MethodPost, target, h, r.call.Body)
	return videoResult(resp, b, err)
}

func videoResult(resp *http.Response, b []byte, err error) (*port.UpstreamResponse, error) {
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(string(b))
		if len(msg) > 2000 {
			msg = msg[:2000]
		}
		return nil, &upstreamErr{status: resp.StatusCode, msg: firstNonEmpty(msg, fmt.Sprintf("HTTP %d", resp.StatusCode))}
	}
	return rawResult(resp.StatusCode, firstNonEmpty(resp.Header.Get("Content-Type"), "application/json"), b), nil
}

// Operation names look like projects/P/locations/L/publishers/X/models/M/operations/O;
// one segment per field, so a decoded id cannot carry ".." or another host.
var vertexOpRe = regexp.MustCompile(`^projects/[^/]+/locations/[^/]+/publishers/[^/]+/models/[^/]+/operations/[^/]+$`)
var vertexModelRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
var b64urlRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func decodeVertexJob(id string) (string, bool) {
	if id == "" || len(id) > 1024 || !b64urlRe.MatchString(id) {
		return "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil || base64.RawURLEncoding.EncodeToString(b) != id {
		return "", false
	}
	s := string(b)
	return s, vertexOpRe.MatchString(s) && !strings.Contains(s, "..")
}

func (r *mediaReq) vertexAuth(ctx context.Context) (token, project, location string, err error) {
	secret := strings.TrimSpace(r.call.Secret)
	location = firstNonEmpty(psdString(r.call, "location"), "us-central1")
	if !validRegion(location) {
		return "", "", "", configErr("invalid Vertex location %q", location)
	}
	project = firstNonEmpty(psdString(r.call, "projectId"), r.call.Options["project"])
	if r.call.Bearer {
		token = secret
	} else if strings.HasPrefix(secret, "{") {
		var sa serviceAccount
		if json.Unmarshal([]byte(secret), &sa) != nil || sa.ClientEmail == "" || sa.PrivateKey == "" {
			return "", "", "", badRequest("vertex secret is not a service-account JSON key")
		}
		project = firstNonEmpty(sa.ProjectID, project)
		if token, err = r.e.vertex.token(ctx, secret, sa); err != nil {
			return "", "", "", err
		}
	} else {
		return "", "", "", badRequest("Vertex video requires Service Account JSON or an OAuth access token (raw API keys are not supported)")
	}
	if project == "" || strings.ContainsAny(project, "/?#") {
		return "", "", "", badRequest("Vertex video requires a project_id — use Service Account JSON or set providerSpecificData.projectId")
	}
	return token, project, location, nil
}

func (r *mediaReq) videoVertex(ctx context.Context) (*port.UpstreamResponse, error) {
	if r.call.ContentType != "" && !strings.Contains(r.call.ContentType, "application/json") {
		return nil, badRequest("Vertex video requires an application/json body")
	}
	token, project, location, err := r.vertexAuth(ctx)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(firstNonEmpty(r.cfg.BaseURL, "https://aiplatform.googleapis.com"), "/")
	auth := map[string]string{"Authorization": "Bearer " + token}
	var raw map[string]any
	if r.call.JobID != "" {
		op, ok := decodeVertexJob(r.call.JobID)
		if !ok {
			return nil, badRequest("Invalid Vertex video job id")
		}
		modelPath := op[:strings.Index(op, "/operations/")]
		raw, err = r.postJSON(ctx, base+"/v1/"+modelPath+":fetchPredictOperation", map[string]any{"operationName": op}, auth)
	} else {
		if r.call.Action != "generations" {
			return nil, badRequest("Vertex video supports 'generations' only (got '%s')", r.call.Action)
		}
		b := r.body
		model := firstNonEmpty(r.call.Model, r.cfg.DefaultModel)
		if !vertexModelRe.MatchString(model) {
			return nil, badRequest("Invalid Vertex video model id")
		}
		if str(b, "prompt") == "" && b["image"] == nil && b["image_url"] == nil {
			return nil, badRequest("Vertex video requires a prompt or an image")
		}
		raw, err = r.postJSON(ctx, fmt.Sprintf("%s/v1/projects/%s/locations/%s/publishers/google/models/%s:predictLongRunning",
			base, url.PathEscape(project), location, model), toVertexVideoBody(b), auth)
	}
	if err != nil {
		return nil, err
	}
	return jsonResult(fromVertexOperation(raw))
}

func toVertexVideoBody(b map[string]any) map[string]any {
	inst := map[string]any{"prompt": b["prompt"]}
	img := b["image"]
	if img == nil {
		img = b["image_url"]
	}
	switch v := img.(type) {
	case map[string]any:
		inst["image"] = v
	case string:
		if m := dataURLRe.FindStringSubmatch(v); m != nil {
			inst["image"] = map[string]any{"bytesBase64Encoded": m[2], "mimeType": m[1]}
		} else {
			inst["image"] = map[string]any{"gcsUri": v}
		}
	}
	if v := obj(b["video"]); v != nil {
		inst["video"] = v
	}
	params := map[string]any{}
	if n, ok := num(b, "n"); ok {
		params["sampleCount"] = n
	}
	if d, ok := num(b, "duration"); ok {
		params["durationSeconds"] = d
	}
	for src, dst := range map[string]string{"aspect_ratio": "aspectRatio", "resolution": "resolution", "negative_prompt": "negativePrompt", "storage_uri": "storageUri"} {
		if s := str(b, src); s != "" {
			params[dst] = s
		}
	}
	if v, ok := b["seed"]; ok && v != nil {
		params["seed"] = v
	}
	if v, ok := b["generate_audio"]; ok && v != nil {
		params["generateAudio"] = v == true
	}
	out := map[string]any{"instances": []any{inst}}
	if len(params) > 0 {
		out["parameters"] = params
	}
	return out
}

func fromVertexOperation(j map[string]any) map[string]any {
	name := str(j, "name")
	if name == "" {
		return j
	}
	id := base64.RawURLEncoding.EncodeToString([]byte(name))
	if e := j["error"]; e != nil {
		return map[string]any{"id": id, "request_id": id, "status": "failed", "error": e}
	}
	if j["done"] != true {
		return map[string]any{"id": id, "request_id": id, "status": "pending"}
	}
	resp := obj(j["response"])
	samples := arr(resp["videos"])
	if samples == nil {
		samples = arr(obj(resp["generateVideoResponse"])["generatedSamples"])
	}
	var videos []any
	for _, s := range samples {
		sm := obj(s)
		vm := obj(sm["video"])
		var u, b64 any
		if x := firstNonEmpty(str(sm, "gcsUri"), str(vm, "uri"), str(sm, "uri")); x != "" {
			u = x
		}
		if x := firstNonEmpty(str(sm, "bytesBase64Encoded"), str(vm, "bytesBase64Encoded")); x != "" {
			b64 = x
		}
		videos = append(videos, map[string]any{"url": u, "b64_json": b64,
			"mime_type": firstNonEmpty(str(sm, "mimeType"), str(vm, "mimeType"), "video/mp4")})
	}
	out := map[string]any{"id": id, "request_id": id, "status": "completed", "videos": videos, "video": nil}
	if len(videos) > 0 {
		out["video"] = videos[0]
	}
	return out
}
