package oauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// FreePi signs in with GitHub's device flow, run by its own server: the user
// enters a code on github.com and /auth/token then hands out a FreePi token.

// freepiConsentVersion names the terms the dashboard shows before the login
// starts (registry/freepi.js, notice.consent).
const freepiConsentVersion = "4"

var freepiJSON = map[string]string{"Accept": "application/json", "Content-Type": "application/json"}

type freepiReply struct {
	SessionID       string `json:"session_id"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	Complete        string `json:"verification_uri_complete"`
	PollSecret      string `json:"poll_secret"`
	Interval        int64  `json:"interval"`
	ExpiresIn       int64  `json:"expires_in"`

	Token      string `json:"token"`
	Status     string `json:"status"`
	RetryAfter int64  `json:"retry_after"`
	Code       string `json:"code"`
	Message    string `json:"message"`
}

func (r freepiReply) err(status int) error {
	if status < 500 && strings.TrimSpace(r.Message) != "" {
		return errors.New("Freepi: " + r.Message)
	}
	return fmt.Errorf("Freepi could not complete the sign-in (HTTP %d)", status)
}

func (c *Client) freepiStartDevice(ctx context.Context, b builtinOAuth) (port.DeviceAuthorization, error) {
	var v freepiReply
	status, err := c.postJSONHeader(ctx, b.apiBaseUrl+"/auth/github/device", map[string]any{"poll_secret": true}, &v, freepiJSON)
	if err != nil {
		return port.DeviceAuthorization{}, err
	}
	if status >= 300 {
		return port.DeviceAuthorization{}, v.err(status)
	}
	if u, err := url.Parse(v.VerificationURI); v.SessionID == "" || v.UserCode == "" || err != nil || u.Scheme != "https" {
		return port.DeviceAuthorization{}, errors.New("Freepi sent an unexpected sign-in reply")
	}
	if u, err := url.Parse(v.Complete); err != nil || u.Scheme != "https" {
		v.Complete = ""
	}
	// The dashboard starts this flow only after the terms were accepted.
	var consent freepiReply
	status, err = c.postJSONHeader(ctx, b.apiBaseUrl+"/auth/consent",
		map[string]any{"session_id": v.SessionID, "consent_version": freepiConsentVersion}, &consent, freepiJSON)
	if err != nil {
		return port.DeviceAuthorization{}, err
	}
	if status >= 300 {
		return port.DeviceAuthorization{}, consent.err(status)
	}
	if v.Interval <= 0 {
		v.Interval = 5
	}
	if v.ExpiresIn <= 0 {
		v.ExpiresIn = 900
	}
	return port.DeviceAuthorization{DeviceCode: v.SessionID, UserCode: v.UserCode, VerificationURI: v.VerificationURI,
		VerificationURIComplete: v.Complete, ExpiresIn: time.Duration(v.ExpiresIn) * time.Second,
		Interval: time.Duration(v.Interval) * time.Second, Internal: map[string]any{"freepiPollSecret": v.PollSecret}}, nil
}

func (c *Client) freepiPollFlow(ctx context.Context, b builtinOAuth, session string, extra map[string]any) (port.OAuthLogin, error) {
	body := map[string]any{"session_id": session}
	if secret, _ := extra["freepiPollSecret"].(string); secret != "" {
		body["poll_secret"] = secret
	}
	var v freepiReply
	status, err := c.postJSONHeader(ctx, b.apiBaseUrl+"/auth/token", body, &v, freepiJSON)
	if err != nil || status == http.StatusTooManyRequests {
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	switch {
	case v.Code == "denied" || v.Code == "access_denied" || v.Message == "access_denied":
		return port.OAuthLogin{}, errors.New("The sign-in was cancelled on GitHub")
	case v.Code == "expired" || v.Message == "expired_token":
		return port.OAuthLogin{}, errors.New("The sign-in code expired. Start again.")
	case status >= 500:
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	case status >= 300 || v.Code != "":
		return port.OAuthLogin{}, v.err(status)
	case v.Token == "" && v.RetryAfter > 5:
		return port.OAuthLogin{}, port.ErrSlowDown
	case v.Token == "":
		return port.OAuthLogin{}, port.ErrAuthorizationPending
	}
	out := port.OAuthLogin{Tokens: connection.Tokens{AccessToken: v.Token}, PSD: map[string]any{"authMethod": "github"}}
	var me struct {
		Handle string `json:"handle"`
		Email  string `json:"email"`
	}
	hdr := map[string]string{"Accept": "application/json", "Authorization": "Bearer " + v.Token}
	if s, err := c.getJSONHeader(ctx, b.apiBaseUrl+"/me", &me, hdr); err == nil && s == http.StatusOK {
		out.Email, out.DisplayName = me.Email, me.Handle
	}
	return out, nil
}
