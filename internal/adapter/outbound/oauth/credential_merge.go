package oauth

import (
	"time"
)

// CredentialExpiry reads the connection's expiry if set.
func credExpiryMs(c time.Time) time.Duration { return c.Sub(time.Time{}) }

// shouldRefreshCredentials mirrors the JS shouldRefreshCredentials: refresh when
// the token expires within the provider's lead time, or (for providers declaring
// maxRefreshAgeMs e.g. codex) when it has gone stale.
func shouldRefreshCredentials(provider string, creds CredentialOps, now time.Time) bool {
	if creds.HasExpiresAt && !creds.ExpiresAt.IsZero() {
		if creds.ExpiresAt.Sub(now) < getRefreshLeadMs(provider) {
			return true
		}
	}
	if c, ok := builtinOAuthByID[provider]; ok && c.maxRefreshAgeMs > 0 && creds.RefreshToken != "" {
		if !creds.HasLastRefreshAt {
			return true // never refreshed → stale
		}
		if now.Sub(creds.LastRefreshAt) >= time.Duration(c.maxRefreshAgeMs)*time.Millisecond {
			return true
		}
	}
	return false
}

// mergeRefreshedCredentials mirrors the JS mergeRefreshedCredentials: fold a
// fresh result into the existing credentials, stamping lastRefreshAt for
// staleness tracking. Returns the merged ops (or the result itself when it is
// an unrecoverable error).
func mergeRefreshedCredentials(provider string, current, refreshed CredentialOps, now time.Time) CredentialOps {
	if refreshed.AccessToken != "" {
		current.AccessToken = refreshed.AccessToken
	}
	if refreshed.APIKey != "" {
		current.APIKey = refreshed.APIKey
	}
	if refreshed.Token != "" {
		current.Token = refreshed.Token
	}
	if refreshed.RefreshToken != "" {
		current.RefreshToken = refreshed.RefreshToken
	}
	if refreshed.IDToken != "" {
		current.IDToken = refreshed.IDToken
	}
	if refreshed.ExpiresIn != 0 {
		current.ExpiresIn = refreshed.ExpiresIn
		current.ExpiresAt = now.Add(time.Duration(refreshed.ExpiresIn) * time.Second)
		current.HasExpiresAt = true
	} else if refreshed.HasExpiresAt {
		current.ExpiresAt = refreshed.ExpiresAt
		current.HasExpiresAt = true
	}
	if refreshed.ProjectID != "" {
		current.ProjectID = refreshed.ProjectID
	}
	if refreshed.ProviderSpecificData != nil {
		current.ProviderSpecificData = mergePSD(current.ProviderSpecificData, refreshed.ProviderSpecificData)
	}
	if refreshed.CopilotToken != "" {
		current.CopilotToken = refreshed.CopilotToken
	}
	if refreshed.CopilotTokenExpiresAt != "" {
		current.CopilotTokenExpiresAt = refreshed.CopilotTokenExpiresAt
	}
	// trackRefreshAt providers always stamp lastRefreshAt when anything rotated.
	c, ok := builtinOAuthByID[provider]
	if (ok && c.trackRefreshAt) || refreshed.AccessToken != "" || refreshed.APIKey != "" || refreshed.Token != "" || refreshed.RefreshToken != "" || refreshed.CopilotToken != "" {
		if refreshed.HasLastRefreshAt {
			current.LastRefreshAt = refreshed.LastRefreshAt
			current.HasLastRefreshAt = true
		} else {
			current.LastRefreshAt = now
			current.HasLastRefreshAt = true
		}
	}
	return current
}

func mergePSD(existing, next map[string]any) map[string]any {
	if len(next) == 0 {
		return existing
	}
	out := make(map[string]any, len(existing)+len(next))
	for k, v := range existing {
		out[k] = v
	}
	for k, v := range next {
		out[k] = v
	}
	return out
}
