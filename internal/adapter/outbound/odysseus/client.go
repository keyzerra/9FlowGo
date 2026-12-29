// Package odysseus talks to the API of an Odysseus server and keeps the
// sign-in to it.
package odysseus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	app "github.com/keyzerra/9FlowGo/internal/application/odysseus"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

const sessionCookie = "odysseus_session"

// Client implements app.Remote.
type Client struct{ HTTP *http.Client }

// New returns a client that never follows a redirect, which would carry the
// password or the session to another address.
func New() *Client {
	return &Client{HTTP: &http.Client{
		Timeout:       75 * time.Second, // Odysseus tries our address for up to 60
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// call sends body (url.Values as a form, anything else as JSON) and decodes
// the answer into out.
func (c *Client) call(ctx context.Context, method, base, path, session string, body, out any) (*http.Response, error) {
	var rd io.Reader
	ctype := ""
	switch b := body.(type) {
	case nil:
	case url.Values:
		rd, ctype = strings.NewReader(b.Encode()), "application/x-www-form-urlencoded"
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			return nil, err
		}
		rd, ctype = bytes.NewReader(raw), "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, rd)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", shared.ErrInvalid, err)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	req.Header.Set("Accept", "application/json")
	if session != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w at %s. Is it running?", app.ErrUnreachable, base)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", app.ErrUnreachable, err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode/100 == 3: // a page is redirected to /login
		return resp, app.ErrSignIn
	case resp.StatusCode == http.StatusForbidden:
		return resp, app.ErrForbidden
	case resp.StatusCode/100 != 2:
		var e struct {
			Detail any `json:"detail"`
		}
		_ = json.Unmarshal(raw, &e)
		if s, ok := e.Detail.(string); ok && s != "" {
			return resp, fmt.Errorf("%w: Odysseus: %s", shared.ErrInvalid, s)
		}
		return resp, fmt.Errorf("Odysseus answered with status %d", resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp, fmt.Errorf("%w at %s: something else runs there", app.ErrUnreachable, base)
		}
	}
	return resp, nil
}

// Probe checks that base is an Odysseus.
func (c *Client) Probe(ctx context.Context, base string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var st map[string]any
	_, err := c.call(ctx, http.MethodGet, base, "/api/auth/status", "", nil, &st)
	if errors.Is(err, app.ErrUnreachable) {
		return err
	}
	_, a := st["authenticated"]
	_, b := st["signup_enabled"]
	if err != nil || !a || !b {
		return fmt.Errorf("%w at %s: something else runs there", app.ErrUnreachable, base)
	}
	return nil
}

func (c *Client) Login(ctx context.Context, base, user, password, code string) (string, error) {
	in := map[string]any{"username": user, "password": password, "remember": true}
	if code != "" {
		in["totp_code"] = code
	}
	var out struct {
		OK   bool `json:"ok"`
		TOTP bool `json:"requires_totp"`
	}
	resp, err := c.call(ctx, http.MethodPost, base, "/api/auth/login", "", in, &out)
	switch {
	case errors.Is(err, app.ErrSignIn) && code != "":
		return "", fmt.Errorf("%w: Odysseus refused the password or the two-factor code", shared.ErrInvalid)
	case errors.Is(err, app.ErrSignIn):
		return "", fmt.Errorf("%w: Odysseus refused the username or password", shared.ErrInvalid)
	case err != nil:
		return "", err
	case out.TOTP:
		return "", app.ErrCode
	}
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookie && ck.Value != "" {
			return ck.Value, nil
		}
	}
	return "", errors.New("Odysseus gave no session")
}

func (c *Client) Logout(ctx context.Context, base, session string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := c.call(ctx, http.MethodPost, base, "/api/auth/logout", session, nil, nil)
	return err
}

func (c *Client) Endpoints(ctx context.Context, base, session string) (list []app.Endpoint, err error) {
	_, err = c.call(ctx, http.MethodGet, base, "/api/model-endpoints", session, nil, &list)
	return list, err
}

func (c *Client) Test(ctx context.Context, base, session, endpointURL, key string) ([]string, string, error) {
	var out struct {
		Models  []string `json:"models"`
		Problem string   `json:"ping_error"`
	}
	_, err := c.call(ctx, http.MethodPost, base, "/api/model-endpoints/test", session,
		url.Values{"base_url": {endpointURL}, "api_key": {key}, "endpoint_kind": {"proxy"}}, &out)
	return out.Models, out.Problem, err
}

func (c *Client) Create(ctx context.Context, base, session, name, endpointURL, key string) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	_, err := c.call(ctx, http.MethodPost, base, "/api/model-endpoints", session,
		url.Values{"name": {name}, "base_url": {endpointURL}, "api_key": {key}, "endpoint_kind": {"proxy"}}, &out)
	if err == nil && out.ID == "" {
		err = errors.New("Odysseus did not add the endpoint")
	}
	return out.ID, err
}

func (c *Client) Update(ctx context.Context, base, session, id, endpointURL, key string) error {
	in := map[string]any{"name": app.EndpointName, "api_key": key, "is_enabled": true}
	if endpointURL != "" {
		in["base_url"] = endpointURL
	}
	at := "/api/model-endpoints/" + url.PathEscape(id)
	if _, err := c.call(ctx, http.MethodPatch, base, at, session, in, nil); err != nil {
		return err
	}
	_, err := c.call(ctx, http.MethodGet, base, at+"/models?refresh=true", session, nil, nil)
	return err
}

func (c *Client) Delete(ctx context.Context, base, session, id string) error {
	_, err := c.call(ctx, http.MethodDelete, base, "/api/model-endpoints/"+url.PathEscape(id), session, nil, nil)
	return err
}

func (c *Client) Defaults(ctx context.Context, base, session string) (d app.Defaults, err error) {
	_, err = c.call(ctx, http.MethodGet, base, "/api/auth/settings", session, nil, &d)
	return d, err
}

func (c *Client) SetDefaults(ctx context.Context, base, session string, d app.Defaults) error {
	_, err := c.call(ctx, http.MethodPost, base, "/api/auth/settings", session, d, nil)
	return err
}
