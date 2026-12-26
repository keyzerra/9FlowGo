package http

import (
	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Port of 9router api/providers/client: the paginated, sanitized list of
// connections whose provider exposes a usage (quota) API, for the quota
// dashboard. Secrets and non-allowlisted provider settings never leave.

var clientSafeOptions = []string{
	"baseUrl", "azureEndpoint", "deployment", "apiVersion", "accountId",
	"region", "projectId", "resourceUrl", "proxyPoolId",
	"connectionProxyEnabled", "connectionProxyUrl", "connectionNoProxy",
	"githubLogin", "githubName", "githubEmail", "githubUserId",
	"username", "firstName", "lastName", "authMethod", "authKind",
	"profileArn",
}

var longToken = regexp.MustCompile(`[a-zA-Z0-9_-]{32,}`)

func maskClientName(name string) string {
	if len([]rune(name)) <= 16 || !longToken.MatchString(name) {
		return name
	}
	return name[:8] + "***"
}

func positiveInt(v string, def int) int {
	// parseInt semantics: leading digits count ("12abc" → 12).
	v = strings.TrimSpace(v)
	end := 0
	for end < len(v) && v[end] >= '0' && v[end] <= '9' {
		end++
	}
	if n, err := strconv.Atoi(v[:end]); err == nil && n > 0 {
		return n
	}
	return def
}

func sanitizeClientConn(c *connection.Connection) map[string]any {
	m := map[string]any{
		"id": c.ID, "provider": c.Provider, "authType": string(c.AuthType),
		"priority": c.Priority, "isActive": c.Active, "testStatus": string(c.Status),
		"consecutiveUseCount": c.ConsecutiveUseCount, "createdAt": c.CreatedAt, "updatedAt": c.UpdatedAt,
	}
	if c.Name != "" {
		m["name"] = maskClientName(c.Name)
	}
	if c.LastError != "" {
		m["lastError"] = c.LastError
	}
	if c.ExpiresAt != nil {
		m["expiresAt"] = c.ExpiresAt
	}
	if c.LastUsedAt != nil {
		m["lastUsedAt"] = c.LastUsedAt
	}
	if c.LastErrorStatus != 0 {
		m["errorCode"] = c.LastErrorStatus
	}
	signIn := psdBlob(c) // what a sign-in stored: authMethod, profileArn, ...
	for _, k := range []string{"email", "displayName", "defaultModel"} {
		if v := c.Options[k]; v != "" {
			m[k] = v
		} else if v, _ := signIn[k].(string); v != "" {
			m[k] = v
		}
	}
	psd := map[string]any{}
	for _, k := range clientSafeOptions {
		if v, ok := signIn[k]; ok {
			psd[k] = v
		}
		if v, ok := c.Options[k]; ok {
			psd[k] = v
		}
	}
	if len(psd) > 0 {
		m["providerSpecificData"] = psd
	}
	return m
}

func (s *Server) registerProvidersClient(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/providers/client", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		provider := q.Get("provider")
		if provider == "" {
			provider = "all"
		}
		status := q.Get("accountStatus")
		if status == "" {
			status = "all"
		}
		sortBy := q.Get("sort")
		if sortBy == "" {
			sortBy = "priority"
		}
		page := positiveInt(q.Get("page"), 1)
		pageSize := min(positiveInt(q.Get("pageSize"), 20), 500)

		all, err := s.Connections.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch providers"})
			return
		}
		var eligible []*connection.Connection
		seen := map[string]bool{}
		var options []string
		for _, c := range all {
			if !gateway.OnQuotaPage(c) {
				continue
			}
			eligible = append(eligible, c)
			if !seen[c.Provider] {
				seen[c.Provider] = true
				options = append(options, c.Provider)
			}
		}
		slices.Sort(options)
		var byProvider, filtered []*connection.Connection
		for _, c := range eligible {
			if provider == "all" || c.Provider == provider {
				byProvider = append(byProvider, c)
			}
		}
		for _, c := range byProvider {
			if (status == "active" && !c.Active) || (status == "inactive" && c.Active) {
				continue
			}
			filtered = append(filtered, c)
		}
		if sortBy == "provider" {
			// The original orders by registry position, which is the
			// provider id order.
			slices.SortStableFunc(filtered, func(a, b *connection.Connection) int { return strings.Compare(a.Provider, b.Provider) })
		} else {
			slices.SortStableFunc(filtered, func(a, b *connection.Connection) int {
				if a.Priority != b.Priority {
					return a.Priority - b.Priority
				}
				return strings.Compare(a.Provider, b.Provider)
			})
		}
		total := len(filtered)
		totalPages := max(1, int(math.Ceil(float64(total)/float64(pageSize))))
		cur := min(page, totalPages)
		off := (cur - 1) * pageSize
		out := []map[string]any{}
		for _, c := range filtered[min(off, total):min(off+pageSize, total)] {
			out = append(out, sanitizeClientConn(c))
		}
		if options == nil {
			options = []string{}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{
			"connections":     out,
			"providerOptions": options,
			"pagination":      map[string]any{"page": cur, "pageSize": pageSize, "total": total, "totalPages": totalPages},
			"totals":          map[string]any{"eligibleConnections": len(eligible), "providerFilteredConnections": len(byProvider)},
		})
	})
}
