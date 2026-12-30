package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"regexp"

	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Combos and model aliases in the shape of 9router src/app/api/combos and
// src/app/api/models/alias, for the original dashboard (web-ui/).
//
// 9router keeps a combo's strategy in settings.comboStrategies[name]; 9FlowGo
// keeps it on the combo. GET/PATCH /api/settings translate (settings_compat.go).

// 9router VALID_NAME_REGEX (api/combos/route.js).
var validComboName = regexp.MustCompile(`^[a-zA-Z0-9_.\-]+$`)

func compatCombo(c *combo.Combo) map[string]any {
	var kind any
	if c.Kind != "" {
		kind = c.Kind
	}
	models := c.Models
	if models == nil {
		models = []string{}
	}
	// strategy/config are 9FlowGo fields (API clients set them);
	// the original UI reads settings.comboStrategies instead.
	return map[string]any{"id": c.ID, "name": c.Name, "kind": kind, "models": models,
		"strategy": string(c.Strategy), "config": c.Config, "createdAt": c.CreatedAt, "updatedAt": c.UpdatedAt}
}

// comboStrategy is one settings.comboStrategies entry.
type comboStrategy struct {
	FallbackStrategy string `json:"fallbackStrategy,omitempty"`
	combo.Config
	FusionTuning *fusionTuning `json:"fusionTuning,omitempty"`
}

type fusionTuning struct {
	MinPanel           int `json:"minPanel,omitempty"`
	StragglerGraceMs   int `json:"stragglerGraceMs,omitempty"`
	PanelHardTimeoutMs int `json:"panelHardTimeoutMs,omitempty"`
}

func comboStrategies(cs []*combo.Combo) map[string]comboStrategy {
	out := map[string]comboStrategy{}
	for _, c := range cs {
		if c.Strategy == "" {
			continue
		}
		st := comboStrategy{FallbackStrategy: string(c.Strategy), Config: c.Config}
		if t := (fusionTuning{c.Config.MinPanel, c.Config.StragglerGraceMs, c.Config.PanelHardTimeoutMs}); t != (fusionTuning{}) {
			st.FusionTuning = &t
			st.MinPanel, st.StragglerGraceMs, st.PanelHardTimeoutMs = 0, 0, 0
		}
		out[c.Name] = st
	}
	return out
}

func comboInput(c *combo.Combo) management.ComboInput {
	kind := c.Kind
	return management.ComboInput{Name: c.Name, Models: c.Models, Strategy: c.Strategy, Config: c.Config, Kind: &kind}
}

// applyComboStrategies stores a 9router settings.comboStrategies map on the
// combos: a combo without an entry goes back to the global strategy.
func (s *Server) applyComboStrategies(r *http.Request, raw json.RawMessage) error {
	var m map[string]comboStrategy
	if err := json.Unmarshal(raw, &m); err != nil {
		return badRequest("comboStrategies must be an object")
	}
	cs, err := s.Combos.List(r.Context())
	if err != nil {
		return err
	}
	for _, c := range cs {
		st := m[c.Name]
		in := comboInput(c)
		in.Strategy = routing.ComboStrategy(st.FallbackStrategy)
		in.Config = st.Config
		if t := st.FusionTuning; t != nil {
			in.Config.MinPanel, in.Config.StragglerGraceMs, in.Config.PanelHardTimeoutMs = t.MinPanel, t.StragglerGraceMs, t.PanelHardTimeoutMs
		}
		if in.Strategy == c.Strategy && reflect.DeepEqual(in.Config, c.Config) {
			continue
		}
		if _, err := s.Combos.Update(r.Context(), c.ID, in); err != nil {
			return errors.Join(err, errors.New("combo "+c.Name))
		}
	}
	return nil
}

func (s *Server) registerCombosCompat(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/combos", func(w http.ResponseWriter, r *http.Request) {
		cs, err := s.Combos.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch combos"})
			return
		}
		out := make([]map[string]any, 0, len(cs))
		for _, c := range cs {
			out = append(out, compatCombo(c))
		}
		writeJSON(w, http.StatusOK, map[string]any{"combos": out})
	})

	mux.HandleFunc("POST /api/combos", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name   string   `json:"name"`
			Models []string `json:"models"`
			Kind   *string  `json:"kind"`
			// 9FlowGo: strategy and config may also be set on the combo.
			Strategy string       `json:"strategy"`
			Config   combo.Config `json:"config"`
		}
		if err := decode(r, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
			return
		}
		if in.Name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Name is required"})
			return
		}
		if !validComboName.MatchString(in.Name) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Name can only contain letters, numbers, -, _ and ."})
			return
		}
		if in.Models == nil {
			in.Models = []string{}
		}
		c, err := s.Combos.Create(r.Context(), management.ComboInput{Name: in.Name, Models: in.Models, Kind: in.Kind,
			Strategy: routing.ComboStrategy(in.Strategy), Config: in.Config})
		if err != nil {
			if errors.Is(err, shared.ErrConflict) {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Combo name already exists"})
				return
			}
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, compatCombo(c))
	})

	// 9FlowGo only: how fast the models of "fastest" combos answer.
	mux.HandleFunc("GET /api/combos/speeds", func(w http.ResponseWriter, r *http.Request) {
		cs, err := s.Combos.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch combos"})
			return
		}
		out := map[string][]gateway.MemberSpeed{}
		for _, c := range cs {
			if c.Strategy == routing.ComboFastest {
				out[c.Name] = s.Chat.ComboSpeeds(r.Context(), c)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"speeds": out})
	})

	mux.HandleFunc("GET /api/combos/{id}", func(w http.ResponseWriter, r *http.Request) {
		c, err := s.Combos.Repo.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Combo not found"})
			return
		}
		writeJSON(w, http.StatusOK, compatCombo(c))
	})

	// PUT merges like 9router updateCombo: omitted fields keep their value.
	mux.HandleFunc("PUT /api/combos/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		c, err := s.Combos.Repo.Get(r.Context(), id)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Combo not found"})
			return
		}
		var body struct {
			Name     *string       `json:"name"`
			Models   *[]string     `json:"models"`
			Kind     *string       `json:"kind"`
			Strategy *string       `json:"strategy"`
			Config   *combo.Config `json:"config"`
		}
		if err := decode(r, &body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
			return
		}
		in := comboInput(c)
		if body.Name != nil && *body.Name != "" {
			if !validComboName.MatchString(*body.Name) {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Name can only contain letters, numbers, -, _ and ."})
				return
			}
			in.Name = *body.Name
		}
		if body.Models != nil {
			in.Models = *body.Models
		}
		if body.Kind != nil {
			in.Kind = body.Kind
		}
		if body.Strategy != nil {
			in.Strategy = routing.ComboStrategy(*body.Strategy)
		}
		if body.Config != nil {
			in.Config = *body.Config
		}
		c, err = s.Combos.Update(r.Context(), id, in)
		if err != nil {
			if errors.Is(err, shared.ErrConflict) {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Combo name already exists"})
				return
			}
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, compatCombo(c))
	})

	mux.HandleFunc("DELETE /api/combos/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Combos.Delete(r.Context(), r.PathValue("id")); err != nil {
			if errors.Is(err, shared.ErrNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "Combo not found"})
				return
			}
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})

	// Model aliases. PUT/DELETE /api/models/alias/{alias} also exist (management_handler.go).
	mux.HandleFunc("GET /api/models/alias", func(w http.ResponseWriter, r *http.Request) {
		a, err := s.Aliases.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch aliases"})
			return
		}
		if a == nil {
			a = map[string]string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"aliases": a})
	})
	mux.HandleFunc("PUT /api/models/alias", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model string `json:"model"`
			Alias string `json:"alias"`
		}
		if err := decode(r, &in); err != nil || in.Model == "" || in.Alias == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Model and alias required"})
			return
		}
		if err := s.Aliases.Set(r.Context(), in.Alias, in.Model); err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "model": in.Model, "alias": in.Alias})
	})
	mux.HandleFunc("DELETE /api/models/alias", func(w http.ResponseWriter, r *http.Request) {
		alias := r.URL.Query().Get("alias")
		if alias == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Alias required"})
			return
		}
		if err := s.Aliases.Delete(r.Context(), alias); err != nil && !errors.Is(err, shared.ErrNotFound) {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
}
