package catalog

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// transports.json is generated from 9router open-sse/providers/registry/*.js
// (transports[] and per-model supportedFormats/targetFormat).
//
//go:embed transports.json
var transportsJSON []byte

type transportSpec struct {
	Transports []struct {
		Format    string            `json:"format"`
		BaseURL   string            `json:"baseUrl"`
		URLSuffix string            `json:"urlSuffix"`
		Auth      string            `json:"auth"`
		Headers   map[string]string `json:"headers"`
	} `json:"transports"`
	Models map[string]struct {
		SupportedFormats []string `json:"supportedFormats"`
		TargetFormat     string   `json:"targetFormat"`
	} `json:"models"`
}

// applyTransports attaches the multi-endpoint transports to the providers.
func applyTransports(ps []catalog.Provider) error {
	var specs map[string]transportSpec
	if err := json.Unmarshal(transportsJSON, &specs); err != nil {
		return fmt.Errorf("transports.json: %w", err)
	}
	for i := range ps {
		spec, ok := specs[ps[i].ID]
		if !ok || ps[i].Custom {
			continue
		}
		for _, t := range spec.Transports {
			ps[i].Transports = append(ps[i].Transports, catalog.Transport{
				Format: shared.Format(t.Format), BaseURL: t.BaseURL, URLSuffix: t.URLSuffix,
				Auth: catalog.AuthScheme(t.Auth), Headers: t.Headers,
			})
		}
		if len(spec.Models) == 0 {
			continue
		}
		ms := append([]catalog.Model(nil), ps[i].Models...)
		for j := range ms {
			mf, ok := spec.Models[ms[j].ID]
			if !ok {
				continue
			}
			for _, f := range mf.SupportedFormats {
				ms[j].SupportedFormats = append(ms[j].SupportedFormats, shared.Format(f))
			}
			ms[j].TargetFormat = shared.Format(mf.TargetFormat)
		}
		ps[i].Models = ms
	}
	return nil
}
