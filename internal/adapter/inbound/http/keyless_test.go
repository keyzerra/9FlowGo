package http_test

import "testing"

// The dashboard saves Ollama Local with a host, and Bedrock with an AWS
// profile, without any key.
func TestCompatKeylessConnection(t *testing.T) {
	h := newHarness(t)
	for provider, psd := range map[string]map[string]any{
		"ollama-local": {"baseUrl": "http://127.0.0.1:9"},
		"bedrock":      {"profile": "sso", "region": "us-east-1"},
	} {
		c := h.mustAdmin("POST", "/api/providers", map[string]any{"provider": provider, "name": "n", "apiKey": "",
			"testStatus": "unknown", "providerSpecificData": psd}, 201)["connection"].(map[string]any)
		if c["testStatus"] != "unknown" {
			t.Errorf("%s: %v", provider, c)
		}
	}
	h.mustAdmin("POST", "/api/providers", map[string]any{"provider": "bedrock", "name": "k", "apiKey": ""}, 400)
	h.mustAdmin("POST", "/api/providers", map[string]any{"provider": "openai", "name": "k", "apiKey": ""}, 400)
}
