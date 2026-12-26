package http

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
)

// The dashboard and the Azure executor name the endpoint differently.
func TestAzureOptionsFromDashboard(t *testing.T) {
	p := catalog.Provider{ID: "azure", Options: []string{"endpoint", "apiVersion", "deployment", "deploymentMode", "organization"}}
	got, err := connectionOptions(p, nil, map[string]any{"azureEndpoint": "https://r.openai.azure.com", "deployment": "dep"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got["endpoint"] != "https://r.openai.azure.com" || got["deployment"] != "dep" {
		t.Fatalf("%v", got)
	}
}
