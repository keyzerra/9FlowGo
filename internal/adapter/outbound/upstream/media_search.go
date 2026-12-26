package upstream

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Antigravity IDE fingerprint — mirror of 9router src/mitm/antigravityIdeVersion.js.
// Matches the Hub Desktop (macOS arm64) client, kept static per JS note.
const antigravityIDEUserAgent = "antigravity/hub/2.33.0 darwin/arm64"

const (
	agContextBefore = 150
	agContextAfter  = 250
)

// agExpandSegment widens a grounded segment to its surrounding sentence(s).
func agExpandSegment(text string, segment map[string]any) string {
	if text == "" || segment == nil {
		return ""
	}
	sf, sok := segment["startIndex"].(float64)
	ef, eok := segment["endIndex"].(float64)
	if !sok || !eok {
		return ""
	}
	startIndex := int(sf)
	endIndex := int(ef)
	if startIndex < 0 || endIndex <= startIndex || endIndex > len(text) {
		return ""
	}
	start := startIndex - agContextBefore
	if start < 0 {
		start = 0
	}
	end := endIndex + agContextAfter
	if end > len(text) {
		end = len(text)
	}
	out := strings.TrimSpace(text[start:end])
	// Drop partial words at edges
	if start > 0 {
		if sp := strings.IndexAny(out, " \t\n"); sp >= 0 {
			out = "..." + out[sp:]
		}
	}
	if end < len(text) {
		if sp := strings.LastIndexAny(out, " \t\n"); sp >= 0 {
			out = out[:sp] + "..."
		}
	}
	return strings.TrimSpace(out)
}

// Web search, from 9router open-sse/handlers/search (callers.js,
// normalizers.js, chatSearch.js). Request: {query, max_results,
// search_type, country, language, time_range, offset, domain_filter,
// content_options, provider_options}. Response: {provider, query, results,
// answer, usage, metrics, errors}.
//
// Unlike the original, provider_options cannot override the provider's base
// URL: that would let an API client send the stored key to any host. The
// base URL comes from the catalog or the connection's baseUrl option.

type searchParams struct {
	query, searchType, country, language, timeRange string
	maxResults                                      int
	offset                                          int
	hasOffset                                       bool
	domainFilter                                    []string
	content                                         map[string]any
	options                                         map[string]any
}

var controlRe = regexp.MustCompile("[\x00-\x08\x0B\x0C\x0E-\x1F\x7F]")

// foldWidth turns full-width ASCII into plain ASCII, the part of the
// original's NFKC normalisation that matters for a search query.
func foldWidth(c rune) rune {
	if c >= 0xFF01 && c <= 0xFF5E {
		return c - 0xFEE0
	}
	return c
}

func sanitizeQuery(q string) (string, error) {
	if controlRe.MatchString(q) {
		return "", badRequest("Query contains invalid control characters")
	}
	q = strings.Join(strings.FieldsFunc(strings.Map(foldWidth, q), unicode.IsSpace), " ")
	if q == "" {
		return "", badRequest("Query is empty after normalization")
	}
	return q, nil
}

func (r *mediaReq) searchParams() (*searchParams, error) {
	q, err := sanitizeQuery(str(r.body, "query"))
	if err != nil {
		return nil, err
	}
	p := &searchParams{query: q, searchType: str(r.body, "search_type"), country: str(r.body, "country"),
		language: str(r.body, "language"), timeRange: str(r.body, "time_range"),
		content: obj(r.body["content_options"]), options: obj(r.body["provider_options"])}
	if p.searchType == "" {
		p.searchType = "web"
		if len(r.cfg.SearchTypes) > 0 {
			p.searchType = r.cfg.SearchTypes[0]
		}
	}
	def := r.cfg.DefaultMax
	if def == 0 {
		def = 5
	}
	mx := r.cfg.MaxMax
	if mx == 0 {
		mx = 100
	}
	p.maxResults = def
	if n, ok := num(r.body, "max_results"); ok && n > 0 {
		p.maxResults = int(n)
	}
	if p.maxResults > mx {
		p.maxResults = mx
	}
	if n, ok := num(r.body, "offset"); ok {
		p.offset, p.hasOffset = int(n), true
	}
	for _, d := range arr(r.body["domain_filter"]) {
		if s, ok := d.(string); ok && s != "" {
			p.domainFilter = append(p.domainFilter, s)
		}
	}
	return p, nil
}

func (p *searchParams) domains() (inc, exc []string) {
	for _, d := range p.domainFilter {
		if strings.HasPrefix(d, "-") {
			exc = append(exc, d[1:])
		} else {
			inc = append(inc, d)
		}
	}
	return
}

// setting reads a provider option from the request, then the connection.
func (r *mediaReq) setting(p *searchParams, key string) string {
	if s := strings.TrimSpace(str(p.options, key)); s != "" && key != "baseUrl" {
		return s
	}
	return strings.TrimSpace(r.call.Options[key])
}

func pageNumber(p *searchParams) int {
	if !p.hasOffset || p.offset <= 0 || p.maxResults <= 0 {
		return 0
	}
	return p.offset/p.maxResults + 1
}

func (r *mediaReq) search(ctx context.Context) (*port.UpstreamResponse, error) {
	p, err := r.searchParams()
	if err != nil {
		return nil, err
	}
	if r.call.Secret == "" && !strings.EqualFold(r.cfg.AuthType, "none") && !r.call.Provider.NoAuth {
		return nil, &upstreamErr{status: http.StatusUnauthorized, msg: "No credentials for provider: " + r.call.Provider.ID}
	}
	timeout := time.Duration(r.cfg.TimeoutMs) * time.Millisecond
	if timeout <= 0 || timeout > 15*time.Second {
		timeout = 15 * time.Second
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	method, target, body, hdr, err := r.buildSearch(p)
	if err != nil {
		return nil, err
	}
	h := http.Header{}
	h.Set("Accept", "application/json")
	for k, v := range hdr {
		h.Set(k, strings.Map(func(c rune) rune {
			if c > 0xFF {
				return -1
			}
			return c
		}, v))
	}
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
		h.Set("Content-Type", "application/json")
	}
	resp, b, err := r.do(ctx, method, target, h, raw)
	if err != nil {
		if ctx.Err() != nil {
			return nil, &upstreamErr{status: http.StatusGatewayTimeout, msg: r.call.Provider.ID + " timeout"}
		}
		return nil, err
	}
	if resp.StatusCode >= 400 {
		detail := r.scrub(string(b))
		if len(detail) > 200 {
			detail = detail[:200]
		}
		return nil, &upstreamErr{status: resp.StatusCode, msg: fmt.Sprintf("%s returned %d: %s", r.call.Provider.ID, resp.StatusCode, detail)}
	}
	var data any
	if err := json.Unmarshal(b, &data); err != nil {
		return nil, &upstreamErr{status: http.StatusBadGateway, msg: "Invalid JSON response from " + r.call.Provider.ID}
	}
	results, total, pagination := normalizeSearch(r.call.Provider.ID, data, p.searchType)
	off := 0
	if r.call.Provider.ID == "tinyfish" && p.hasOffset && p.offset > 0 {
		off = p.offset % 10
	}
	if off > len(results) {
		off = len(results)
	}
	results = results[off:]
	if len(results) > p.maxResults {
		results = results[:p.maxResults]
	}
	usage := map[string]any{"queries_used": 1, "search_cost_usd": nil}
	if r.cfg.CostPerQuery != nil {
		usage["search_cost_usd"] = *r.cfg.CostPerQuery
	}
	if r.cfg.CreditsPer != nil {
		usage["provider_credits_used"] = float64(len(results)) * *r.cfg.CreditsPer
	}
	ms := time.Since(start).Milliseconds()
	out := map[string]any{"provider": r.call.Provider.ID, "query": p.query, "results": results, "answer": nil, "usage": usage,
		"metrics": map[string]any{"response_time_ms": ms, "upstream_latency_ms": ms, "total_results_available": total}, "errors": []any{}}
	if pagination != nil {
		out["pagination"] = pagination
	}
	return jsonResult(out)
}

// buildSearch returns method, URL, JSON body (nil for GET) and headers.
func (r *mediaReq) buildSearch(p *searchParams) (string, string, map[string]any, map[string]string, error) {
	base := r.baseURL()
	tok := r.call.Secret
	bearer := map[string]string{}
	if tok != "" {
		bearer["Authorization"] = "Bearer " + tok
	}
	inc, exc := p.domains()
	qp := url.Values{}
	switch r.call.Provider.ID {
	case "serper":
		ep := "/search"
		if p.searchType == "news" {
			ep = "/news"
		}
		b := map[string]any{"q": p.query, "num": p.maxResults}
		if p.country != "" {
			b["gl"] = strings.ToLower(p.country)
		}
		if p.language != "" {
			b["hl"] = p.language
		}
		return "POST", base + ep, b, map[string]string{"X-API-Key": tok}, nil
	case "brave-search":
		ep := "/web/search"
		if p.searchType == "news" {
			ep = "/news/search"
		}
		qp.Set("q", p.query)
		qp.Set("count", fmt.Sprint(p.maxResults))
		if p.country != "" {
			qp.Set("country", p.country)
		}
		if p.language != "" {
			qp.Set("search_lang", p.language)
		}
		return "GET", base + ep + "?" + qp.Encode(), nil, map[string]string{"X-Subscription-Token": tok}, nil
	case "jina-reader":
		qp.Set("num", fmt.Sprint(p.maxResults))
		for _, d := range inc {
			qp.Add("site", d)
		}
		if p.searchType == "news" {
			qp.Set("type", "news")
		}
		if p.country != "" {
			qp.Set("gl", strings.ToLower(p.country))
		}
		if p.language != "" {
			qp.Set("hl", p.language)
		}
		h := map[string]string{"X-Respond-With": "no-content"}
		for k, v := range bearer {
			h[k] = v
		}
		return "GET", base + "/" + url.PathEscape(p.query) + "?" + qp.Encode(), nil, h, nil
	case "perplexity":
		b := map[string]any{"query": p.query, "max_results": p.maxResults}
		if p.country != "" {
			b["country"] = p.country
		}
		if p.language != "" {
			b["search_language_filter"] = []any{p.language}
		}
		if len(p.domainFilter) > 0 {
			b["search_domain_filter"] = p.domainFilter
		}
		return "POST", base, b, bearer, nil
	case "desearch":
		u, err := url.Parse(r.cfg.BaseURL)
		if err != nil {
			return "", "", nil, nil, configErr("bad base URL")
		}
		q := u.Query()
		q.Set("query", p.query)
		if p.hasOffset {
			if p.offset < 0 || p.offset > 100 {
				return "", "", nil, nil, badRequest("Desearch search offset must be an integer between 0 and 100")
			}
			q.Set("start", fmt.Sprint(p.offset))
		}
		u.RawQuery = q.Encode()
		return firstNonEmpty(r.cfg.Method, "GET"), u.String(), nil, map[string]string{"Authorization": tok}, nil
	case "exa":
		b := map[string]any{"query": p.query, "numResults": p.maxResults, "type": "auto", "text": true, "highlights": true}
		if len(inc) > 0 {
			b["includeDomains"] = inc
		}
		if len(exc) > 0 {
			b["excludeDomains"] = exc
		}
		if p.searchType == "news" {
			b["category"] = "news"
		}
		return "POST", base, b, map[string]string{"x-api-key": tok}, nil
	case "tavily":
		topic := "general"
		if p.searchType == "news" {
			topic = "news"
		}
		b := map[string]any{"query": p.query, "max_results": p.maxResults, "topic": topic}
		if len(inc) > 0 {
			b["include_domains"] = inc
		}
		if len(exc) > 0 {
			b["exclude_domains"] = exc
		}
		if p.country != "" {
			b["country"] = p.country
		}
		return "POST", base, b, bearer, nil
	case "google-pse":
		cx := r.setting(p, "cx")
		if tok == "" || cx == "" {
			return "", "", nil, nil, badRequest("Google Programmable Search requires both apiKey and cx")
		}
		qp.Set("cx", cx)
		qp.Set("q", p.query)
		qp.Set("num", fmt.Sprint(min(p.maxResults, 10)))
		if p.country != "" {
			qp.Set("gl", strings.ToLower(p.country))
		}
		if p.language != "" {
			qp.Set("hl", p.language)
		}
		if dr := map[string]string{"day": "d1", "week": "w1", "month": "m1", "year": "y1"}[p.timeRange]; dr != "" {
			qp.Set("dateRestrict", dr)
		}
		if p.hasOffset && p.offset > 0 {
			qp.Set("start", fmt.Sprint(min(p.offset+1, 91)))
		}
		qp.Set("key", tok)
		return "GET", base + "?" + qp.Encode(), nil, nil, nil
	case "linkup":
		if tok == "" {
			return "", "", nil, nil, badRequest("Linkup Search requires an API key")
		}
		depth := r.setting(p, "depth")
		if depth != "fast" && depth != "standard" && depth != "deep" {
			depth = "standard"
		}
		b := map[string]any{"q": p.query, "depth": depth, "outputType": "searchResults", "maxResults": p.maxResults}
		if len(inc) > 0 {
			b["includeDomains"] = inc
		}
		if len(exc) > 0 {
			b["excludeDomains"] = exc
		}
		if p.timeRange != "" && p.timeRange != "any" {
			to := time.Now().UTC()
			from := to
			switch p.timeRange {
			case "day":
				from = to.AddDate(0, 0, -1)
			case "week":
				from = to.AddDate(0, 0, -7)
			case "month":
				from = to.AddDate(0, -1, 0)
			case "year":
				from = to.AddDate(-1, 0, 0)
			}
			b["fromDate"], b["toDate"] = from.Format("2006-01-02"), to.Format("2006-01-02")
		}
		return "POST", base, b, bearer, nil
	case "searchapi":
		if tok == "" {
			return "", "", nil, nil, badRequest("SearchAPI requires an API key")
		}
		engine := "google"
		if p.searchType == "news" {
			engine = "google_news"
		}
		qp.Set("engine", engine)
		qp.Set("q", p.query)
		if p.country != "" {
			qp.Set("gl", strings.ToLower(p.country))
		}
		if p.language != "" {
			qp.Set("hl", p.language)
		}
		if pg := pageNumber(p); pg > 0 {
			qp.Set("page", fmt.Sprint(pg))
		}
		qp.Set("api_key", tok)
		return "GET", base + "?" + qp.Encode(), nil, nil, nil
	case "youcom":
		if tok == "" {
			return "", "", nil, nil, badRequest("You.com Search requires an API key")
		}
		qp.Set("query", p.query)
		qp.Set("count", fmt.Sprint(min(p.maxResults, 100)))
		if p.timeRange != "" && p.timeRange != "any" {
			qp.Set("freshness", p.timeRange)
		}
		if p.hasOffset && p.offset > 0 && p.maxResults > 0 {
			qp.Set("offset", fmt.Sprint(min(p.offset/p.maxResults, 9)))
		}
		if p.country != "" {
			qp.Set("country", p.country)
		}
		if p.language != "" {
			qp.Set("language", p.language)
		}
		if len(inc) > 0 {
			qp.Set("include_domains", strings.Join(inc, ","))
		}
		if len(exc) > 0 {
			qp.Set("exclude_domains", strings.Join(exc, ","))
		}
		if p.content["full_page"] == true {
			lc := "web"
			if p.searchType == "news" {
				lc = "news"
			}
			qp.Set("livecrawl", lc)
			f := "html"
			if str(p.content, "format") == "markdown" {
				f = "markdown"
			}
			qp.Add("livecrawl_formats", f)
		}
		return "GET", base + "?" + qp.Encode(), nil, map[string]string{"X-API-Key": tok}, nil
	case "searxng":
		u := base
		if !strings.HasSuffix(u, "/search") {
			u += "/search"
		}
		cat := "general"
		if p.searchType == "news" {
			cat = "news"
		}
		qp.Set("q", p.query)
		qp.Set("format", "json")
		qp.Set("categories", cat)
		if p.language != "" {
			qp.Set("language", p.language)
		}
		if p.timeRange != "" && p.timeRange != "any" {
			qp.Set("time_range", p.timeRange)
		}
		if pg := pageNumber(p); pg > 0 {
			qp.Set("pageno", fmt.Sprint(pg))
		}
		return "GET", u + "?" + qp.Encode(), nil, nil, nil
	case "xquik":
		if tok == "" {
			return "", "", nil, nil, badRequest("Xquik requires an API key")
		}
		qt := r.setting(p, "queryType")
		if qt != "" && qt != "Latest" && qt != "Top" {
			return "", "", nil, nil, badRequest("Xquik queryType must be Latest or Top")
		}
		qp.Set("q", p.query)
		qp.Set("limit", fmt.Sprint(p.maxResults))
		if c := strings.TrimSpace(str(p.options, "cursor")); c != "" {
			qp.Set("cursor", c)
		}
		if qt != "" {
			qp.Set("queryType", qt)
		}
		if p.language != "" {
			qp.Set("language", p.language)
		}
		return "GET", base + "?" + qp.Encode(), nil, map[string]string{"x-api-key": tok}, nil
	case "tinyfish":
		if p.searchType != "" && p.searchType != "web" && p.searchType != "news" && p.searchType != "research_paper" {
			return "", "", nil, nil, badRequest("Unsupported TinyFish search type")
		}
		qp.Set("query", p.query)
		if p.searchType != "" && p.searchType != "web" {
			qp.Set("domain_type", p.searchType)
		}
		if p.country != "" {
			qp.Set("location", p.country)
		}
		if p.language != "" {
			qp.Set("language", p.language)
		}
		if len(inc) > 0 {
			qp.Set("include_domains", strings.Join(inc, ","))
		}
		if len(exc) > 0 {
			qp.Set("exclude_domains", strings.Join(exc, ","))
		}
		if p.hasOffset && p.offset > 0 {
			if p.offset >= 110 {
				return "", "", nil, nil, badRequest("TinyFish search offset exceeds available pages")
			}
			if p.offset%10+p.maxResults > 10 {
				return "", "", nil, nil, badRequest("TinyFish search offset and max_results must fit within one page")
			}
			qp.Set("page", fmt.Sprint(p.offset/10))
		}
		return "GET", strings.TrimRight(r.cfg.BaseURL, "/") + "?" + qp.Encode(), nil, map[string]string{"X-API-Key": tok}, nil
	case "ollama-search":
		b := map[string]any{"query": p.query, "max_results": p.maxResults}
		if p.country != "" {
			b["country"] = p.country
		}
		if p.language != "" {
			b["language"] = p.language
		}
		return "POST", base, b, bearer, nil
	case "glm":
		b := map[string]any{"jsonrpc": "2.0", "id": fmt.Sprintf("rg-%d", time.Now().UnixNano()), "method": "tools/call",
			"params": map[string]any{"name": "web_search_prime", "arguments": map[string]any{"search_query": p.query, "count": p.maxResults}}}
		return "POST", base, b, bearer, nil
	}
	return firstNonEmpty(r.cfg.Method, "POST"), base, map[string]any{"query": p.query, "max_results": p.maxResults, "search_type": p.searchType}, bearer, nil
}

// ---------- normalizers ----------

type searchItem struct {
	title, url, snippet, published, favicon, author, sourceType, image, fullText, textFormat string
	score                                                                                    *float64
}

var schemeWWW = regexp.MustCompile(`^https?://(www\.)?`)

func makeResult(provider string, it searchItem, idx int, now string) map[string]any {
	res := map[string]any{"title": it.title, "url": it.url, "snippet": it.snippet, "position": idx + 1,
		"score": nil, "published_at": nilIfEmpty(it.published), "favicon_url": nilIfEmpty(it.favicon), "content": nil,
		"metadata": map[string]any{"author": nilIfEmpty(it.author), "language": nil, "source_type": nilIfEmpty(it.sourceType), "image_url": nilIfEmpty(it.image)},
		"citation": map[string]any{"provider": provider, "retrieved_at": now, "rank": idx + 1}, "provider_raw": nil}
	if it.url != "" {
		res["display_url"] = strings.SplitN(schemeWWW.ReplaceAllString(it.url, ""), "?", 2)[0]
	}
	if it.score != nil {
		res["score"] = math.Min(1, math.Max(0, *it.score))
	}
	if it.fullText != "" {
		f := firstNonEmpty(it.textFormat, "text")
		res["content"] = map[string]any{"format": f, "text": it.fullText, "length": utf16Len(it.fullText)}
	}
	return res
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func numPtr(v any) *float64 {
	if f, ok := v.(float64); ok {
		return &f
	}
	return nil
}

func totalOf(v any) any {
	switch t := v.(type) {
	case float64:
		return t
	case string:
		var f float64
		if _, err := fmt.Sscan(t, &f); err == nil {
			return f
		}
	}
	return nil
}

func normalizeSearch(provider string, data any, searchType string) ([]any, any, map[string]any) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	m := obj(data)
	build := func(items []any, f func(map[string]any) searchItem) []any {
		out := []any{}
		for i, it := range items {
			out = append(out, makeResult(provider, f(obj(it)), i, now))
		}
		return out
	}
	switch provider {
	case "serper":
		items := arr(m["organic"])
		if searchType == "news" {
			items = arr(m["news"])
		}
		return build(items, func(i map[string]any) searchItem {
			return searchItem{title: str(i, "title"), url: str(i, "link"), snippet: firstNonEmpty(str(i, "snippet"), str(i, "description")), published: str(i, "date")}
		}), totalOf(obj(m["searchParameters"])["totalResults"]), nil
	case "brave-search":
		c := obj(m["web"])
		if searchType == "news" {
			c = obj(m["news"])
			if c == nil {
				c = m
			}
		}
		return build(arr(c["results"]), func(i map[string]any) searchItem {
			return searchItem{title: str(i, "title"), url: str(i, "url"), snippet: str(i, "description"),
				published: firstNonEmpty(str(i, "page_age"), str(i, "age")), favicon: firstNonEmpty(str(obj(i["meta_url"]), "favicon"), str(i, "favicon"))}
		}), c["totalCount"], nil
	case "perplexity":
		r := build(arr(m["results"]), func(i map[string]any) searchItem {
			return searchItem{title: str(i, "title"), url: str(i, "url"), snippet: str(i, "snippet"), published: firstNonEmpty(str(i, "date"), str(i, "last_updated"))}
		})
		return r, len(r), nil
	case "exa":
		r := build(arr(m["results"]), func(i map[string]any) searchItem {
			text := str(i, "text")
			snip := ""
			if h := arr(i["highlights"]); len(h) > 0 {
				snip, _ = h[0].(string)
			}
			if snip == "" {
				snip = truncateRunes(text, 300)
			}
			return searchItem{title: str(i, "title"), url: str(i, "url"), snippet: snip, score: numPtr(i["score"]), published: str(i, "publishedDate"),
				favicon: str(i, "favicon"), author: str(i, "author"), image: str(i, "image"), fullText: text, textFormat: "text"}
		})
		return r, len(r), nil
	case "tavily":
		r := build(arr(m["results"]), func(i map[string]any) searchItem {
			return searchItem{title: str(i, "title"), url: str(i, "url"), snippet: str(i, "content"), score: numPtr(i["score"]),
				published: str(i, "published_date"), fullText: str(i, "raw_content"), textFormat: "text"}
		})
		return r, len(r), nil
	case "desearch":
		return build(arr(m["data"]), func(i map[string]any) searchItem {
			return searchItem{title: str(i, "title"), url: str(i, "link"), snippet: str(i, "snippet")}
		}), nil, nil
	case "tinyfish":
		return build(arr(m["results"]), func(i map[string]any) searchItem {
			var authors []string
			for _, a := range arr(i["authors"]) {
				if s, ok := a.(string); ok {
					authors = append(authors, s)
				}
			}
			return searchItem{title: str(i, "title"), url: str(i, "url"), snippet: str(i, "snippet"), published: str(i, "date"),
				sourceType: str(i, "publisher"), author: strings.Join(authors, ", ")}
		}), m["total_results"], nil
	case "google-pse":
		r := build(arr(m["items"]), func(i map[string]any) searchItem {
			pm := obj(i["pagemap"])
			img := firstNonEmpty(str(obj(firstOf(arr(pm["cse_image"]))), "src"), str(obj(firstOf(arr(pm["cse_thumbnail"]))), "src"), str(obj(firstOf(arr(pm["metatags"]))), "og:image"))
			return searchItem{title: str(i, "title"), url: str(i, "link"), snippet: str(i, "snippet"), image: img}
		})
		t := totalOf(obj(m["searchInformation"])["totalResults"])
		if t == nil {
			t = totalOf(obj(firstOf(arr(obj(m["queries"])["request"])))["totalResults"])
		}
		return r, t, nil
	case "linkup":
		r := build(arr(m["results"]), func(i map[string]any) searchItem {
			return searchItem{title: firstNonEmpty(str(i, "name"), str(i, "title")), url: str(i, "url"), snippet: firstNonEmpty(str(i, "content"), str(i, "snippet")),
				sourceType: firstNonEmpty(str(i, "type"), "web"), image: firstNonEmpty(str(i, "image_url"), str(i, "imageUrl")), fullText: str(i, "content"), textFormat: "text"}
		})
		return r, len(r), nil
	case "searchapi":
		items := arr(m["organic_results"])
		if items == nil {
			items = arr(m["top_stories"])
		}
		r := build(items, func(i map[string]any) searchItem {
			return searchItem{title: str(i, "title"), url: str(i, "link"), snippet: firstNonEmpty(str(i, "snippet"), str(i, "description")),
				published: firstNonEmpty(str(i, "date"), str(i, "published_at")), favicon: str(i, "favicon"), author: str(i, "source"), image: str(i, "thumbnail")}
		})
		t := totalOf(obj(m["search_information"])["total_results"])
		if t == nil {
			t = len(r)
		}
		return r, t, nil
	case "youcom":
		c := obj(m["results"])
		items := arr(c["web"])
		if searchType == "news" {
			items = arr(c["news"])
		}
		r := build(items, func(i map[string]any) searchItem {
			snip := ""
			for _, s := range arr(i["snippets"]) {
				if x, ok := s.(string); ok {
					snip = x
					break
				}
			}
			text, f := str(i, "markdown"), "markdown"
			if text == "" {
				text, f = str(i, "html"), "html"
			}
			return searchItem{title: str(i, "title"), url: str(i, "url"), snippet: firstNonEmpty(snip, str(i, "description")), published: str(i, "page_age"),
				favicon: str(i, "favicon_url"), image: str(i, "thumbnail_url"), sourceType: searchType, fullText: text, textFormat: f}
		})
		return r, len(r), nil
	case "searxng":
		r := build(arr(m["results"]), func(i map[string]any) searchItem {
			var engines []string
			for _, e := range arr(i["engines"]) {
				if s, ok := e.(string); ok {
					engines = append(engines, s)
				}
			}
			src := strings.Join(engines, ", ")
			if src == "" {
				src = firstNonEmpty(str(i, "engine"), str(i, "category"))
			}
			return searchItem{title: str(i, "title"), url: str(i, "url"), snippet: firstNonEmpty(str(i, "content"), str(i, "snippet")),
				published: firstNonEmpty(str(i, "publishedDate"), str(i, "published_date")), sourceType: src, image: firstNonEmpty(str(i, "thumbnail"), str(i, "img_src"))}
		})
		return r, len(r), nil
	case "xquik":
		r := build(arr(m["tweets"]), func(i map[string]any) searchItem {
			a := obj(i["author"])
			user, name := str(a, "username"), str(a, "name")
			id := str(i, "id")
			if id == "" && i["id"] != nil {
				id = fmt.Sprint(i["id"])
			}
			u := ""
			switch {
			case user != "" && id != "":
				u = "https://x.com/" + url.PathEscape(user) + "/status/" + url.PathEscape(id)
			case id != "":
				u = "https://x.com/i/web/status/" + url.PathEscape(id)
			}
			author := name
			if user != "" {
				author = "@" + user
			}
			title := "X post"
			if author != "" {
				title = author + " on X"
			}
			img := ""
			for _, md := range arr(i["media"]) {
				if s := str(obj(md), "mediaUrl"); s != "" {
					img = s
					break
				}
			}
			return searchItem{title: title, url: u, snippet: str(i, "text"), published: str(i, "createdAt"), author: author, image: img,
				sourceType: "x_post", fullText: str(i, "text"), textFormat: "text"}
		})
		var next any
		if c := str(m, "next_cursor"); c != "" {
			next = c
		}
		return r, nil, map[string]any{"has_more": m["has_next_page"] == true, "next_cursor": next}
	case "ollama-search":
		items := arr(m["results"])
		if items == nil {
			items = arr(data)
		}
		r := build(items, func(i map[string]any) searchItem {
			return searchItem{title: str(i, "title"), url: str(i, "url"), snippet: firstNonEmpty(str(i, "content"), str(i, "snippet")),
				fullText: str(i, "content"), textFormat: "text", published: str(i, "published_at"), sourceType: str(i, "source")}
		})
		return r, len(r), nil
	case "glm":
		payload := data
		if t := str(obj(firstOf(arr(obj(m["result"])["content"]))), "text"); t != "" {
			payload = nil
			_ = json.Unmarshal([]byte(t), &payload)
		}
		pm := obj(payload)
		items := arr(pm["results"])
		if items == nil {
			items = arr(pm["news"])
		}
		if items == nil {
			items = arr(payload)
		}
		r := build(items, func(i map[string]any) searchItem {
			return searchItem{title: str(i, "title"), url: firstNonEmpty(str(i, "link"), str(i, "url")), snippet: str(i, "content"),
				published: firstNonEmpty(str(i, "publish_date"), str(i, "published_at")), favicon: str(i, "icon"), sourceType: str(i, "media")}
		})
		return r, len(r), nil
	case "jina-reader":
		r := build(arr(m["data"]), func(i map[string]any) searchItem {
			return searchItem{title: str(i, "title"), url: str(i, "url"), snippet: str(i, "description"), published: str(i, "date")}
		})
		return r, len(r), nil
	}
	return []any{}, nil, nil
}

func truncateRunes(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n])
}

// ---------- chat-based search ----------

func (r *mediaReq) chatSearch(ctx context.Context) (*port.UpstreamResponse, error) {
	q, err := sanitizeQuery(str(r.body, "query"))
	if err != nil {
		return nil, err
	}
	if r.call.Secret == "" {
		return nil, &upstreamErr{status: http.StatusUnauthorized, msg: "Missing credentials (apiKey or accessToken)"}
	}
	limit := 10
	if n, ok := num(r.body, "max_results"); ok && n > 0 {
		limit = int(n)
	}
	model := firstNonEmpty(str(r.body, "search_model"), r.cfg.DefaultModel)
	id := r.call.Provider.ID
	target := strings.ReplaceAll(r.cfg.Endpoint, "{model}", url.PathEscape(model))
	if target == "" {
		target = r.call.Provider.BaseURL
	}
	var body map[string]any
	extra := map[string]string{}
	userMsg := []any{map[string]any{"role": "user", "content": q}}
	switch id {
	case "gemini":
		body = map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": q}}}}, "tools": []any{map[string]any{"google_search": map[string]any{}}}}
		extra["x-goog-api-key"] = r.call.Secret
		extra["Authorization"] = ""
	case "antigravity":
		projectID := strings.TrimSpace(psdString(r.call, "projectId"))
		if projectID == "" {
			return nil, &upstreamErr{status: http.StatusBadRequest, msg: "Antigravity account has no projectId — reconnect the account"}
		}
		body = map[string]any{
			"project":     projectID,
			"model":       model,
			"userAgent":   "antigravity",
			"requestType": "search",
			"request": map[string]any{
				"contents":         []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": q}}}},
				"tools":            []any{map[string]any{"googleSearch": map[string]any{}}},
				"generationConfig": map[string]any{"temperature": 1.0, "maxOutputTokens": 8192},
			},
		}
		extra["User-Agent"] = antigravityIDEUserAgent
	case "xai", "perplexity-agent":
		body = map[string]any{"model": model, "input": userMsg, "tools": []any{map[string]any{"type": "web_search"}}}
		if id == "perplexity-agent" {
			body["input"] = q
		}
	case "kimi":
		body = map[string]any{"model": model, "messages": userMsg, "tools": []any{map[string]any{"type": "builtin_function", "function": map[string]any{"name": "$web_search"}}}}
	case "minimax":
		body = map[string]any{"model": model, "messages": userMsg, "tools": []any{map[string]any{"type": "web_search"}}}
	case "perplexity":
		body = map[string]any{"model": model, "messages": userMsg}
	default: // openai, vercel-ai-gateway
		body = map[string]any{"model": model, "messages": userMsg}
		if !strings.Contains(strings.ToLower(model), "search") {
			body["tools"] = []any{map[string]any{"type": "web_search"}}
		}
	}
	if extra["Authorization"] == "" && id != "gemini" {
		extra["Authorization"] = "Bearer " + r.call.Secret
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	start := time.Now()
	data, err := r.postJSON(ctx, target, body, extra)
	if err != nil {
		if ctx.Err() != nil {
			return nil, &upstreamErr{status: http.StatusGatewayTimeout, msg: "Upstream timeout"}
		}
		return nil, err
	}
	text, cites, tokens := extractChatSearch(id, data)
	if len(cites) > limit {
		cites = cites[:limit]
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	results := []any{}
	for i, c := range cites {
		results = append(results, map[string]any{"title": c["title"], "url": c["url"], "snippet": firstNonEmpty(str(c, "snippet")), "position": i + 1,
			"score": nil, "published_at": nil, "favicon_url": nil, "content": c["content"], "metadata": map[string]any{},
			"citation": map[string]any{"provider": id, "retrieved_at": now, "rank": i + 1}, "provider_raw": nil})
	}
	ms := time.Since(start).Milliseconds()
	return jsonResult(map[string]any{"provider": id, "query": q, "results": results,
		"answer":  map[string]any{"source": id, "text": text, "model": model},
		"usage":   map[string]any{"queries_used": 1, "search_cost_usd": 0, "llm_tokens": orZero(tokens)},
		"metrics": map[string]any{"response_time_ms": ms, "upstream_latency_ms": ms, "total_results_available": nil}, "errors": []any{}})
}

func orZero(v any) any {
	if v == nil {
		return 0
	}
	return v
}

func citation(v any) map[string]any {
	switch c := v.(type) {
	case string:
		return map[string]any{"url": c, "title": ""}
	case map[string]any:
		if str(c, "url") != "" {
			return map[string]any{"url": str(c, "url"), "title": str(c, "title"), "snippet": str(c, "snippet")}
		}
	}
	return nil
}

func toolResults(msg map[string]any, keys ...string) []map[string]any {
	var out []map[string]any
	for _, call := range arr(msg["tool_calls"]) {
		args := obj(call)["function"]
		raw := obj(args)["arguments"]
		var parsed map[string]any
		switch a := raw.(type) {
		case string:
			_ = json.Unmarshal([]byte(a), &parsed)
		case map[string]any:
			parsed = a
		}
		for _, k := range keys {
			for _, it := range arr(parsed[k]) {
				im := obj(it)
				if u := firstNonEmpty(str(im, "url"), str(im, "link")); u != "" {
					out = append(out, map[string]any{"url": u, "title": str(im, "title"), "snippet": firstNonEmpty(str(im, "snippet"), str(im, "summary"))})
				}
			}
		}
	}
	return out
}

func extractChatSearch(id string, data map[string]any) (string, []map[string]any, any) {
	var cites []map[string]any
	usageTotal := obj(data["usage"])["total_tokens"]
	switch id {
	case "gemini":
		cand := obj(firstOf(arr(data["candidates"])))
		var sb strings.Builder
		for _, p := range arr(obj(cand["content"])["parts"]) {
			sb.WriteString(str(obj(p), "text"))
		}
		for _, ch := range arr(obj(cand["groundingMetadata"])["groundingChunks"]) {
			w := obj(obj(ch)["web"])
			if u := firstNonEmpty(str(w, "uri"), str(w, "url")); u != "" {
				cites = append(cites, map[string]any{"url": u, "title": str(w, "title")})
			}
		}
		return sb.String(), cites, obj(data["usageMetadata"])["totalTokenCount"]
	case "antigravity":
		// Antigravity wraps the Gemini payload in {response: {...}}
		resp := obj(data["response"])
		if resp == nil {
			resp = data
		}
		cand := obj(firstOf(arr(resp["candidates"])))
		var sb strings.Builder
		for _, p := range arr(obj(cand["content"])["parts"]) {
			sb.WriteString(str(obj(p), "text"))
		}
		grounding := obj(cand["groundingMetadata"])
		chunks := arr(grounding["groundingChunks"])
		supports := arr(grounding["groundingSupports"])
		type agSrc struct {
			title    string
			snippets []string
			contexts []string
			seenSn   map[string]bool
			seenCtx  map[string]bool
		}
		sources := map[string]*agSrc{}
		order := []string{}
		byIndex := make([]*agSrc, len(chunks))
		for i, ch := range chunks {
			w := obj(obj(ch)["web"])
			u := firstNonEmpty(str(w, "uri"), str(w, "url"))
			if u == "" {
				continue
			}
			s, ok := sources[u]
			if !ok {
				s = &agSrc{title: str(w, "title"), seenSn: map[string]bool{}, seenCtx: map[string]bool{}}
				sources[u] = s
				order = append(order, u)
			}
			byIndex[i] = s
		}
		text := sb.String()
		for _, s := range supports {
			sm := obj(s)
			seg := obj(sm["segment"])
			grounded := str(seg, "text")
			expanded := agExpandSegment(text, seg)
			if expanded == "" {
				expanded = grounded
			}
			for _, idx := range arr(sm["groundingChunkIndices"]) {
				n, ok := idx.(float64)
				if !ok {
					continue
				}
				i := int(n)
				if i < 0 || i >= len(byIndex) || byIndex[i] == nil {
					continue
				}
				src := byIndex[i]
				if grounded != "" && !src.seenSn[grounded] {
					src.seenSn[grounded] = true
					src.snippets = append(src.snippets, grounded)
				}
				if expanded != "" && !src.seenCtx[expanded] {
					src.seenCtx[expanded] = true
					src.contexts = append(src.contexts, expanded)
				}
			}
		}
		for _, u := range order {
			src := sources[u]
			snippet := strings.TrimSpace(strings.Join(src.snippets, " | "))
			if snippet == "" {
				snippet = src.title
			}
			content := strings.TrimSpace(strings.Join(src.contexts, "\n\n"))
			if content == "" {
				content = snippet
			}
			cites = append(cites, map[string]any{"url": u, "title": src.title, "snippet": snippet, "content": content})
		}
		return text, cites, obj(resp["usageMetadata"])["totalTokenCount"]
	case "xai", "perplexity-agent":
		var sb strings.Builder
		for _, item := range arr(data["output"]) {
			im := obj(item)
			for _, p := range arr(im["content"]) {
				pm := obj(p)
				sb.WriteString(str(pm, "text"))
				for _, a := range arr(pm["annotations"]) {
					am := obj(a)
					src := any(am)
					if str(am, "url") == "" {
						src = am["url_citation"]
					}
					if c := citation(src); c != nil {
						cites = append(cites, c)
					}
				}
			}
			for _, rr := range arr(im["results"]) {
				rm := obj(rr)
				if u := firstNonEmpty(str(rm, "url"), str(rm, "link")); u != "" {
					cites = append(cites, map[string]any{"url": u, "title": str(rm, "title"), "snippet": str(rm, "snippet")})
				}
			}
		}
		if len(cites) == 0 {
			for _, c := range arr(data["citations"]) {
				if n := citation(c); n != nil {
					cites = append(cites, n)
				}
			}
		}
		return sb.String(), cites, usageTotal
	}
	msg := obj(obj(firstOf(arr(data["choices"])))["message"])
	text := str(msg, "content")
	switch id {
	case "kimi":
		cites = toolResults(msg, "search_results", "results", "references")
	case "minimax":
		for _, it := range arr(data["web_search_results"]) {
			im := obj(it)
			if u := firstNonEmpty(str(im, "url"), str(im, "link")); u != "" {
				cites = append(cites, map[string]any{"url": u, "title": str(im, "title"), "snippet": firstNonEmpty(str(im, "snippet"), str(im, "summary"))})
			}
		}
		if len(cites) == 0 {
			cites = toolResults(msg, "results", "search_results")
		}
	case "perplexity":
		for _, c := range arr(data["citations"]) {
			if n := citation(c); n != nil {
				cites = append(cites, n)
			}
		}
	default:
		for _, a := range arr(msg["annotations"]) {
			if uc := obj(obj(a)["url_citation"]); uc != nil && str(uc, "url") != "" {
				cites = append(cites, map[string]any{"url": str(uc, "url"), "title": str(uc, "title")})
			}
		}
		if len(cites) == 0 {
			for _, c := range arr(data["citations"]) {
				if n := citation(c); n != nil {
					cites = append(cites, n)
				}
			}
		}
	}
	return text, cites, usageTotal
}
