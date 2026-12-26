package gateway

import "strings"

// stripContextMarker removes the "[1m]" suffix Claude Code appends to the
// model name when the 1M-context beta is on (9router utils/modelMarkers.js).
// The marker is a client annotation that never matches a combo, alias or
// provider/model; the capability itself travels in the anthropic-beta header,
// which is forwarded untouched.
func stripContextMarker(model string) string {
	const marker = "[1m]"
	if len(model) >= len(marker) && strings.EqualFold(model[len(model)-len(marker):], marker) {
		return strings.TrimSpace(model[:len(model)-len(marker)])
	}
	return model
}
