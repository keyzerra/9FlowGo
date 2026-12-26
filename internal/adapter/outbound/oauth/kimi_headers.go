package oauth

import "github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"

// buildKimiHeaders is upstream.BuildKimiHeaders, which the chat path uses too
// (the kimiHeaders hook in executors/default.js).
func buildKimiHeaders(deviceId string) map[string]string {
	return upstream.BuildKimiHeaders(deviceId)
}
