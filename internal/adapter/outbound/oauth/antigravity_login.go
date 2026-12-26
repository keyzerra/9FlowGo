package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Port of 9router src/lib/oauth/providers/antigravity.js. The pending-login
// checks (state, redirect URI, PKCE verifier) are done by oauthflow.

const (
	antigravityUserAgent   = "antigravity/hub/2.33.0 darwin/arm64"
	antigravityAicodeScope = "https://www.googleapis.com/auth/aicode"
	antigravityPolls       = 5
	antigravityTimeout     = 15 * time.Second
	antigravityMaxLifetime = 24 * 60 * 60
)

// antigravityPollEvery is a variable for tests.
var antigravityPollEvery = 2 * time.Second

var (
	agEmail     = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	agSubject   = regexp.MustCompile(`^\d{1,128}$`)
	agProjectID = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	agTierID    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	agOpPart    = regexp.MustCompile(`^[\w.:~-]+$`)

	agLocalProjects = []string{"default-cli-project", "outside-of-project", "agy-sobi-project"}
	agTierDenials   = []string{"DASHER_USER", "INELIGIBLE_ACCOUNT", "NON_USER_ACCOUNT", "RESTRICTED_AGE", "RESTRICTED_NETWORK",
		"UNKNOWN_LOCATION", "UNSUPPORTED_CLIENT", "UNSUPPORTED_LOCATION", "VALIDATION_REQUIRED"}

	errAgProject     = errors.New("Antigravity did not confirm a valid Google Cloud project. Check your account in Antigravity and sign in again.")
	errAgEligibility = errors.New("Google did not confirm Antigravity access for this account, plan or region.")
)

// googleRequest never follows redirects and never repeats Google's reply in
// an error, so tokens and account details stay out of the dashboard and logs.
func (c *Client) googleRequest(ctx context.Context, method, endpoint, action string, body io.Reader, headers map[string]string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, antigravityTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := *c.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Antigravity %s failed: Google could not be reached", action)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("Antigravity %s failed (HTTP %d).", action, resp.StatusCode)
	}
	var out map[string]any
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out) != nil || out == nil {
		return nil, fmt.Errorf("Invalid Google response during Antigravity %s.", action)
	}
	if out["error"] != nil {
		return nil, fmt.Errorf("Google could not complete Antigravity %s.", action)
	}
	return out, nil
}

func (c *Client) antigravityExchange(ctx context.Context, b builtinOAuth, code, redirectURI, verifier string) (port.OAuthLogin, error) {
	var l port.OAuthLogin
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {b.clientId}, "client_secret": {b.clientSecret},
		"code": {code}, "code_verifier": {verifier}, "redirect_uri": {redirectURI}}
	tok, err := c.googleRequest(ctx, http.MethodPost, b.tokenUrl, "token exchange", strings.NewReader(form.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"})
	if err != nil {
		return l, err
	}
	access, _ := tok["access_token"].(string)
	refresh, _ := tok["refresh_token"].(string)
	expires, _ := tok["expires_in"].(float64)
	if strings.TrimSpace(access) == "" || strings.TrimSpace(refresh) == "" ||
		expires != float64(int(expires)) || expires < 1 || expires > antigravityMaxLifetime {
		return l, errors.New("Google did not return valid offline access. Sign in again and approve access.")
	}
	headers := map[string]string{"Authorization": "Bearer " + access, "x-request-source": "local"}
	user, err := c.googleRequest(ctx, http.MethodGet, b.userInfoUrl+"?alt=json", "identity check", nil, headers)
	if err != nil {
		return l, err
	}
	email, _ := user["email"].(string)
	email = strings.TrimSpace(email)
	subject, _ := user["id"].(string)
	if user["verified_email"] != true || !agEmail.MatchString(email) || !agSubject.MatchString(subject) {
		return l, errors.New("Antigravity requires a verified Google account and email address.")
	}
	headers["Content-Type"] = "application/json"
	headers["User-Agent"] = antigravityUserAgent
	project, err := c.antigravityProject(ctx, b, headers)
	if err != nil {
		return l, err
	}
	scope, _ := tok["scope"].(string)
	scope = strings.TrimSpace(scope)
	binding := sha256.Sum256([]byte("antigravity-google-subject:" + subject))
	expiresAt := c.Now().Add(time.Duration(expires) * time.Second)
	return port.OAuthLogin{
		Tokens: connection.Tokens{AccessToken: access, RefreshToken: refresh, ExpiresAt: &expiresAt},
		Scope:  scope, Email: email, ProjectID: project,
		PSD: map[string]any{"antigravityAccountBinding": hex.EncodeToString(binding[:]),
			"aicodeScopeGranted": slices.Contains(strings.Fields(scope), antigravityAicodeScope)},
	}, nil
}

// pick is JS a ?? b ?? …: the first member that is present and not null.
func pick(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if m[k] != nil {
			return m[k]
		}
	}
	return nil
}

func agReadProject(data map[string]any) (string, error) {
	v := pick(data, "cloudaicompanionProject", "cloudaicompanion_project", "projectId", "project")
	if v == nil || v == "" {
		return "", nil
	}
	if m, ok := v.(map[string]any); ok {
		v = m["id"]
	}
	id, ok := v.(string)
	if !ok {
		return "", errAgProject
	}
	id = strings.TrimSpace(id)
	if len(id) >= 9 && strings.EqualFold(id[:9], "projects/") {
		id = id[9:]
	}
	if !agProjectID.MatchString(id) || slices.Contains(agLocalProjects, id) {
		return "", errAgProject
	}
	return id, nil
}

func agTier(v any) string {
	m, _ := v.(map[string]any)
	if id, _ := m["id"].(string); agTierID.MatchString(id) {
		return id
	}
	return ""
}

func agLoginTier(data map[string]any) (paid, selected string, err error) {
	paid = agTier(pick(data, "paidTier", "paid_tier"))
	selected = paid
	if selected == "" {
		selected = agTier(pick(data, "currentTier", "current_tier"))
	}
	allowed := pick(data, "allowedTiers", "allowed_tiers")
	list, ok := allowed.([]any)
	if allowed != nil && !ok {
		return "", "", errAgEligibility
	}
	for _, t := range list {
		if selected != "" {
			break
		}
		if m, _ := t.(map[string]any); m["isDefault"] == true || m["is_default"] == true {
			selected = agTier(t)
		}
	}
	return paid, selected, nil
}

func agCheckEligibility(data map[string]any, selected string) error {
	if pick(data, "projectValidationError", "project_validation_error") != nil {
		return errAgProject
	}
	for _, key := range []string{"ineligibleTiers", "ineligible_tiers"} {
		raw, present := data[key]
		if !present {
			continue
		}
		list, ok := raw.([]any)
		if !ok {
			return errAgEligibility
		}
		for _, r := range list {
			entry, _ := r.(map[string]any)
			id, _ := pick(entry, "tierId", "tier_id").(string)
			reason, _ := pick(entry, "reasonCode", "reason_code").(string)
			id2, dup := entry["tier_id"]
			reason2, dupReason := entry["reason_code"]
			// Only an explicit, understood refusal for a different tier can be ignored.
			if selected == "" || !agTierID.MatchString(id) || strings.EqualFold(id, selected) || !slices.Contains(agTierDenials, reason) ||
				dup && id2 != id || dupReason && reason2 != reason {
				return errAgEligibility
			}
		}
	}
	return nil
}

// agOperationURL keeps a poll on the onboarding host and API version.
func agOperationURL(b builtinOAuth, v any) (string, error) {
	name, _ := v.(string)
	if name == "" || len(name) > 512 {
		return "", errAgProject
	}
	parts := strings.Split(strings.TrimPrefix(name, "/"), "/")
	if parts[0] == b.apiVersion {
		parts = parts[1:]
	}
	if len(parts) == 0 || parts[0] == b.apiVersion {
		return "", errAgProject
	}
	for _, p := range parts {
		if !agOpPart.MatchString(p) || p == "." || p == ".." {
			return "", errAgProject
		}
	}
	u, err := url.Parse(b.onboardUserEndpoint)
	if err != nil {
		return "", err
	}
	return u.Scheme + "://" + u.Host + "/" + b.apiVersion + "/" + strings.Join(parts, "/"), nil
}

func agMetadata() map[string]any {
	platform := map[string]int{"darwin/amd64": 1, "darwin/arm64": 2, "linux/amd64": 3, "linux/arm64": 4}[runtime.GOOS+"/"+runtime.GOARCH]
	if runtime.GOOS == "windows" {
		platform = 5
	} else if platform == 0 && runtime.GOOS == "darwin" {
		platform = 1
	} else if platform == 0 && runtime.GOOS == "linux" {
		platform = 3
	}
	return map[string]any{"ideType": 9, "platform": platform, "pluginType": 2}
}

func (c *Client) antigravityOnboard(ctx context.Context, b builtinOAuth, headers map[string]string, tier string) (string, error) {
	if tier == "" {
		return "", errAgEligibility
	}
	ctx, cancel := context.WithTimeout(ctx, antigravityTimeout)
	defer cancel()
	body, _ := json.Marshal(map[string]any{"tierId": tier, "metadata": agMetadata()})
	op, err := c.googleRequest(ctx, http.MethodPost, b.onboardUserEndpoint, "project setup", strings.NewReader(string(body)), headers)
	if err != nil {
		return "", err
	}
	if op["done"] != true {
		u, err := agOperationURL(b, op["name"])
		if err != nil {
			return "", err
		}
		for i := 0; i < antigravityPolls && op["done"] != true; i++ {
			select {
			case <-ctx.Done():
				return "", errors.New("Antigravity project setup timed out. Try again later.")
			case <-time.After(antigravityPollEvery):
			}
			if op, err = c.googleRequest(ctx, http.MethodGet, u, "project setup", nil, headers); err != nil {
				return "", err
			}
		}
	}
	if op["done"] != true {
		return "", errors.New("Antigravity project setup is still in progress. Try again later.")
	}
	resp, _ := op["response"].(map[string]any)
	id, err := agReadProject(resp)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", errAgProject
	}
	return id, agCheckEligibility(resp, tier)
}

func (c *Client) antigravityProject(ctx context.Context, b builtinOAuth, headers map[string]string) (string, error) {
	load := func(project string) (map[string]any, error) {
		in := map[string]any{"metadata": agMetadata(), "mode": b.eligibilityMode}
		if project != "" {
			in["cloudaicompanionProject"] = project
		}
		body, _ := json.Marshal(in)
		return c.googleRequest(ctx, http.MethodPost, b.loadCodeAssistEndpoint, "account eligibility check", strings.NewReader(string(body)), headers)
	}
	first, err := load("")
	if err != nil {
		return "", err
	}
	paid, selected, err := agLoginTier(first)
	if err != nil {
		return "", err
	}
	if err := agCheckEligibility(first, selected); err != nil {
		return "", err
	}
	id, err := agReadProject(first)
	if err != nil {
		return "", err
	}
	if id == "" {
		return c.antigravityOnboard(ctx, b, headers, selected)
	}
	if paid != "" {
		return id, nil
	}
	// Some accounts only return their plan on a project-specific lookup.
	confirmed, err := load(id)
	if err != nil {
		return "", err
	}
	_, tier, err := agLoginTier(confirmed)
	if err != nil {
		return "", err
	}
	if tier == "" {
		tier = selected
	}
	if tier != selected {
		if err := agCheckEligibility(first, tier); err != nil {
			return "", err
		}
	}
	if err := agCheckEligibility(confirmed, tier); err != nil {
		return "", err
	}
	again, err := agReadProject(confirmed)
	if err != nil {
		return "", err
	}
	if again != "" && again != id {
		return "", errAgProject
	}
	return id, nil
}
