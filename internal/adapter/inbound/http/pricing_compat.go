package http

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// /api/pricing in the shape of 9router src/app/api/pricing/route.js:
// {provider: {model: {input, output, cached, reasoning, cache_creation}}}, the
// operator's prices over the built-in ones (Server.DefaultPrices).

type priceTable = map[string]map[string]map[string]any

func uiPrice(p usage.Pricing) map[string]any {
	return map[string]any{"input": p.Input, "output": p.Output, "cached": p.CacheRead,
		"reasoning": p.Reasoning, "cache_creation": p.CacheWrite}
}

// userPrices groups the operator's prices by dashboard provider id.
func (s *Server) userPrices(ctx context.Context) (priceTable, error) {
	list, err := s.Usage.ListPricing(ctx)
	if err != nil {
		return nil, err
	}
	ids, err := s.providerIDs(ctx)
	if err != nil {
		return nil, err
	}
	out := priceTable{}
	for key, p := range list {
		prov, model, _ := strings.Cut(key, "/")
		prov = ids.uiProvider(prov)
		if out[prov] == nil {
			out[prov] = map[string]map[string]any{}
		}
		out[prov][model] = uiPrice(p)
	}
	return out, nil
}

func (s *Server) writePricing(w http.ResponseWriter, r *http.Request) {
	user, err := s.userPrices(r.Context())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	out := priceTable{}
	if s.DefaultPrices != nil {
		raw, _ := json.Marshal(s.DefaultPrices())
		_ = json.Unmarshal(raw, &out)
	}
	for prov, models := range user {
		if out[prov] == nil {
			out[prov] = map[string]map[string]any{}
		}
		for m, p := range models {
			if out[prov][m] == nil {
				out[prov][m] = map[string]any{}
			}
			for k, v := range p {
				out[prov][m][k] = v
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) registerPricingCompat(mux *http.ServeMux) {
	bad := func(w http.ResponseWriter, msg string) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg})
	}
	mux.HandleFunc("GET /api/pricing", s.writePricing)
	mux.HandleFunc("PATCH /api/pricing", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if err := decode(r, &body); err != nil || body == nil {
			bad(w, "Invalid pricing data format")
			return
		}
		ids, err := s.providerIDs(r.Context())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		type row struct {
			provider, model string
			price           usage.Pricing
		}
		var rows []row
		for prov, raw := range body {
			var models map[string]json.RawMessage
			if json.Unmarshal(raw, &models) != nil || models == nil {
				bad(w, "Invalid pricing for provider: "+prov)
				return
			}
			goID, err := ids.goProvider(prov)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			for model, raw := range models {
				var fields map[string]any
				if json.Unmarshal(raw, &fields) != nil || fields == nil {
					bad(w, "Invalid pricing for model: "+prov+"/"+model)
					return
				}
				var p usage.Pricing
				dst := map[string]*float64{"input": &p.Input, "output": &p.Output, "cached": &p.CacheRead,
					"reasoning": &p.Reasoning, "cache_creation": &p.CacheWrite}
				for k, v := range fields {
					if k == "long_context" { // a tier GET shows; it cannot be edited
						continue
					}
					if dst[k] == nil {
						bad(w, "Invalid pricing field: "+k+" for "+prov+"/"+model)
						return
					}
					n, ok := v.(float64)
					if !ok || n < 0 {
						bad(w, "Invalid pricing value for "+k+" in "+prov+"/"+model+": must be non-negative number")
						return
					}
					*dst[k] = n
				}
				rows = append(rows, row{goID, model, p})
			}
		}
		// Nothing is stored unless the whole body is valid.
		for _, x := range rows {
			if err := s.Usage.SetPricing(r.Context(), x.provider, x.model, x.price); err != nil {
				writeDomainError(w, err)
				return
			}
		}
		user, err := s.userPrices(r.Context())
		respondValue(w, http.StatusOK, user, err, func(v priceTable) priceTable { return v })
	})
	mux.HandleFunc("DELETE /api/pricing", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		prov, model := q.Get("provider"), q.Get("model")
		if prov == "" {
			model = "" // a model alone resets everything, as the original does
		}
		ids, err := s.providerIDs(r.Context())
		if err == nil && prov != "" {
			prov, err = ids.goProvider(prov)
		}
		if err == nil {
			err = s.Usage.ResetPricing(r.Context(), prov, model)
		}
		if err != nil {
			writeDomainError(w, err)
			return
		}
		s.writePricing(w, r)
	})
}
