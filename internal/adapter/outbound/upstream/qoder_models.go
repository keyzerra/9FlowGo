package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	builtin "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/services/qoderModels.js: the per-account model
// catalog and the exchange of personal access tokens (pt-…) for job tokens.

type qoderJob struct {
	token, userID string
	expires       time.Time
}

type qoderCatalog struct {
	expires time.Time
	models  []map[string]any // entries in upstream order
}

func (c *qoderCatalog) config(key string) map[string]any {
	if c == nil {
		return nil
	}
	for i := len(c.models) - 1; i >= 0; i-- {
		if c.models[i]["key"] == key {
			return shallowCopy(c.models[i])
		}
	}
	return nil
}

type qoderFlight struct {
	done    chan struct{}
	catalog *qoderCatalog
}

var qoderState = struct {
	sync.Mutex
	jobs     map[string]qoderJob
	catalogs map[string]*qoderCatalog
	inflight map[string]*qoderFlight
}{jobs: map[string]qoderJob{}, catalogs: map[string]*qoderCatalog{}, inflight: map[string]*qoderFlight{}}

// qoderCredentials turns the connection into signing credentials, exchanging
// a personal access token first.
func (e *HTTPExecutor) qoderCredentials(ctx context.Context, call port.UpstreamCall) (qoderCreds, error) {
	c := qoderCreds{site: qoderSites[call.Provider.ID], userID: psdString(call, "userId"), deviceID: psdString(call, "machineId"),
		name: call.Options["displayName"], email: call.Options["email"]}
	raw := firstNonEmpty(call.APIKey, call.Secret)
	if !strings.HasPrefix(raw, "pt-") {
		if call.Bearer { // an API-key connection holds no access token
			c.token = call.Secret
		}
		return c, nil
	}
	job, err := e.qoderJob(ctx, call, c.site, raw)
	if err != nil {
		return c, err
	}
	c.token, c.userID = job.token, firstNonEmpty(job.userID, c.userID)
	return c, nil
}

func (e *HTTPExecutor) qoderJob(ctx context.Context, call port.UpstreamCall, site qoderSite, pat string) (qoderJob, error) {
	key := call.Provider.ID + ":" + pat
	qoderState.Lock()
	job, ok := qoderState.jobs[key]
	qoderState.Unlock()
	if ok && job.expires.Sub(e.now()) > 5*time.Minute {
		return job, nil
	}
	do := func(method, u string, body []byte, headers map[string]string) (map[string]any, int, string, error) {
		req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
		if err != nil {
			return nil, 0, "", err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "qodercli/1.0.0")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := e.send(ctx, call, req)
		if err != nil {
			return nil, 0, "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		var v map[string]any
		_ = json.Unmarshal(b, &v)
		return v, resp.StatusCode, string(b), nil
	}
	v, status, text, err := do(http.MethodPost, site.openAPI+"/api/v1/jobToken/exchange", marshalRaw(map[string]any{"personal_token": pat}),
		map[string]string{"Content-Type": "application/json", "Cosy-Version": qoderVersion, "Cosy-ClientType": qoderClientType})
	if err != nil {
		return job, err
	}
	if status/100 != 2 {
		return job, fmt.Errorf("qoder PAT exchange failed: %d %s", status, strings.ReplaceAll(text[:min(len(text), 200)], pat, "[redacted]"))
	}
	job = qoderJob{token: jsString(v["token"]), expires: e.now().Add(24 * time.Hour)}
	if job.token == "" {
		return job, fmt.Errorf("qoder PAT exchange returned no job token")
	}
	if at := jsString(v["expires_at"]); at != "" {
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			job.expires = t
		}
	} else if ms, _ := v["expires_in"].(float64); ms > 0 {
		job.expires = e.now().Add(time.Duration(ms) * time.Millisecond)
	}
	if u, status, _, err := do(http.MethodGet, site.openAPI+"/api/v1/userinfo", nil, map[string]string{"Authorization": "Bearer " + job.token}); err == nil && status/100 == 2 {
		job.userID = jsString(firstAny(u["id"], u["userId"], u["user_id"]))
	}
	qoderState.Lock()
	qoderState.jobs[key] = job
	qoderState.Unlock()
	return job, nil
}

// qoderCatalogOf returns the account's catalog, cached for an hour; nil when it
// cannot be read. Concurrent misses share one request.
func (e *HTTPExecutor) qoderCatalogOf(ctx context.Context, call port.UpstreamCall, creds qoderCreds, refresh bool) *qoderCatalog {
	if creds.token == "" || creds.userID == "" {
		return nil
	}
	key := call.Provider.ID + ":" + creds.userID
	qoderState.Lock()
	if !refresh {
		if c := qoderState.catalogs[key]; c != nil && c.expires.After(e.now()) {
			qoderState.Unlock()
			return c
		}
		if f := qoderState.inflight[key]; f != nil {
			qoderState.Unlock()
			select {
			case <-f.done:
				return f.catalog
			case <-ctx.Done():
				return nil
			}
		}
	}
	f := &qoderFlight{done: make(chan struct{})}
	qoderState.inflight[key] = f
	qoderState.Unlock()

	// Others may be waiting: one client leaving must not cancel the fetch.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	f.catalog = e.fetchQoderCatalog(fctx, call, creds)

	qoderState.Lock()
	if f.catalog != nil {
		qoderState.catalogs[key] = f.catalog
	}
	if qoderState.inflight[key] == f {
		delete(qoderState.inflight, key)
	}
	qoderState.Unlock()
	close(f.done)
	return f.catalog
}

func (e *HTTPExecutor) fetchQoderCatalog(ctx context.Context, call port.UpstreamCall, creds qoderCreds) *qoderCatalog {
	u := creds.base() + "/algo/api/v2/model/list"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil || qoderSign(req.Header, nil, nil, u, creds, e.now()) != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var body struct {
		Chat []any `json:"chat"`
	}
	if resp.StatusCode/100 != 2 || json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&body) != nil || body.Chat == nil {
		return nil
	}
	c := &qoderCatalog{expires: e.now().Add(time.Hour)}
	for _, raw := range body.Chat {
		// enable:false only hides a model from the IDE picker: it still works.
		if m := asMapAny(raw); jsString(m["key"]) != "" {
			c.models = append(c.models, m)
		}
	}
	return c
}

// qoderListModels lists every model the account can route: the static ones
// its catalog omits first, then the catalog.
func (e *HTTPExecutor) qoderListModels(ctx context.Context, call port.UpstreamCall) (*port.UpstreamResponse, error) {
	creds, err := e.qoderCredentials(ctx, call)
	if err != nil {
		return errorResponse(http.StatusUnauthorized, err.Error()), nil
	}
	c := e.qoderCatalogOf(ctx, call, creds, true)
	if c == nil || len(c.models) == 0 {
		return errorResponse(http.StatusBadGateway, "Failed to fetch Qoder models."), nil
	}
	var out []any
	for _, m := range builtin.QoderStaticModels {
		if c.config(m.ID) == nil {
			out = append(out, map[string]any{"id": m.ID, "name": m.Name})
		}
	}
	seen := map[string]bool{}
	for _, m := range c.models {
		id := jsString(m["key"])
		if seen[id] {
			continue
		}
		seen[id] = true
		size := 131072.0
		if n, _ := qoderNum(m["max_input_tokens"]); n != 0 {
			size = n
		}
		out = append(out, map[string]any{"id": id, "name": jsString(firstAny(m["display_name"], id)), "contextLength": size})
	}
	return jsonResult(map[string]any{"data": out})
}
