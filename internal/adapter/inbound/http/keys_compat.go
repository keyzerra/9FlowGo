package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// API keys in the shape of 9router src/app/api/keys (route.js, [id]/route.js),
// for the original dashboard (web-ui/).
//
// Like 9router, every response carries the full key: the dashboard copies it
// from the list.

// apiKeyNameMax is 9router API_KEY_NAME_MAX_LENGTH (shared/constants/apiKeys.js).
const apiKeyNameMax = 100

const apiKeyNoteMax = 500

func (s *Server) compatKey(ctx context.Context, k *access.APIKey) map[string]any {
	allow := k.Allow
	if allow == nil || !k.Restricted {
		allow = []string{}
	}
	return map[string]any{
		"id": k.ID, "key": k.Key, "name": k.Name, "note": nullStr(k.Note), "machineId": k.MachineID,
		"isActive": k.Active, "createdAt": k.CreatedAt,
		"access":    map[string]any{"restricted": k.Restricted, "allow": allow},
		"limit":     k.Limit,
		"dashboard": k.Dashboard, // 9FlowGo only: may sign in to the portal
		"expiresAt": k.ExpiresAt, "limitStatus": s.keyLimitStatus(ctx, k),
	}
}

// keyLimitStatus mirrors 9router keyLimitStatus: nil when the key has neither
// a limit nor an expiry.
func (s *Server) keyLimitStatus(ctx context.Context, k *access.APIKey) any {
	if k.ExpiresAt == nil && k.Limit == nil {
		return nil
	}
	now := time.Now()
	out := map[string]any{"expired": k.ExpiresAt != nil && !k.ExpiresAt.After(now), "expiresAt": k.ExpiresAt, "limit": k.Limit}
	if k.Limit == nil {
		return out
	}
	start, end := k.Limit.Period(now)
	var used float64
	if s.Usage != nil {
		if cost, tokens, err := s.Usage.Repo.KeyTotals(ctx, k.ID, start); err == nil {
			used = k.Limit.Used(cost, tokens)
		}
	}
	out["used"], out["ratio"], out["blocked"], out["resetsAt"] = used, used/k.Limit.Value, used >= k.Limit.Value, nil
	if !end.IsZero() {
		out["resetsAt"] = end.UTC()
	}
	return out
}

// keyBody is the 9router create/update body.
type keyBody struct {
	Name     optionalJSON `json:"name"`
	Note     optionalJSON `json:"note"`
	IsActive *bool        `json:"isActive"`
	Access   optionalJSON `json:"access"`
	// Limit: absent = unchanged, null = none.
	Limit optionalJSON `json:"limit"`
	// ExpiresAt: absent = unchanged, null or "" = none.
	ExpiresAt optionalJSON `json:"expiresAt"`
	// 9FlowGo's own shape (API clients): access as
	// top-level fields.
	Restricted *bool     `json:"restricted"`
	Allow      *[]string `json:"allow"`
	Dashboard  *bool     `json:"dashboard"`
}

// optionalJSON tells an absent field from an explicit null.
type optionalJSON struct {
	Set bool
	Raw json.RawMessage
}

func (o *optionalJSON) UnmarshalJSON(b []byte) error {
	o.Set, o.Raw = true, append(json.RawMessage(nil), b...)
	return nil
}

type keyAccess struct {
	Restricted bool     `json:"restricted"`
	Allow      []string `json:"allow"`
}

func (o optionalJSON) null() bool { return !o.Set || string(o.Raw) == "null" }

func (o optionalJSON) text() (s string, ok bool) {
	return s, o.Set && !o.null() && json.Unmarshal(o.Raw, &s) == nil
}

const (
	keyAccessMaxEntries  = 200
	keyAccessMaxEntryLen = 256
)

// parseAccess rejects rather than repairs (9router validateKeyAccessInput).
func parseAccess(raw json.RawMessage) (*keyAccess, error) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil, badRequest("access must be an object { restricted, allow }")
	}
	var extra []string
	for k := range m {
		if k != "restricted" && k != "allow" {
			extra = append(extra, k)
		}
	}
	if len(extra) > 0 {
		slices.Sort(extra)
		return nil, badRequest("access: unexpected field(s) " + strings.Join(extra, ", "))
	}
	var restricted *bool
	if json.Unmarshal(m["restricted"], &restricted) != nil || restricted == nil {
		return nil, badRequest("access.restricted must be a boolean")
	}
	list := []*string{}
	if a, ok := m["allow"]; ok && (json.Unmarshal(a, &list) != nil || list == nil || slices.Contains(list, nil)) {
		return nil, badRequest("access.allow must be an array of strings")
	}
	if len(list) > keyAccessMaxEntries {
		return nil, badRequest("access.allow has more than 200 entries")
	}
	allow := make([]string, len(list))
	for i, e := range list {
		if allow[i] = *e; utf16Len(strings.TrimSpace(*e)) > keyAccessMaxEntryLen {
			return nil, badRequest("access.allow entries must be at most 256 characters")
		}
	}
	out := &keyAccess{Restricted: *restricted, Allow: []string{}}
	if *restricted {
		out.Allow = cleanAllow(allow)
	}
	return out, nil
}

// cleanAllow trims, drops empty entries and repeats (the first spelling wins).
func cleanAllow(in []string) []string {
	seen, out := map[string]bool{}, []string{}
	for _, e := range in {
		if e = strings.TrimSpace(e); e != "" && !seen[strings.ToLower(e)] {
			seen[strings.ToLower(e)] = true
			out = append(out, e)
		}
	}
	return out
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

func badRequest(msg string) error { return errors.Join(shared.ErrInvalid, errors.New(msg)) }

func (b keyBody) validate() (name *string, acc *keyAccess, setExpiry bool, expiresAt *time.Time, err error) {
	if b.Name.Set {
		n, ok := b.Name.text()
		if n = strings.TrimSpace(n); !ok || n == "" {
			return nil, nil, false, nil, badRequest("Name is required")
		}
		if utf16Len(n) > apiKeyNameMax {
			return nil, nil, false, nil, badRequest("Name must be 100 characters or fewer")
		}
		name = &n
	}
	if b.Note.Set {
		n, ok := b.Note.text()
		if !ok && !b.Note.null() {
			return nil, nil, false, nil, badRequest("Note must be a string")
		}
		if utf16Len(strings.TrimSpace(n)) > apiKeyNoteMax {
			return nil, nil, false, nil, badRequest("Note must be 500 characters or fewer")
		}
	}
	if b.Access.Set {
		if acc, err = parseAccess(b.Access.Raw); err != nil {
			return nil, nil, false, nil, err
		}
	} else if b.Restricted != nil || b.Allow != nil {
		acc = &keyAccess{Restricted: b.Restricted != nil && *b.Restricted}
		if b.Allow != nil {
			acc.Allow = cleanAllow(*b.Allow)
		}
	}
	if b.ExpiresAt.Set {
		setExpiry = true
		var v any
		_ = json.Unmarshal(b.ExpiresAt.Raw, &v)
		switch t := v.(type) {
		case nil:
		case string:
			if t != "" {
				ts, err := time.Parse(time.RFC3339, t)
				if err != nil {
					ts, err = time.Parse("2006-01-02", t)
				}
				if err != nil {
					return nil, nil, false, nil, badRequest("expiresAt must be a valid date")
				}
				expiresAt = &ts
			}
		default:
			return nil, nil, false, nil, badRequest("expiresAt must be a valid date")
		}
	}
	return name, acc, setExpiry, expiresAt, nil
}

// limit parses the usage limit of a create/update body.
func (b keyBody) limit() (*access.Limit, error) {
	raw := strings.TrimSpace(string(b.Limit.Raw))
	if !b.Limit.Set || raw == "null" {
		return nil, nil
	}
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return nil, badRequest("limit must be an object or null")
	}
	var l access.Limit
	l.Type, _ = m["type"].(string)
	l.Reset, _ = m["reset"].(string)
	switch v := m["value"].(type) {
	case float64:
		l.Value = v
	case string: // a form field
		l.Value, _ = strconv.ParseFloat(strings.TrimSpace(v), 64)
	}
	if err := l.Validate(); err != nil {
		return nil, err
	}
	return &l, nil
}

func (b keyBody) note() *string {
	if !b.Note.Set {
		return nil
	}
	n, _ := b.Note.text()
	n = strings.TrimSpace(n)
	return &n
}

func (s *Server) registerKeysCompat(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/keys", func(w http.ResponseWriter, r *http.Request) {
		ks, err := s.Keys.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch keys"})
			return
		}
		out := make([]map[string]any, 0, len(ks))
		for _, k := range ks {
			out = append(out, s.compatKey(r.Context(), k))
		}
		writeJSON(w, http.StatusOK, map[string]any{"keys": out})
	})

	mux.HandleFunc("POST /api/keys", func(w http.ResponseWriter, r *http.Request) {
		var b keyBody
		if err := decode(r, &b); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
			return
		}
		if !b.Name.Set {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Name is required"})
			return
		}
		name, acc, _, expiresAt, err := b.validate()
		if err != nil {
			writeDomainError(w, err)
			return
		}
		limit, err := b.limit()
		if err != nil {
			writeDomainError(w, err)
			return
		}
		in := management.KeyInput{Name: *name, ExpiresAt: expiresAt, Limit: limit}
		if n := b.note(); n != nil {
			in.Note = *n
		}
		in.Dashboard = b.Dashboard != nil && *b.Dashboard
		if acc != nil {
			in.Restricted, in.Allow = acc.Restricted, acc.Allow
		}
		k, err := s.Keys.Create(r.Context(), in)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"key": k.Key, "name": k.Name, "id": k.ID, "machineId": k.MachineID})
	})

	mux.HandleFunc("GET /api/keys/{id}", func(w http.ResponseWriter, r *http.Request) {
		k, err := s.Keys.Repo.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Key not found"})
			return
		}
		out := s.compatKey(r.Context(), k)
		delete(out, "limitStatus") // only the list carries it
		writeJSON(w, http.StatusOK, map[string]any{"key": out})
	})

	mux.HandleFunc("PUT /api/keys/{id}", func(w http.ResponseWriter, r *http.Request) {
		var b keyBody
		if err := decode(r, &b); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
			return
		}
		name, acc, setExpiry, expiresAt, err := b.validate()
		if err != nil {
			writeDomainError(w, err)
			return
		}
		limit, err := b.limit()
		if err != nil {
			writeDomainError(w, err)
			return
		}
		up := management.KeyUpdate{Name: name, Active: b.IsActive, SetExpiry: setExpiry, ExpiresAt: expiresAt,
			Note: b.note(), SetLimit: b.Limit.Set, Limit: limit, Dashboard: b.Dashboard}
		if acc != nil {
			up.Restricted, up.Allow = &acc.Restricted, &acc.Allow
		}
		k, err := s.Keys.Update(r.Context(), r.PathValue("id"), up)
		if err != nil {
			if errors.Is(err, shared.ErrNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "Key not found"})
				return
			}
			writeDomainError(w, err)
			return
		}
		out := s.compatKey(r.Context(), k)
		delete(out, "limitStatus")
		writeJSON(w, http.StatusOK, map[string]any{"key": out})
	})

	mux.HandleFunc("DELETE /api/keys/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Keys.Delete(r.Context(), r.PathValue("id")); err != nil {
			if errors.Is(err, shared.ErrNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "Key not found"})
				return
			}
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"message": "Key deleted successfully"})
	})
}
