package http

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/legacy9router"
	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// DatabaseBackup exports and restores the configuration tables.
type DatabaseBackup interface {
	Export(ctx context.Context) (map[string]any, error)
	Import(ctx context.Context, payload map[string]any) (map[string]int, error)
}

// Pxpipe is the pxpipe dashboard monitor (pxrender.Monitor).
type Pxpipe interface {
	Status() map[string]any
	Start() map[string]any
	Stop() bool
	Health() map[string]any
	Stats(recent int) map[string]any
	EventsJSON(limit int) any
}

// PasswordHeader carries the dashboard password for database backup.
const PasswordHeader = "X-9r-Password"

// locales are the dashboard languages of the original (src/i18n/config.js).
var locales = map[string]bool{"en": true, "vi": true, "zh-CN": true, "zh-TW": true, "ja": true, "pt-BR": true, "pt-PT": true,
	"ko": true, "es": true, "de": true, "fr": true, "he": true, "ar": true, "ru": true, "pl": true, "cs": true, "nl": true,
	"tr": true, "uk": true, "tl": true, "id": true, "km": true, "th": true, "hi": true, "bn": true, "ur": true, "ro": true,
	"sv": true, "it": true}

// ollamaTags is the static model list Ollama clients probe at /api/tags.
var ollamaTags = map[string]any{"models": []any{
	map[string]any{"name": "llama3.2", "modified_at": "2025-12-26T00:00:00Z", "size": 2000000000, "digest": "abc123def456",
		"details": map[string]any{"format": "gguf", "family": "llama", "parameter_size": "3B", "quantization_level": "Q4_K_M"}},
	map[string]any{"name": "qwen2.5", "modified_at": "2025-12-26T00:00:00Z", "size": 4000000000, "digest": "def456abc123",
		"details": map[string]any{"format": "gguf", "family": "qwen", "parameter_size": "7B", "quantization_level": "Q4_K_M"}},
}}

// registerSettingsPublic adds routes reachable without a session (from
// 9router src/app/api/{health,init,tags,locale,settings/require-login}).
func (s *Server) registerSettingsPublic(mux *http.ServeMux) {
	cors := func(w http.ResponseWriter) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "*")
	}
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		cors(w)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("OPTIONS /api/health", func(w http.ResponseWriter, r *http.Request) { cors(w); w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /api/init", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "Initialized")
	})
	tags := func(w http.ResponseWriter, r *http.Request) {
		cors(w)
		writeJSON(w, http.StatusOK, ollamaTags)
	}
	mux.HandleFunc("GET /api/tags", tags)
	mux.HandleFunc("OPTIONS /api/tags", func(w http.ResponseWriter, r *http.Request) { cors(w); w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST /api/locale", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Locale string `json:"locale"`
		}
		if err := decode(r, &in); err != nil || !locales[in.Locale] {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid locale"})
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "NEXT_LOCALE", Value: in.Locale, Path: "/", MaxAge: 365 * 24 * 3600,
			SameSite: http.SameSiteLaxMode, Secure: s.CookieSecure})
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "locale": in.Locale})
	})
	mux.HandleFunc("GET /api/settings/require-login", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.Settings.Get(r.Context())
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"requireLogin": true})
			return
		}
		out := map[string]any{"requireLogin": !s.loginOff(r), "tunnelDashboardAccess": st.TunnelDashboardAccess, "tunnelUrl": "", "tailscaleUrl": ""}
		if s.Tunnel != nil {
			for _, t := range s.Tunnel.Status() {
				switch t.Provider {
				case "cloudflare":
					out["tunnelUrl"] = t.URL
				case "tailscale":
					out["tailscaleUrl"] = t.URL
				}
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
}

// registerSettingsAdmin adds PATCH /api/settings, database backup, proxy
// test, combo presets and pxpipe routes.
func (s *Server) registerSettingsAdmin(mux *http.ServeMux) {
	// Dashboard basic chat (9router src/app/(dashboard)/dashboard/basic-chat):
	// OpenAI-format chat for the signed-in admin, no API key needed.
	mux.HandleFunc("POST /api/dashboard/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
		var body map[string]any
		if err != nil || json.Unmarshal(raw, &body) != nil || body == nil {
			writeGatewayError(w, shared.FormatOpenAI, &gateway.Error{Status: http.StatusBadRequest, Message: "Invalid JSON body"})
			return
		}
		cmd := gateway.ChatCommand{SourceFormat: shared.FormatOpenAI, Body: body, Endpoint: "/api/dashboard/chat/completions"}
		// The Prompt Injection page tries instructions before they are saved.
		if draft, ok := body["_injection"].(map[string]any); ok {
			id, _ := draft["id"].(string)
			prompt, _ := draft["prompt"].(string)
			cmd.Draft = &gateway.InjectionDraft{ID: id, Prompt: strings.TrimSpace(prompt)}
		}
		delete(body, "_injection")
		res, err := s.Chat.ChatAsAdmin(r.Context(), cmd)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				writeGatewayError(w, shared.FormatOpenAI, err)
			}
			return
		}
		w.Header().Set("X-Routed-Model", res.Routed)
		if res.Stream == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(res.Status)
			_, _ = w.Write(res.JSON)
			return
		}
		writeStream(w, res.Stream)
	})

	// 9router shape: auth fields and password change included (settings_compat.go).
	mux.HandleFunc("PATCH /api/settings", s.patchSettings)

	if s.Backup != nil {
		// reauth: ADMIN_TOKEN, or the dashboard password again.
		reauth := func(r *http.Request, password string) error {
			if s.AdminToken != "" {
				if got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && constantEq(got, s.AdminToken) {
					return nil
				}
			}
			if s.Auth == nil {
				return errUnauthorized
			}
			return s.Auth.Reauth(r.Context(), ClientIP(r), password)
		}
		mux.HandleFunc("GET /api/settings/database", func(w http.ResponseWriter, r *http.Request) {
			if err := reauth(r, r.Header.Get(PasswordHeader)); err != nil {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Invalid password"})
				return
			}
			snap, err := s.exportBackup(r, r.Header.Get(PasswordHeader))
			if err != nil {
				s.Logger.Error("export database", "err", err)
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to export database"})
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Disposition", `attachment; filename="9flowgo-backup-`+time.Now().UTC().Format("20060102-150405")+`.json"`)
			writeJSON(w, http.StatusOK, snap)
		})
		mux.HandleFunc("POST /api/settings/database", func(w http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<20))
			if err != nil {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "backup too large"})
				return
			}
			var payload map[string]any
			if err := json.Unmarshal(b, &payload); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
				return
			}
			pw, _ := payload["password"].(string)
			delete(payload, "password")
			if err := reauth(r, pw); err != nil {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Invalid password"})
				return
			}
			who, signedIn := s.session(r)
			var counts any
			if own, ok := ownBackup(payload); ok {
				counts, err = s.Backup.Import(r.Context(), own)
			} else if s.Restore9router != nil && legacy9router.IsExport(payload) {
				counts, err = s.Restore9router(r.Context(), payload)
			} else { // a file of an older 9FlowGo
				counts, err = s.Backup.Import(r.Context(), payload)
			}
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			// Re-apply settings so cached routing state is reset.
			if st, err := s.Settings.Get(r.Context()); err == nil {
				_, _ = s.Settings.Replace(r.Context(), st)
			}
			// The backup brought its own password: keep whoever restored it in.
			if signedIn {
				if token, err := s.Auth.Renew(r.Context(), *who); err == nil {
					s.setSession(w, r, token)
				}
			}
			s.Logger.Warn("database restored from backup", "ip", ClientIP(r))
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "restored": counts})
		})
	}

	if s.ProxyPools != nil && s.ProxyPools.Tester != nil {
		mux.HandleFunc("POST /api/settings/proxy-test", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				ProxyURL  string  `json:"proxyUrl"`
				TestURL   string  `json:"testUrl"`
				TimeoutMs float64 `json:"timeoutMs"`
			}
			if err := decode(r, &in); err != nil || strings.TrimSpace(in.ProxyURL) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "proxyUrl is required"})
				return
			}
			timeout := time.Duration(in.TimeoutMs) * time.Millisecond
			if timeout <= 0 || timeout > 30*time.Second {
				timeout = 8 * time.Second
			}
			res := s.ProxyPools.Tester.Test(r.Context(), strings.TrimSpace(in.ProxyURL), in.TestURL, timeout)
			if !res.OK {
				status := http.StatusInternalServerError
				if res.Status >= 400 {
					status = res.Status
				}
				writeJSON(w, status, map[string]any{"ok": false, "error": firstStr(res.Error, "Proxy test failed")})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": res.Status, "statusText": res.StatusText, "elapsedMs": res.LatencyMs, "url": firstStr(in.TestURL, "https://google.com/")})
		})
	}

	if s.Combos != nil {
		mux.HandleFunc("GET /api/combos/presets", func(w http.ResponseWriter, r *http.Request) {
			src := r.URL.Query().Get("source")
			items, err := s.Combos.PresetItems(r.Context(), s.Chat.Resolver(), src)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			toCreate := 0
			for _, it := range items {
				if !it.Exists {
					toCreate++
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"source": src, "items": items, "toCreate": toCreate, "toSkip": len(items) - toCreate})
		})
		mux.HandleFunc("POST /api/combos/presets", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Source string `json:"source"`
			}
			_ = decode(r, &in)
			created, skipped, err := s.Combos.ApplyPreset(r.Context(), s.Chat.Resolver(), in.Source)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"source": in.Source, "created": created, "skipped": skipped,
				"createdCount": len(created), "skippedCount": len(skipped)})
		})
	}

	if s.Pxpipe != nil {
		px := s.Pxpipe
		withSettings := func(r *http.Request, m map[string]any) map[string]any {
			if st, err := s.Settings.Get(r.Context()); err == nil {
				m["enabled"], m["minChars"], m["timeoutMs"], m["autoInstall"] = st.PxpipeEnabled, st.PxpipeMinChars, st.PxpipeTimeoutMs, false
			}
			return m
		}
		mux.HandleFunc("GET /api/pxpipe/status", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, withSettings(r, px.Status()))
		})
		mux.HandleFunc("POST /api/pxpipe/start", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, px.Start()) })
		mux.HandleFunc("POST /api/pxpipe/restart", func(w http.ResponseWriter, r *http.Request) {
			px.Stop()
			writeJSON(w, http.StatusOK, px.Start())
		})
		mux.HandleFunc("POST /api/pxpipe/stop", func(w http.ResponseWriter, r *http.Request) {
			was := px.Stop()
			st := px.Status()
			st["stopped"] = was
			writeJSON(w, http.StatusOK, st)
		})
		health := func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, px.Health()) }
		mux.HandleFunc("GET /api/pxpipe/health", health)
		mux.HandleFunc("POST /api/pxpipe/health", health)
		mux.HandleFunc("POST /api/pxpipe/install", func(w http.ResponseWriter, r *http.Request) {
			st := px.Status()
			st["health"] = px.Health()
			writeJSON(w, http.StatusOK, st)
		})
		limit := func(r *http.Request) int {
			n := atoiDefault(r.URL.Query().Get("limit"), 100)
			if n <= 0 {
				n = 100
			}
			return min(n, 500)
		}
		mux.HandleFunc("GET /api/pxpipe/stats", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, px.Stats(limit(r))) })
		mux.HandleFunc("GET /api/pxpipe/logs", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"installLog": "", "events": px.EventsJSON(limit(r))})
		})
	}
}

var errUnauthorized = errors.New("unauthorized")

func constantEq(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return def
}
