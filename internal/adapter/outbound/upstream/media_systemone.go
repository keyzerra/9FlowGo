package upstream

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// System One (decision models), from 9router open-sse/handlers/systemoneCore.js:
// the body is forwarded as it is, with the model id the upstream wants.

// systemOneURL joins a base URL saved on the account with the registry path,
// without doubling a "/v1" or "/v1/systemone" the user already included.
// Without a path the saved URL is the endpoint.
func systemOneURL(override string, p catalog.Provider) string {
	base := strings.TrimSpace(override)
	if base == "" {
		return p.SystemOneURL
	}
	if p.SystemOnePath == "" {
		return base
	}
	host, path := strings.TrimRight(base, "/"), p.SystemOnePath
	if strings.HasSuffix(host, path) {
		return host
	}
	if prefix := path[:strings.LastIndex(path, "/")]; prefix != "" && strings.HasSuffix(host, prefix) {
		return host + path[len(prefix):]
	}
	return host + path
}

func (r *mediaReq) systemOne(ctx context.Context) (*port.UpstreamResponse, error) {
	p := r.call.Provider
	target := systemOneURL(r.call.Options["baseUrl"], p)
	if target == "" {
		return nil, badRequest("Provider '%s' does not support System One.", p.ID)
	}
	if strings.Contains(target, "{accountId}") && r.call.Options["accountId"] == "" {
		return nil, badRequest("Provider '%s' requires accountId in providerSpecificData.", p.ID)
	}
	target, err := fillAccountID(target, r.call)
	if err != nil {
		return nil, err
	}
	if strings.Contains(target, "{model}") {
		if !safeModelPath.MatchString(r.call.Model) || strings.Contains(r.call.Model, "..") {
			return nil, badRequest("invalid model id for System One")
		}
		target = strings.ReplaceAll(target, "{model}", r.call.Model)
	}
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "*/*")
	if r.call.Secret != "" {
		h.Set("Authorization", "Bearer "+r.call.Secret)
	} else if p.ID == "opencode" {
		h.Set("Authorization", "Bearer public") // the free lane's own credential
	}
	for k, v := range p.SystemOneHeaders {
		h.Set(k, v)
	}
	if isOpenCodeProvider(p.ID) && p.ID != "opencode-go" {
		h.Set("x-opencode-session", GenerateOpenCodeSessionID(time.Now()))
	}
	resp, b, err := r.do(ctx, http.MethodPost, target, h, r.call.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failed(resp, b)
	}
	var v map[string]any
	if json.Unmarshal(b, &v) != nil {
		return nil, badGateway("Invalid JSON response from %s", p.ID)
	}
	// Cloudflare wraps the answer as {result:{answers...}, success, errors}.
	if in := obj(v["result"]); in != nil && in["answers"] != nil && v["answers"] == nil {
		return jsonResult(in)
	}
	return rawResult(http.StatusOK, "application/json", b), nil
}
