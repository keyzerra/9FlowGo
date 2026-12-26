// veoaifree.com free media generator — WordPress AJAX API, no auth needed.
// Mirrors 9router/open-sse/executors/veoaifree-web.js (rate limited ~6 req/hr/IP).
package upstream

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

func regexpMustCompile(p string) *regexp.Regexp { return regexp.MustCompile(p) }

const (
	veoBaseURL            = "https://veoaifree.com"
	veoAjaxURL            = veoBaseURL + "/wp-admin/admin-ajax.php"
	veoUserAgent          = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36"
	veoPollIntervalMs     = 20000
	veoMaxPolls           = 30 // ~10 minutes
	veoFetchTimeoutMs     = 30 * 1000
	veoArtifactMaxBytes   = 100 * 1024 * 1024
	veoArtifactMaxRedir   = 3
	veoReadyMaxAttempts   = 12
	veoReadyRetryInterval = 5 * 1000
)

var veoRetryableStatuses = map[int]bool{202: true, 404: true, 409: true, 425: true}

// veoSession carries the tiny server-issued cookie jar across the multi-step
// WordPress AJAX session (the nonce is bound to the session cookies).
type veoSession struct {
	client *http.Client
	cookie map[string]string
}

func newVeoSession(c *http.Client) *veoSession {
	return &veoSession{client: c, cookie: map[string]string{}}
}

func (s *veoSession) cookieHeader() string {
	if len(s.cookie) == 0 {
		return ""
	}
	parts := make([]string, 0, len(s.cookie))
	for k, v := range s.cookie {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}

func (s *veoSession) mergeSetCookie(h http.Header) {
	for _, c := range h["Set-Cookie"] {
		pair := strings.SplitN(c, ";", 2)[0]
		i := strings.IndexByte(pair, '=')
		if i <= 0 {
			continue
		}
		name, val := strings.TrimSpace(pair[:i]), strings.TrimSpace(pair[i+1:])
		if val != "" {
			s.cookie[name] = val
		}
	}
}

func (s *veoSession) request(ctx context.Context, method, raw string, headers map[string]string, body io.Reader, timeout time.Duration) (*http.Response, error) {
	if err := checkUpstreamURL(raw); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, raw, body)
	if err != nil {
		return nil, configErr("veoaifree bad URL: %v", err)
	}
	req.Header.Set("User-Agent", veoUserAgent)
	req.Header.Set("Referer", veoBaseURL+"/")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if c := s.cookieHeader(); c != "" && req.Header.Get("Cookie") == "" {
		req.Header.Set("Cookie", c)
	}
	if timeout > 0 {
		// Bound the request. If the caller passed a context, derive from it so
		// cancellation propagates; otherwise a bare deadline is fine.
		cctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		req = req.WithContext(cctx)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	s.mergeSetCookie(resp.Header)
	return resp, nil
}

func (s *veoSession) fetchNonce(ctx context.Context) (string, error) {
	resp, err := s.request(ctx, http.MethodGet, veoBaseURL, nil, nil, veoFetchTimeoutMs*time.Millisecond)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	m := veoNonceRe.FindSubmatch(b)
	if m == nil {
		return "", fmt.Errorf("failed to extract CSRF nonce from veoaifree.com (site layout changed or rate limited)")
	}
	return string(m[1]), nil
}

var veoNonceRe = regexpMustCompile(`nonce":"([a-f0-9]+)"`)

func (s *veoSession) postAjax(ctx context.Context, nonce string, params map[string]string) (string, error) {
	form := url.Values{}
	form.Set("action", "veo_video_generator")
	form.Set("nonce", nonce)
	for k, v := range params {
		form.Set(k, v)
	}
	resp, err := s.request(ctx, http.MethodPost, veoAjaxURL,
		map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": veoBaseURL},
		strings.NewReader(form.Encode()), veoFetchTimeoutMs*time.Millisecond)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func mapVeoAspectRatio(size, prefix string) string {
	v := strings.ToLower(strings.TrimSpace(size))
	if strings.Contains(v, "9:16") || strings.Contains(v, "portrait") {
		return prefix + "_PORTRAIT"
	}
	if strings.Contains(v, "1:1") || strings.Contains(v, "square") {
		return prefix + "_SQUARE"
	}
	return prefix + "_LANDSCAPE"
}

func isPrivateIP(ip net.IP) bool {
	if ip4 := ip.To4(); ip4 != nil {
		o1, o2 := ip4[0], ip4[1]
		return o1 == 0 || o1 == 10 || o1 == 127 || o1 >= 224 ||
			(o1 == 172 && o2 >= 16 && o2 <= 31) ||
			(o1 == 192 && o2 == 168) ||
			(o1 == 169 && o2 == 254)
	}
	// IPv6 loopback ::1, unique-local fc00::/7, link-local fe80::/10.
	if ip.Equal(net.IPv6loopback) {
		return true
	}
	lo := ip[0]
	return lo == 0xfc || lo == 0xfd || lo == 0xfe
}

// assertVeoPublicHost rejects artifact hosts that resolve to private addresses.
func assertVeoPublicHost(hostname string) error {
	bare := strings.TrimPrefix(strings.TrimSuffix(hostname, "]"), "[")
	if ip := net.ParseIP(bare); ip != nil {
		if isPrivateIP(ip) {
			return fmt.Errorf("artifact host is a blocked address")
		}
		return nil
	}
	addrs, err := net.LookupHost(bare)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("artifact host could not be resolved")
	}
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip != nil && isPrivateIP(ip) {
			return fmt.Errorf("artifact host resolves to a blocked address")
		}
	}
	return nil
}

// retryableVeoErr marks an artifact-not-ready reply so the caller retries.
type retryableVeoErr struct{ msg string }

func (e *retryableVeoErr) Error() string { return e.msg }

// downloadVeoArtifact follows redirects (SSRF-guarded), accepting only mp4 /
// octet-stream bodies under the size limit.
func (s *veoSession) downloadVeoArtifact(ctx context.Context, artifactURL string) ([]byte, error) {
	current := artifactURL
	for redirect := 0; redirect <= veoArtifactMaxRedir; redirect++ {
		u, err := url.Parse(current)
		if err != nil || u.Scheme != "https" {
			return nil, fmt.Errorf("artifact URL must use HTTPS")
		}
		if err := assertVeoPublicHost(u.Hostname()); err != nil {
			return nil, err
		}
		resp, err := s.request(ctx, http.MethodGet, current, nil, nil, veoFetchTimeoutMs*time.Millisecond)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			resp.Body.Close()
			if loc == "" {
				return nil, fmt.Errorf("artifact redirect is missing a destination")
			}
			ru, err := url.Parse(loc)
			if err != nil {
				return nil, err
			}
			current = u.ResolveReference(ru).String()
			continue
		}
		if veoRetryableStatuses[resp.StatusCode] {
			resp.Body.Close()
			return nil, &retryableVeoErr{msg: "artifact not available yet"}
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("artifact download failed (HTTP %d)", resp.StatusCode)
		}
		ct := strings.ToLower(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]))
		body, err := io.ReadAll(io.LimitReader(resp.Body, veoArtifactMaxBytes+1))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if ct != "video/mp4" && ct != "application/octet-stream" {
			return nil, fmt.Errorf("artifact returned unsupported content type (%s)", ct)
		}
		if len(body) > veoArtifactMaxBytes {
			return nil, fmt.Errorf("artifact exceeds 100MB limit")
		}
		if len(body) < 12 || string(body[4:8]) != "ftyp" {
			return nil, fmt.Errorf("artifact is not a valid MP4 file")
		}
		return body, nil
	}
	return nil, fmt.Errorf("artifact exceeded the redirect limit")
}

func (s *veoSession) downloadVeoArtifactWithRetry(ctx context.Context, artifactURL string) ([]byte, error) {
	var last error
	for attempt := 0; attempt < veoReadyMaxAttempts; attempt++ {
		b, err := s.downloadVeoArtifact(ctx, artifactURL)
		if err == nil {
			return b, nil
		}
		if _, ok := err.(*retryableVeoErr); !ok {
			return nil, err
		}
		last = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(veoReadyRetryInterval * time.Millisecond):
		}
	}
	if last != nil {
		return nil, last
	}
	return nil, fmt.Errorf("artifact did not become available in time")
}

// veoaifreeImage returns [{url} | {b64,mime:image/png}] artifacts.
func (r *mediaReq) veoaifreeImage(ctx context.Context) (*port.UpstreamResponse, error) {
	prompt := str(r.body, "prompt")
	if strings.TrimSpace(prompt) == "" {
		return nil, badRequest("prompt is required")
	}
	s := newVeoSession(r.client)
	nonce, err := s.fetchNonce(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.postAjax(ctx, nonce, map[string]string{
		"promptIMG": prompt, "totalVariationsIMG": "1",
		"aspectRatioIMG": mapVeoAspectRatio(str(r.body, "size"), "IMAGE_ASPECT_RATIO"),
		"actionType":     "banan-image-generator",
	})
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(res)
	if trimmed == "" || trimmed == "0" || strings.Contains(strings.ToLower(trimmed), "error") {
		return nil, badRequest("veoaifree image generation failed: %s", truncateStr150(trimmed))
	}
	var media []map[string]any
	for _, part := range strings.Split(trimmed, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
			media = append(media, map[string]any{"url": p})
		} else {
			media = append(media, map[string]any{"b64": p, "mime": "image/png"})
		}
	}
	return executorImageResult(media)
}

// veoaifreeVideo submits then polls the final-video-results endpoint.
func (r *mediaReq) veoaifreeVideo(ctx context.Context) (*port.UpstreamResponse, error) {
	prompt := str(r.body, "prompt")
	if strings.TrimSpace(prompt) == "" {
		return nil, badRequest("prompt is required")
	}
	s := newVeoSession(r.client)
	nonce, err := s.fetchNonce(ctx)
	if err != nil {
		return nil, err
	}
	gen, err := s.postAjax(ctx, nonce, map[string]string{
		"prompt": prompt, "totalVariations": "1",
		"aspectRatio": mapVeoAspectRatio(str(r.body, "size"), "VIDEO_ASPECT_RATIO"),
		"actionType":  "full-video-generate",
	})
	if err != nil {
		return nil, err
	}
	sceneData := strings.TrimSpace(gen)
	if sceneData == "" || sceneData == "0" || strings.Contains(strings.ToLower(sceneData), "error") {
		return nil, badRequest("veoaifree video submit failed: %s", truncateStr150(sceneData))
	}
	for poll := 0; poll < veoMaxPolls; poll++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(veoPollIntervalMs * time.Millisecond):
		}
		res, err := s.postAjax(ctx, nonce, map[string]string{"sceneData": sceneData, "actionType": "final-video-results"})
		if err != nil {
			continue
		}
		trimmed := strings.TrimSpace(res)
		if trimmed == "" || trimmed == "0" || strings.Contains(strings.ToLower(trimmed), "error") {
			continue
		}
		var url string
		for _, part := range strings.FieldsFunc(trimmed, func(r rune) bool { return r == ',' || r == '\n' }) {
			p := strings.TrimSpace(part)
			if strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
				url = p
				break
			}
		}
		if url == "" {
			continue
		}
		buf, err := s.downloadVeoArtifactWithRetry(ctx, url)
		if err != nil {
			return nil, err
		}
		return executorVideoResult("veoaifree-web", str(r.body, "model"), base64.StdEncoding.EncodeToString(buf), "video/mp4")
	}
	return nil, badRequest("veoaifree video generation timed out after 10 minutes")
}

func truncateStr150(s string) string {
	if len(s) > 150 {
		return s[:150]
	}
	return s
}
