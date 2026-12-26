// Package cli is the command-line inbound adapter: remote connect, local
// show, video jobs, the interactive terminal menus, tray and autostart
// (9router cli/src/cli).
package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

// Client talks to a 9FlowGo management API with an admin token or a
// dashboard session (cookie jar).
type Client struct {
	Base  string // http://host:port, no trailing slash
	Token string // ADMIN_TOKEN, optional
	HTTP  *http.Client
}

// NewClient builds a client for base.
func NewClient(base, token string) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(base), "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("server URL must be http(s)://host[:port] without credentials")
	}
	u.Path = strings.TrimSuffix(u.Path, "/v1")
	jar, _ := cookiejar.New(nil)
	return &Client{Base: u.String(), Token: token, HTTP: &http.Client{Jar: jar, Timeout: 3 * time.Minute}}, nil
}

// apiError is a non-2xx answer.
type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Msg) }

// Do sends a JSON request and decodes the JSON answer into out (may be nil).
func (c *Client) Do(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.Base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Error any `json:"error"`
		}
		msg := strings.TrimSpace(string(b))
		if json.Unmarshal(b, &e) == nil && e.Error != nil {
			switch v := e.Error.(type) {
			case string:
				msg = v
			case map[string]any:
				msg = fmt.Sprint(v["message"])
			}
		}
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return &apiError{resp.StatusCode, msg}
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// Login opens a dashboard session with the password.
func (c *Client) Login(password string) error {
	return c.Do("POST", "/api/auth/login", map[string]string{"password": password}, nil)
}

// SignIn makes the management API answer: with the token, without anything
// when the dashboard needs no login, else with the password (asked for when
// empty).
func (c *Client) SignIn(ui *UI, password string) error {
	err := c.Do("GET", "/api/settings", nil, nil)
	if !isStatus(err, http.StatusUnauthorized) {
		return err
	}
	if c.Token != "" {
		return fmt.Errorf("the server does not accept this admin token")
	}
	if password != "" {
		return c.Login(password)
	}
	for try := 1; ; try++ {
		if password, err = ui.Secret("Dashboard password: "); err != nil {
			return err
		}
		if password == "" {
			return fmt.Errorf("no password given (use --password, ROUTER_PASSWORD or --admin-token)")
		}
		if err = c.Login(password); !isStatus(err, http.StatusUnauthorized) || try == 3 {
			return err
		}
		ui.Fail("Wrong password")
	}
}

func isStatus(err error, status int) bool {
	var e *apiError
	return errors.As(err, &e) && e.Status == status
}

// Version is what GET /api/version answers.
type Version struct {
	CurrentVersion, LatestVersion, ReleasePage string
	HasUpdate, CanSelfUpdate                   bool
}

// Update has the server install the newest release. It returns the installed
// version, "" when there is nothing newer. Without restart the server goes on
// running the old one.
func (c *Client) Update(restart bool, progress func(string)) (string, error) {
	path := "/api/version/update"
	if !restart {
		path += "?restart=0"
	}
	req, err := http.NewRequest("POST", c.Base+path, nil)
	if err != nil {
		return "", err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	slow := &http.Client{Jar: c.HTTP.Jar, Timeout: 15 * time.Minute}
	resp, err := slow.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return "", &apiError{resp.StatusCode, strings.TrimSpace(string(b))}
	}
	for lines := bufio.NewScanner(resp.Body); lines.Scan(); {
		data, ok := strings.CutPrefix(lines.Text(), "data:")
		if !ok {
			continue
		}
		var e struct {
			Message, Error, Version string
			Success                 bool
		}
		_ = json.Unmarshal([]byte(data), &e)
		switch {
		case e.Error != "":
			return "", errors.New(e.Error)
		case e.Success:
			return e.Version, nil
		case e.Message != "":
			progress(e.Message)
		}
	}
	return "", errors.New("the connection ended before the update was done")
}

// mask hides all but the first/last characters of a key.
func mask(k string) string {
	if len(k) <= 10 {
		return strings.Repeat("*", len(k))
	}
	return k[:6] + "…" + k[len(k)-4:]
}
