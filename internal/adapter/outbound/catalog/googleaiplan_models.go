package catalog

import (
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Port of 9router open-sse/providers/registry/google-ai-plan.js.

const (
	GoogleAIPlanBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	GoogleAIPlanUA      = "opencode/2.5.1"
)

func googleAIPlanProvider() catalog.Provider {
	return catalog.Provider{
		ID: "google-ai-plan", Alias: "gaip", Name: "Google AI Ultra", Format: shared.FormatGemini,
		BaseURL: GoogleAIPlanBaseURL, Auth: catalog.AuthBearer, Executor: catalog.ExecutorGoogleAIPlan,
		Headers: map[string]string{"User-Agent": GoogleAIPlanUA},
		Models: []catalog.Model{
			{ID: "gemini-4-hydrogen", Name: "Gemini 4 Hydrogen"},
			{ID: "gemini-4-neon", Name: "Gemini 4 Neon"},
			{ID: "gemini-4-carbon", Name: "Gemini 4 Carbon"},
			{ID: "gemini-3.5-flash-lite", Name: "Gemini 3.5 Flash-Lite"},
			{ID: "gemini-flash-lite-latest", Name: "Gemini Flash-Lite Latest"},
		},
	}
}
