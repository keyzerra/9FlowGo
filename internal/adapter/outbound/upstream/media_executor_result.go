package upstream

import (
	"fmt"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Executor-driven media envelope helpers, from imageProviders/*.js
// (executeViaExecutor) and videoCore.js (executeExecutorDrivenVideo).

// executorImageResult wraps executor media items ([{url}|{b64,mime}]) in the
// OpenAI images shape {created, data:[{url}|{b64_json,mime_type}]}.
func executorImageResult(media []map[string]any) (*port.UpstreamResponse, error) {
	data := make([]any, 0, len(media))
	for _, m := range media {
		if u, ok := m["url"].(string); ok && u != "" {
			data = append(data, map[string]any{"url": u})
			continue
		}
		item := map[string]any{"b64_json": m["b64"]}
		if mime, ok := m["mime"].(string); ok && mime != "" {
			item["mime_type"] = mime
		}
		data = append(data, item)
	}
	return jsonResult(map[string]any{"created": nowSec(), "data": data})
}

// executorVideoResult wraps a completed video as the video.generation object
// with a base64 data URL.
func executorVideoResult(provider, model, b64, mime string) (*port.UpstreamResponse, error) {
	if mime == "" {
		mime = "video/mp4"
	}
	url := "data:" + mime + ";base64," + b64
	return jsonResult(map[string]any{
		"id":      fmt.Sprintf("video-%s-%d", provider, time.Now().UnixMilli()),
		"object":  "video.generation",
		"created": nowSec(),
		"model":   firstNonEmpty(model, provider),
		"status":  "completed",
		"video":   map[string]any{"url": url},
	})
}
