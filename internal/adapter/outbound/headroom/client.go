// Package headroom calls an external headroom compression proxy.
package headroom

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

	"github.com/keyzerra/9FlowGo/internal/application/tokensaver"
)

// Client implements tokensaver.Headroom.
type Client struct {
	HTTP *http.Client
}

var _ tokensaver.Headroom = Client{}

// endpoint appends /v1/compress to the configured base URL, keeping its query.
// masked is the same address without credentials or query, for the log.
func endpoint(base string) (full, masked string, err error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", errors.New("invalid headroom URL")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v1/compress"
	u.Fragment = ""
	full = u.String()
	u.User, u.RawQuery = nil, ""
	return full, u.String(), nil
}

func (c Client) Compress(ctx context.Context, base string, messages []any, model string, compressUser bool,
	timeout time.Duration) (tokensaver.HeadroomReply, error) {
	ep, masked, err := endpoint(base)
	reply := tokensaver.HeadroomReply{Endpoint: masked}
	if err != nil {
		return reply, err
	}
	payload := map[string]any{"messages": messages, "model": model}
	if compressUser {
		payload["config"] = map[string]any{"compress_user_messages": true}
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return reply, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep, bytes.NewReader(b))
	if err != nil {
		return reply, err
	}
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := hc.Do(req)
	if err != nil {
		// Never echo the URL (it may carry credentials).
		var ue *url.Error
		if errors.As(err, &ue) {
			return reply, fmt.Errorf("request failed: %v", ue.Err)
		}
		return reply, errors.New("request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return reply, fmt.Errorf("proxy returned HTTP %d", resp.StatusCode)
	}
	var out struct {
		Messages []any   `json:"messages"`
		Before   float64 `json:"tokens_before"`
		After    float64 `json:"tokens_after"`
		Saved    float64 `json:"tokens_saved"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&out); err != nil {
		return reply, fmt.Errorf("invalid proxy response: %v", err)
	}
	if out.Messages == nil {
		return reply, errors.New("proxy response missing messages[]")
	}
	reply.Messages, reply.TokensBefore, reply.TokensAfter, reply.TokensSaved = out.Messages, out.Before, out.After, out.Saved
	return reply, nil
}
