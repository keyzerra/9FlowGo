package http

import (
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

func TestLegacyOptions(t *testing.T) {
	azure := catalog.Provider{ID: "azure", Options: []string{"endpoint", "deployment"}}
	o, notes := LegacyOptions(azure, map[string]any{"providerSpecificData": map[string]any{"azureEndpoint": "https://x", "deployment": "d",
		"connectionProxyEnabled": true, "connectionProxyUrl": "http://p", "proxyPoolId": "pool-1"}})
	if o["endpoint"] != "https://x" || o["deployment"] != "d" || o["proxyPoolId"] != "pool-1" || len(notes) != 0 ||
		!strings.Contains(o[connection.OAuthPSDOptionsKey], `"connectionProxyUrl":"http://p"`) {
		t.Fatalf("azure: %v %v", o, notes)
	}
	o, notes = LegacyOptions(catalog.Provider{ID: "antigravity"}, map[string]any{"projectId": "proj-1", "accessToken": "secret"})
	if blob := o[connection.OAuthPSDOptionsKey]; !strings.Contains(blob, `"projectId":"proj-1"`) || strings.Contains(blob, "secret") || len(notes) != 0 {
		t.Fatalf("antigravity: %v %v", o, notes)
	}
	if o, notes = LegacyOptions(catalog.Provider{ID: "openai"}, map[string]any{"apiKey": "k"}); len(o) != 0 || len(notes) != 0 {
		t.Fatalf("plain key: %v %v", o, notes)
	}
}
