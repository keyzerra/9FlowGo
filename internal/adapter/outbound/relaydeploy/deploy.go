package relaydeploy

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Deployer implements port.RelayDeployer.
type Deployer struct {
	HTTP *http.Client
	// API base URLs (overridable in tests).
	VercelAPI, CloudflareAPI, DenoAPI, NetlifyAPI string
	// PollInterval / PollTimeout bound the wait for a deployment to go live.
	PollInterval, PollTimeout time.Duration
}

var _ port.RelayDeployer = (*Deployer)(nil)

func (d *Deployer) client() *http.Client {
	if d.HTTP != nil {
		return d.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func or(v, def string) string {
	if v != "" {
		return strings.TrimRight(v, "/")
	}
	return def
}

func (d *Deployer) poll() (time.Duration, time.Duration) {
	iv, to := d.PollInterval, d.PollTimeout
	if iv <= 0 {
		iv = 3 * time.Second
	}
	if to <= 0 {
		to = 2 * time.Minute
	}
	return iv, to
}

func (d *Deployer) Template(platform, secret string) (string, error) { return Source(platform, secret) }

func (d *Deployer) Deploy(ctx context.Context, req port.RelayDeployRequest) (string, error) {
	tok := strings.TrimSpace(req.Credentials["token"])
	if tok == "" {
		return "", errors.New("the platform API token is required")
	}
	src, err := Source(req.Platform, req.Secret)
	if err != nil {
		return "", err
	}
	switch req.Platform {
	case "vercel":
		return d.vercel(ctx, tok, req.Name, src)
	case "cloudflare":
		acct := strings.TrimSpace(req.Credentials["accountId"])
		if acct == "" || strings.ContainsAny(acct, "/?#") {
			return "", errors.New("a Cloudflare account ID is required")
		}
		return d.cloudflare(ctx, tok, acct, req.Name, src)
	case "deno":
		org := strings.TrimSpace(req.Credentials["orgDomain"])
		if org == "" {
			return "", errors.New("the Deno organization domain is required")
		}
		return d.deno(ctx, tok, org, req.Name, src)
	case "netlify":
		return d.netlify(ctx, tok, req.Name, src)
	}
	return "", fmt.Errorf("unknown relay platform %q", req.Platform)
}

// call sends a request and decodes a JSON reply into out (if non-nil).
// Error messages never include the token.
func (d *Deployer) call(ctx context.Context, method, rawURL, tok, ctype string, body io.Reader, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("User-Agent", "9flow-go-relay-deploy")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := d.client().Do(req)
	if err != nil {
		return 0, fmt.Errorf("%s %s: %w", method, hostOf(rawURL), err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return resp.StatusCode, &apiError{status: resp.StatusCode, body: data}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("%s %s: invalid JSON reply", method, hostOf(rawURL))
		}
	}
	return resp.StatusCode, nil
}

func hostOf(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.IndexAny(u, "/?"); i >= 0 {
		u = u[:i]
	}
	return u
}

// apiError is an error reply of a platform.
type apiError struct {
	status int
	body   []byte
}

func (e *apiError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.status, trunc(string(e.body))) }

// message finds the platform's own words ("" when it gave none).
func (e *apiError) message() string {
	var m struct {
		Message string `json:"message"`
		Error   any    `json:"error"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(e.body, &m)
	if len(m.Errors) > 0 && m.Errors[0].Message != "" {
		return trunc(m.Errors[0].Message)
	}
	switch x := m.Error.(type) {
	case map[string]any:
		if s, _ := x["message"].(string); s != "" {
			return trunc(s)
		}
	case string:
		if m.Message == "" {
			return trunc(x)
		}
	}
	return trunc(m.Message)
}

// refused words a failed platform call; other errors (network) stay as they are.
func refused(err error, fallback string) error {
	var ae *apiError
	if !errors.As(err, &ae) {
		return err
	}
	msg := ae.message()
	if msg == "" {
		msg = fallback
	}
	return &port.RelayDeployError{Status: ae.status, Message: msg}
}

func deployError(status int, format string, a ...any) error {
	return &port.RelayDeployError{Status: status, Message: fmt.Sprintf(format, a...)}
}

func trunc(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func jsonBody(v any) io.Reader {
	b, _ := json.Marshal(v)
	return bytes.NewReader(b)
}

// ---------------- Vercel ----------------

func (d *Deployer) vercel(ctx context.Context, tok, name, src string) (string, error) {
	api := or(d.VercelAPI, "https://api.vercel.com")
	pkg, _ := json.Marshal(map[string]string{"name": name, "version": "1.0.0"})
	cfg, _ := json.Marshal(map[string]any{"rewrites": []any{map[string]string{"source": "/(.*)", "destination": "/api/relay"}}})
	var dep struct {
		ID        string `json:"id"`
		UID       string `json:"uid"`
		ProjectID string `json:"projectId"`
	}
	if _, err := d.call(ctx, "POST", api+"/v13/deployments", tok, "application/json", jsonBody(map[string]any{
		"name": name,
		"files": []any{
			map[string]string{"file": "api/relay.js", "data": src},
			map[string]string{"file": "package.json", "data": string(pkg)},
			map[string]string{"file": "vercel.json", "data": string(cfg)},
		},
		"projectSettings": map[string]any{"framework": nil},
		"target":          "production",
	}), &dep); err != nil {
		return "", refused(err, "Failed to create Vercel deployment")
	}
	id := dep.ID
	if id == "" {
		id = dep.UID
	}
	project := dep.ProjectID
	if project == "" {
		project = name
	}
	// Vercel Authentication would put a login page in front of the relay;
	// the relay authenticates requests itself (x-relay-auth).
	_, _ = d.call(ctx, "PATCH", api+"/v9/projects/"+url.PathEscape(project), tok, "application/json",
		jsonBody(map[string]any{"ssoProtection": nil}), nil)
	iv, to := d.poll()
	deadline := time.Now().Add(to)
	for {
		var st struct {
			ReadyState string `json:"readyState"`
			URL        string `json:"url"`
		}
		if _, err := d.call(ctx, "GET", api+"/v13/deployments/"+id, tok, "", nil, &st); err != nil {
			return "", refused(err, "Failed to read the Vercel deployment")
		}
		switch st.ReadyState {
		case "READY":
			if st.URL == "" {
				return "", errors.New("vercel: deployment has no URL")
			}
			return "https://" + st.URL, nil
		case "ERROR", "CANCELED":
			return "", fmt.Errorf("Deployment failed: %s", st.ReadyState)
		}
		if time.Now().After(deadline) {
			return "", errors.New("Deployment timed out")
		}
		if err := sleep(ctx, iv); err != nil {
			return "", err
		}
	}
}

// ---------------- Cloudflare Workers ----------------

func (d *Deployer) cloudflare(ctx context.Context, tok, acct, name, src string) (string, error) {
	api := or(d.CloudflareAPI, "https://api.cloudflare.com/client/v4")
	script := api + "/accounts/" + acct + "/workers/scripts/" + url.PathEscape(name)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	meta, _ := json.Marshal(map[string]any{"main_module": "index.js", "bindings": []any{}, "compatibility_date": "2024-03-20",
		"observability": map[string]bool{"enabled": true}})
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="metadata"`)
	h.Set("Content-Type", "application/json")
	pw, _ := mw.CreatePart(h)
	pw.Write(meta)
	h = textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="index.js"; filename="index.js"`)
	h.Set("Content-Type", "application/javascript+module")
	pw, _ = mw.CreatePart(h)
	io.WriteString(pw, src)
	mw.Close()
	if _, err := d.call(ctx, "PUT", script, tok, mw.FormDataContentType(), &buf, nil); err != nil {
		return "", refused(err, "Failed to upload Worker to Cloudflare")
	}
	_, _ = d.call(ctx, "POST", script+"/subdomain", tok, "application/json", jsonBody(map[string]bool{"enabled": true}), nil)
	var sub struct {
		Result struct {
			Subdomain string `json:"subdomain"`
		} `json:"result"`
	}
	if _, err := d.call(ctx, "GET", api+"/accounts/"+acct+"/workers/subdomain", tok, "", nil, &sub); err != nil || sub.Result.Subdomain == "" {
		return "", deployError(http.StatusBadRequest, "Worker deployed but failed to retrieve workers.dev subdomain. Make sure you have setup a workers.dev subdomain in Cloudflare Dashboard.")
	}
	return "https://" + name + "." + sub.Result.Subdomain + ".workers.dev", nil
}

// ---------------- Deno Deploy ----------------

func (d *Deployer) deno(ctx context.Context, tok, org, name, src string) (string, error) {
	api := or(d.DenoAPI, "https://api.deno.com/v2")
	var app struct {
		ID string `json:"id"`
	}
	if code, err := d.call(ctx, "POST", api+"/apps", tok, "application/json", jsonBody(map[string]any{
		"slug":   name,
		"labels": map[string]string{"custom.kind": "9router-relay"},
		"config": map[string]any{"install": "deno install", "runtime": map[string]string{"type": "dynamic", "entrypoint": "main.ts"}},
	}), &app); err != nil {
		if code == http.StatusConflict {
			return "", deployError(code, "App \"%s\" already exists. Choose a different name.", name)
		}
		return "", denoRefused(err, "Failed to create app")
	}
	cleanup := func() { _, _ = d.call(context.WithoutCancel(ctx), "DELETE", api+"/apps/"+app.ID, tok, "", nil, nil) }
	var rev struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if _, err := d.call(ctx, "POST", api+"/apps/"+app.ID+"/deploy", tok, "application/json", jsonBody(map[string]any{
		"assets": map[string]any{"main.ts": map[string]string{"kind": "file", "content": src, "encoding": "utf-8"}},
	}), &rev); err != nil {
		cleanup()
		return "", denoRefused(err, "Deploy failed")
	}
	iv, to := d.poll()
	if d.PollTimeout <= 0 {
		iv, to = 2*time.Second, time.Minute
	}
	deadline := time.Now().Add(to)
	for rev.Status == "queued" || rev.Status == "building" {
		if time.Now().After(deadline) {
			cleanup()
			return "", fmt.Errorf("Deploy timed out after %d seconds", int(to.Seconds()))
		}
		if err := sleep(ctx, iv); err != nil {
			cleanup()
			return "", err
		}
		if _, err := d.call(ctx, "GET", api+"/revisions/"+rev.ID, tok, "", nil, &rev); err != nil {
			break
		}
	}
	if rev.Status != "succeeded" {
		cleanup()
		return "", fmt.Errorf("Deploy failed with status: %s", rev.Status)
	}
	orgSlug := strings.SplitN(org, ".", 2)[0]
	return "https://" + name + "." + orgSlug + ".deno.net", nil
}

// denoRefused quotes the platform's reply with its status.
func denoRefused(err error, what string) error {
	var ae *apiError
	if !errors.As(err, &ae) {
		return err
	}
	return deployError(ae.status, "%s (%d): %s", what, ae.status, trunc(string(ae.body)))
}

// ---------------- Netlify ----------------

const netlifyFunction = "relay"

func storedZip(name, content string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: time.Unix(315532800, 0).UTC()})
	io.WriteString(w, content)
	zw.Close()
	return buf.Bytes()
}

func (d *Deployer) netlify(ctx context.Context, tok, name, src string) (string, error) {
	api := or(d.NetlifyAPI, "https://api.netlify.com/api/v1")
	var site struct {
		ID     string `json:"id"`
		SiteID string `json:"site_id"`
		SSLURL string `json:"ssl_url"`
		URL    string `json:"url"`
	}
	if code, err := d.call(ctx, "POST", api+"/sites", tok, "application/json", jsonBody(map[string]string{"name": name}), &site); err != nil {
		err = refused(err, "Failed to create Netlify site")
		var re *port.RelayDeployError
		if errors.As(err, &re) {
			re.Message += "."
			if code == http.StatusUnprocessableEntity {
				re.Status = http.StatusConflict
				re.Message += " Site name \"" + name + "\" is taken — choose a different name."
			}
		}
		return "", err
	}
	siteID := site.ID
	if siteID == "" {
		siteID = site.SiteID
	}
	siteURL := site.SSLURL
	if siteURL == "" {
		siteURL = site.URL
	}
	if siteID == "" || siteURL == "" {
		return "", deployError(http.StatusBadGateway, "Netlify site created but no site URL returned")
	}
	zipped := storedZip(netlifyFunction+".js", src)
	zsum := sha256.Sum256(zipped)
	index := []byte("<!doctype html><title>relay</title><p>relay function lives at /.netlify/functions/relay</p>\n")
	isum := sha1.Sum(index)
	zhex, ihex := hex.EncodeToString(zsum[:]), hex.EncodeToString(isum[:])
	var dep struct {
		ID                string   `json:"id"`
		Required          []string `json:"required"`
		RequiredFunctions []string `json:"required_functions"`
	}
	if _, err := d.call(ctx, "POST", api+"/sites/"+siteID+"/deploys", tok, "application/json", jsonBody(map[string]any{
		"files": map[string]string{"/index.html": ihex}, "functions": map[string]string{netlifyFunction: zhex},
	}), &dep); err != nil {
		return "", refused(err, "Failed to create Netlify deploy")
	}
	if dep.ID == "" {
		return "", deployError(http.StatusBadGateway, "Netlify deploy created but no deploy ID returned")
	}
	has := func(list []string, v string) bool {
		for _, x := range list {
			if x == v {
				return true
			}
		}
		return false
	}
	if has(dep.Required, ihex) {
		if _, err := d.call(ctx, "PUT", api+"/deploys/"+dep.ID+"/files/index.html", tok, "application/octet-stream", bytes.NewReader(index), nil); err != nil {
			return "", refused(err, "Failed to upload site file to Netlify")
		}
	}
	if has(dep.RequiredFunctions, zhex) {
		if _, err := d.call(ctx, "PUT", api+"/deploys/"+dep.ID+"/functions/"+netlifyFunction+"?runtime=js", tok, "application/octet-stream", bytes.NewReader(zipped), nil); err != nil {
			return "", refused(err, "Failed to upload relay function to Netlify")
		}
	}
	iv, to := d.poll()
	deadline := time.Now().Add(to)
	for {
		var st struct {
			State        string `json:"state"`
			ErrorMessage string `json:"error_message"`
		}
		if _, err := d.call(ctx, "GET", api+"/deploys/"+dep.ID, tok, "", nil, &st); err != nil {
			return "", refused(err, "Netlify deploy failed")
		}
		if st.State == "ready" {
			return strings.TrimRight(siteURL, "/") + "/.netlify/functions/" + netlifyFunction, nil
		}
		if st.State == "error" {
			return "", errors.New(firstOr(trunc(st.ErrorMessage), "Netlify deploy failed"))
		}
		if time.Now().After(deadline) {
			return "", errors.New("Netlify deploy timed out")
		}
		if err := sleep(ctx, iv); err != nil {
			return "", err
		}
	}
}

func firstOr(s, def string) string {
	if s != "" {
		return s
	}
	return def
}
