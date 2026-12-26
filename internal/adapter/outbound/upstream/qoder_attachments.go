package upstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/shared/qoder/attachments.js: images are uploaded
// to Qoder's file API and referenced by URL, documents become a short note.
//
// SECURITY: images the client inlined are stored on Qoder's object storage
// under the account that serves the request.

const (
	qoderMaxImage    = 10 << 20  // upload cap
	qoderInlineMax   = 512 << 10 // stays inline when the upload fails
	qoderPayloadMax  = 6 << 20
	qoderDocsNote    = "Qoder reads documents via its file API, not inlined bytes"
	qoderInlinedNote = "inlined data URI stripped from Qoder context"
	qoderBudgetNote  = "payload over Qoder size budget"
)

var (
	qoderDataURI     = regexp.MustCompile(`^data:([^;]+);base64,([\s\S]+)$`)
	qoderDataURIs    = regexp.MustCompile(`data:[^;]+;base64,[A-Za-z0-9+/=\s]+`)
	qoderFilenameExt = []struct{ in, ext string }{{"png", "png"}, {"jpeg", "jpg"}, {"jpg", "jpg"}, {"gif", "gif"}, {"webp", "webp"}, {"bmp", "bmp"}, {"pdf", "pdf"}}
)

type qoderUploader struct {
	upload func(ctx context.Context, data []byte, mime string) (string, error)
	cache  map[[32]byte]string
}

func qoderSquash(b64 string) string { return strings.Join(strings.Fields(b64), "") }

func qoderSize(b64 string) int { return len(qoderSquash(b64)) * 3 / 4 }

func qoderStub(name, mime string, size int, reason string) string {
	s := "[file omitted: " + firstNonEmpty(name, mime, "attachment")
	if size > 0 {
		s += fmt.Sprintf(", %d bytes", size)
	}
	return s + " — " + reason + "]"
}

func qoderTextBlock(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func qoderImageBlock(u string) map[string]any {
	return map[string]any{"type": "image_url", "image_url": map[string]any{"url": u}}
}

func qoderImageURL(block map[string]any) string {
	if s, ok := block["image_url"].(string); ok {
		return s
	}
	s, _ := asMapAny(block["image_url"])["url"].(string)
	return s
}

func isImageMime(m string) bool { return strings.HasPrefix(strings.ToLower(m), "image/") }

// image uploads b64. It returns the URL, or keep when the bytes may stay inline.
func (q *qoderUploader) image(ctx context.Context, b64, mime string) (u string, keep bool) {
	size := qoderSize(b64)
	if size == 0 || size > qoderMaxImage {
		return "", false
	}
	data, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(strings.NewReplacer("-", "+", "_", "/").Replace(qoderSquash(b64)), "="))
	if err == nil {
		sum := sha256.Sum256(data)
		if u := q.cache[sum]; u != "" {
			return u, false
		}
		if u, err := q.upload(ctx, data, mime); err == nil && u != "" {
			q.cache[sum] = u
			return u, false
		}
	}
	return "", size <= qoderInlineMax
}

func (q *qoderUploader) imageBlock(ctx context.Context, b64, mime, inline string) map[string]any {
	u, keep := q.image(ctx, b64, mime)
	switch {
	case u != "":
		return qoderImageBlock(u)
	case keep:
		return qoderImageBlock(inline)
	}
	return qoderTextBlock(qoderStub("image", mime, qoderSize(b64), "upload failed; not inlined"))
}

// text replaces large data URIs pasted into text.
func (q *qoderUploader) text(s string) string {
	if len(s) <= 8192 || !strings.Contains(s, "data:") {
		return s
	}
	return qoderDataURIs.ReplaceAllStringFunc(s, func(m string) string {
		mime, size := "", len(m)
		if p := qoderDataURI.FindStringSubmatch(strings.TrimSpace(m)); p != nil {
			mime, size = p[1], qoderSize(p[2])
		}
		if size <= qoderInlineMax {
			return m
		}
		return qoderStub("", mime, size, qoderInlinedNote)
	})
}

// block rewrites one content block; nil drops it.
func (q *qoderUploader) block(ctx context.Context, raw any) any {
	b := asMapAny(raw)
	if b == nil {
		return raw
	}
	source := asMapAny(b["source"])
	data, _ := source["data"].(string)
	mediaType, _ := source["media_type"].(string)
	inlined := source["type"] == "base64" && data != ""
	switch b["type"] {
	case "image_url":
		u := qoderImageURL(b)
		if u == "" {
			return nil
		}
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			return qoderImageBlock(u)
		}
		p := qoderDataURI.FindStringSubmatch(u)
		if p == nil {
			return qoderTextBlock(qoderStub("attachment", "", 0, "unreadable data URI"))
		}
		if !isImageMime(p[1]) {
			return qoderTextBlock(qoderStub("file", p[1], qoderSize(p[2]), "non-image bytes are not inlined into Qoder context"))
		}
		return q.imageBlock(ctx, p[2], p[1], u)
	case "image":
		if u, ok := source["url"].(string); ok && source["type"] == "url" {
			return qoderImageBlock(u)
		}
		if inlined {
			mime := firstNonEmpty(mediaType, "image/png")
			return q.imageBlock(ctx, data, mime, "data:"+mime+";base64,"+data)
		}
	case "file":
		file := asMapAny(b["file"])
		if file == nil {
			break
		}
		fileData, _ := file["file_data"].(string)
		format, _ := file["format"].(string)
		mime, b64 := firstNonEmpty(format, "application/octet-stream"), fileData
		if p := qoderDataURI.FindStringSubmatch(fileData); p != nil {
			mime, b64 = p[1], p[2]
		} else if strings.HasPrefix(fileData, "data:") {
			b64 = ""
		}
		if b64 != "" && isImageMime(mime) {
			if u, _ := q.image(ctx, b64, mime); u != "" {
				return qoderImageBlock(u)
			}
		}
		name := jsString(firstAny(file["filename"], file["name"], "file"))
		return qoderTextBlock(qoderStub(name, mime, qoderSize(b64), qoderDocsNote))
	case "document":
		if inlined {
			mime := firstNonEmpty(mediaType, "application/pdf")
			if isImageMime(mime) {
				if u, _ := q.image(ctx, data, mime); u != "" {
					return qoderImageBlock(u)
				}
			}
			return qoderTextBlock(qoderStub(jsString(firstAny(b["title"], "document")), mime, qoderSize(data), qoderDocsNote))
		}
	}
	if s, ok := b["text"].(string); ok {
		b["text"] = q.text(s)
	}
	return b
}

// rewrite replaces the attachments of messages in place.
func (q *qoderUploader) rewrite(ctx context.Context, messages []any) {
	for _, raw := range messages {
		m := asMapAny(raw)
		if m == nil {
			continue
		}
		if images, ok := m["images"].([]any); ok { // Ollama style
			blocks, isList := m["content"].([]any)
			if !isList {
				s, _ := m["content"].(string)
				blocks = []any{qoderTextBlock(s)}
			}
			for _, u := range images {
				blocks = append(blocks, qoderImageBlock(jsString(u)))
			}
			m["content"] = blocks
			delete(m, "images")
		}
		switch c := m["content"].(type) {
		case string:
			m["content"] = q.text(c)
		case []any:
			out := make([]any, 0, len(c))
			for _, b := range c {
				if b = q.block(ctx, b); b != nil {
					out = append(out, b)
				}
			}
			if m["content"] = out; len(out) == 0 {
				m["content"] = ""
			}
		}
	}
	if len(marshalRaw(messages)) <= qoderPayloadMax {
		return
	}
	strip := func(s string) string {
		return qoderDataURIs.ReplaceAllStringFunc(s, func(m string) string { return qoderStub("", "", len(m), qoderBudgetNote) })
	}
	for _, raw := range messages {
		m := asMapAny(raw)
		switch c := m["content"].(type) {
		case string:
			m["content"] = strip(c)
		case []any:
			for i, b := range c {
				b := asMapAny(b)
				if b["type"] == "image_url" && strings.HasPrefix(qoderImageURL(b), "data:") {
					c[i] = qoderTextBlock(qoderStub("image", "", 0, qoderBudgetNote))
				} else if s, ok := b["text"].(string); ok {
					b["text"] = strip(s)
				}
			}
		}
	}
}

// qoderUploadedURL finds the object URL in an upload response.
func qoderUploadedURL(v map[string]any) string {
	result := asMapAny(v["result"])
	if result == nil {
		result = v
	}
	for _, list := range []any{result["imageUrls"], result["image_urls"], v["imageUrls"], v["image_urls"]} {
		if l, ok := list.([]any); ok && len(l) > 0 {
			if s, _ := l[0].(string); s != "" {
				return s
			}
		}
	}
	for _, k := range []string{"imageUrl", "image_url", "url", "ossUrl", "oss_url", "originalUrl", "originUrl", "link", "image"} {
		if s, _ := notNil(result[k], v[k]).(string); s != "" {
			return s
		}
	}
	if s, ok := v["body"].(string); ok {
		var inner map[string]any
		if json.Unmarshal([]byte(s), &inner) == nil && inner != nil {
			return qoderUploadedURL(inner)
		}
	}
	return ""
}

// qoderUpload PUTs one image as multipart form data.
func (e *HTTPExecutor) qoderUpload(ctx context.Context, call port.UpstreamCall, creds qoderCreds, data []byte, mime string) (string, error) {
	ext := "bin"
	for _, x := range qoderFilenameExt {
		if strings.Contains(strings.ToLower(mime), x.in) {
			ext = x.ext
			break
		}
	}
	mime = firstNonEmpty(strings.NewReplacer("\r", "", "\n", "").Replace(mime), "application/octet-stream")
	boundary := "----9routerQoder" + strings.ReplaceAll(copilotRequestID(), "-", "")
	body := []byte("--" + boundary + "\r\nContent-Disposition: form-data; name=\"file\"; filename=\"image." + ext + "\"\r\nContent-Type: " + mime + "\r\n\r\n")
	body = append(append(body, data...), "\r\n--"+boundary+"--\r\n"...)
	u := creds.base() + "/algo/api/v2/image/upload?request_id=" + copilotRequestID()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	// The upload signature covers the decimal length instead of the bytes.
	if err := qoderSign(req.Header, body, []byte(strconv.Itoa(len(body))), u, creds, e.now()); err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
	req.Header.Set("AI-CLIENT-TIMESTAMP", strconv.FormatInt(e.now().Unix(), 10))
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	if s := qoderUploadedURL(v); s != "" {
		return s, nil
	}
	return "", fmt.Errorf("upload response missing url")
}
