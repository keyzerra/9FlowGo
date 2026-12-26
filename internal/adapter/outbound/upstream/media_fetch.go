package upstream

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Web fetch (page → markdown/text/html) through a scraping provider, from
// 9router open-sse/handlers/fetch. The target URL is fetched by the provider,
// not by the gateway. Request: {url, format?, max_characters?}.

var (
	jinaTitleRe = regexp.MustCompile(`(?mi)^\s*Title:\s*(.+)$`)
	mdTitleRe   = regexp.MustCompile(`(?m)^\s*#\s+(.+)$`)
)

func (r *mediaReq) fetch(ctx context.Context) (*port.UpstreamResponse, error) {
	target := strings.TrimSpace(str(r.body, "url"))
	if target == "" {
		return nil, badRequest("url is required")
	}
	if u, err := url.Parse(target); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, badRequest("url must be an http(s) URL")
	}
	format := firstNonEmpty(str(r.body, "format"), "markdown")
	if len(r.cfg.Formats) > 0 && !slices.Contains(r.cfg.Formats, format) {
		return nil, badRequest("Unsupported format for %s. Supported: %s", r.call.Provider.ID, strings.Join(r.cfg.Formats, ", "))
	}
	maxChars := 0
	if n, ok := num(r.body, "max_characters"); ok && n > 0 {
		maxChars = int(n)
	}
	timeout := time.Duration(r.cfg.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	var (
		title, text string
		links       any
		meta        = map[string]any{"author": nil, "published_at": nil, "language": nil}
	)
	base := r.baseURL()
	switch r.call.Provider.ID {
	case "firecrawl":
		j, err := r.postJSON(ctx, base, map[string]any{"url": target, "formats": []any{format}}, nil)
		if err != nil {
			return nil, err
		}
		d := obj(j["data"])
		text, title = str(d, format), str(obj(d["metadata"]), "title")
	case "jina-reader":
		resp, b, err := r.doJSON(ctx, http.MethodPost, "https://r.jina.ai/", map[string]any{"url": target}, map[string]string{"X-Respond-With": format, "Accept": "*/*"})
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 400 {
			return nil, failed(resp, b)
		}
		text = string(b)
		if m := jinaTitleRe.FindStringSubmatch(text); m != nil {
			title = strings.TrimSpace(m[1])
		} else if m := mdTitleRe.FindStringSubmatch(text); m != nil {
			title = strings.TrimSpace(m[1])
		}
	case "tavily":
		j, err := r.postJSON(ctx, base, map[string]any{"urls": []any{target}, "extract_depth": "basic", "format": format}, nil)
		if err != nil {
			return nil, err
		}
		text = str(obj(firstOf(arr(j["results"]))), "raw_content")
	case "exa":
		j, err := r.postJSON(ctx, base, map[string]any{"ids": []any{target}, "text": true}, nil)
		if err != nil {
			return nil, err
		}
		first := obj(firstOf(arr(j["results"])))
		text, title = str(first, "text"), str(first, "title")
	case "ollama":
		j, err := r.postJSON(ctx, base, map[string]any{"url": target}, nil)
		if err != nil {
			return nil, err
		}
		c, ok := j["content"].(string)
		if !ok {
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Ollama returned an empty or invalid web fetch response"}
		}
		text, title, links = c, str(j, "title"), j["links"]
	case "tinyfish":
		if format != "markdown" && format != "html" {
			return nil, badRequest("Unsupported TinyFish format: %s", format)
		}
		resp, b, err := r.doJSON(ctx, http.MethodPost, base, map[string]any{"urls": []any{target}, "format": format}, map[string]string{"X-API-Key": r.call.Secret, "Authorization": ""})
		if err != nil {
			return nil, err
		}
		var j map[string]any
		_ = json.Unmarshal(b, &j)
		if resp.StatusCode >= 400 {
			return nil, failed(resp, b)
		}
		if fe := obj(firstOf(arr(j["errors"]))); fe != nil {
			st := http.StatusBadGateway
			if s, ok := num(fe, "status"); ok && s >= 400 {
				st = int(s)
			}
			return nil, &upstreamErr{status: st, msg: "TinyFish fetch failed: " + firstNonEmpty(str(fe, "error"), "unknown error")}
		}
		page := obj(firstOf(arr(j["results"])))
		t, ok := page["text"].(string)
		if !ok {
			return nil, &upstreamErr{status: http.StatusBadGateway, msg: "TinyFish returned no extractable content"}
		}
		text, title, links = t, str(page, "title"), page["links"]
		meta = map[string]any{"author": nilIfEmpty(str(page, "author")), "published_at": nilIfEmpty(str(page, "published_date")), "language": nilIfEmpty(str(page, "language"))}
	default:
		return nil, badRequest("Unsupported provider: %s", r.call.Provider.ID)
	}
	if maxChars > 0 {
		text = jsSlice(text, maxChars)
	}
	ms := time.Since(start).Milliseconds()
	var cost any
	if r.cfg.CostPerQuery != nil {
		cost = *r.cfg.CostPerQuery
	}
	out := map[string]any{"provider": r.call.Provider.ID, "url": target, "title": nilIfEmpty(title),
		"content":  map[string]any{"format": format, "text": text, "length": utf16Len(text)},
		"metadata": meta, "usage": map[string]any{"fetch_cost_usd": cost},
		"metrics": map[string]any{"response_time_ms": ms, "upstream_latency_ms": ms}}
	if _, ok := links.([]any); ok {
		out["links"] = links
	}
	return jsonResult(out)
}
