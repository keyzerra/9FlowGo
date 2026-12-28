// Package odysseus sets up Odysseus (github.com/odysseus-dev/odysseus), a
// self-hosted AI workspace, to use this router. Unlike the CLI tools it keeps
// its model servers in a database that only its own admin may change, so the
// user signs in to it once and the router then talks to its API.
package odysseus

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// EndpointName is what Odysseus shows for this router.
const EndpointName = "9FlowGo"

// SessionLife is how long Odysseus accepts a sign-in (TOKEN_TTL in core/auth.py).
const SessionLife = 7 * 24 * time.Hour

// DefaultURLs are where Odysseus runs: installed directly, and in Docker.
var DefaultURLs = []string{"http://127.0.0.1:7000", "http://127.0.0.1:7011"}

var (
	// ErrSignIn: Odysseus wants an admin session and there is no valid one.
	ErrSignIn = errors.New("sign in to Odysseus first")
	// ErrForbidden: the account is not an admin.
	ErrForbidden = errors.New("this Odysseus account is not an admin")
	// ErrCode: the password is right, the two-factor code is still missing.
	ErrCode = errors.New("enter the two-factor code")
	// ErrUnreachable: nothing answers there, or it is not Odysseus.
	ErrUnreachable = errors.New("Odysseus does not answer")
)

// Endpoint is one model server in Odysseus.
type Endpoint struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	BaseURL string   `json:"base_url"`
	Enabled bool     `json:"is_enabled"`
	Models  []string `json:"models"`
}

// Defaults are the model of new chats.
type Defaults struct {
	Endpoint string `json:"default_endpoint_id"`
	Model    string `json:"default_model"`
}

// Remote is the API of one Odysseus. session is "" where its login is off.
type Remote interface {
	Probe(ctx context.Context, base string) error
	Login(ctx context.Context, base, user, password, code string) (session string, err error)
	Logout(ctx context.Context, base, session string) error
	Endpoints(ctx context.Context, base, session string) ([]Endpoint, error)
	// Test reports the models Odysseus itself sees at an address.
	Test(ctx context.Context, base, session, endpointURL, key string) (models []string, problem string, err error)
	Create(ctx context.Context, base, session, name, endpointURL, key string) (id string, err error)
	// Update changes an endpoint; an empty endpointURL keeps the address.
	Update(ctx context.Context, base, session, id, endpointURL, key string) error
	Delete(ctx context.Context, base, session, id string) error
	Defaults(ctx context.Context, base, session string) (Defaults, error)
	SetDefaults(ctx context.Context, base, session string, d Defaults) error
}

// State is what is kept between visits. The password is never part of it.
type State struct {
	URL      string    `json:"url"`
	User     string    `json:"user"`
	Session  string    `json:"session"`
	Expires  time.Time `json:"expires"`
	Endpoint string    `json:"endpoint"` // the id of our endpoint
	Previous Defaults  `json:"previous"` // what Apply replaced
}

// Store keeps the State; Load returns a zero one when there is none.
type Store interface {
	Load() (State, error)
	Save(State) error
}

// Service connects, applies and resets.
type Service struct {
	Remote     Remote
	Store      Store
	Clock      port.Clock
	DefaultKey func(ctx context.Context) string // optional
	Local      Local                            // optional: Odysseus on this computer

	mu  sync.Mutex
	job Job
}

// Status is what the dashboard shows.
type Status struct {
	Installed  bool   `json:"installed"` // running here, or connected before
	Running    bool   `json:"running"`
	Connected  bool   `json:"connected"`  // the router may change its settings
	Configured bool   `json:"has9Router"` // it has our endpoint
	URL        string `json:"url"`
	User       string `json:"user,omitempty"`
	Expires    string `json:"expiresAt,omitempty"`
	BaseURL    string `json:"baseUrl,omitempty"`
	Model      string `json:"activeModel,omitempty"`
	Error      string `json:"error,omitempty"`
	// Local is nil where Odysseus cannot be installed or started from here.
	Local *LocalStatus `json:"local,omitempty"`
}

// Status asks the Odysseus we know, or looks for one on this computer.
func (s *Service) Status(ctx context.Context) (Status, error) {
	out, err := s.status(ctx)
	if err == nil && s.Local != nil {
		out.Local = s.local()
	}
	return out, err
}

func (s *Service) status(ctx context.Context) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	st, err := s.Store.Load()
	if err != nil {
		return Status{}, err
	}
	out := Status{Installed: st.URL != "", URL: st.URL, User: st.User, Configured: st.Endpoint != ""}
	if st.URL == "" {
		out.URL = DefaultURLs[0]
		urls := DefaultURLs
		if s.Local != nil {
			urls = append([]string{s.Local.URL()}, urls...)
		}
		for _, u := range urls {
			if s.Remote.Probe(ctx, u) == nil {
				out.URL, out.Installed, out.Running = u, true, true
				break
			}
		}
		return out, nil
	}
	list, err := s.Remote.Endpoints(ctx, st.URL, st.Session)
	switch {
	case errors.Is(err, ErrSignIn), errors.Is(err, ErrForbidden):
		out.Running = true
		return out, nil
	case err != nil:
		out.Error = err.Error()
		return out, nil
	}
	out.Running, out.Connected, out.Configured = true, true, false
	if st.Session != "" {
		out.Expires = st.Expires.UTC().Format(time.RFC3339)
	}
	ours, ok := find(list, st.Endpoint)
	if !ok {
		return out, nil
	}
	out.Configured, out.BaseURL = ours.Enabled, ours.BaseURL
	if d, err := s.Remote.Defaults(ctx, st.URL, st.Session); err == nil && d.Endpoint == ours.ID {
		out.Model = d.Model
	}
	return out, nil
}

// ConnectInput is the sign-in form.
type ConnectInput struct {
	URL      string `json:"url"`
	User     string `json:"username"`
	Password string `json:"password"`
	Code     string `json:"code"`
}

// Connect signs in and keeps the session, not the password.
func (s *Service) Connect(ctx context.Context, in ConnectInput) error {
	base, err := cleanURL(in.URL)
	if err != nil {
		return err
	}
	old, err := s.Store.Load()
	if err != nil {
		return err
	}
	if err := s.Remote.Probe(ctx, base); err != nil {
		return err
	}
	next := State{URL: base}
	if old.URL == base { // the same one: its endpoint is still ours
		next.Endpoint, next.Previous = old.Endpoint, old.Previous
	}
	_, err = s.Remote.Endpoints(ctx, base, "")
	switch {
	case err == nil: // its login is turned off
	case !errors.Is(err, ErrSignIn) && !errors.Is(err, ErrForbidden):
		return err
	default:
		user := strings.TrimSpace(in.User)
		if user == "" || in.Password == "" {
			return fmt.Errorf("%w: enter the username and password of the Odysseus admin", shared.ErrInvalid)
		}
		session, err := s.Remote.Login(ctx, base, user, in.Password, strings.TrimSpace(in.Code))
		if err != nil {
			return err
		}
		if _, err := s.Remote.Endpoints(ctx, base, session); err != nil {
			_ = s.Remote.Logout(ctx, base, session)
			return err
		}
		next.User, next.Session, next.Expires = user, session, s.Clock.Now().Add(SessionLife)
	}
	if err := s.Store.Save(next); err != nil {
		return err
	}
	if old.Session != "" {
		_ = s.Remote.Logout(ctx, old.URL, old.Session)
	}
	return nil
}

// Disconnect ends the session. What was applied in Odysseus stays.
func (s *Service) Disconnect(ctx context.Context) error {
	st, err := s.Store.Load()
	if err != nil {
		return err
	}
	if st.Session != "" {
		_ = s.Remote.Logout(ctx, st.URL, st.Session) // it ends by itself otherwise
	}
	return s.Store.Save(State{})
}

// ApplyInput is the address, key and model to write.
type ApplyInput struct {
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
	Model   string `json:"model"`
}

// Apply adds this router to Odysseus, or updates it, and makes model the one
// of new chats. Odysseus tries the address first, so a wrong one changes nothing.
func (s *Service) Apply(ctx context.Context, in ApplyInput) error {
	model := strings.TrimSpace(in.Model)
	if model == "" {
		return fmt.Errorf("%w: choose a model", shared.ErrInvalid)
	}
	target, err := cleanURL(in.BaseURL)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(target, "/v1") {
		target += "/v1"
	}
	key := strings.TrimSpace(in.APIKey)
	if key == "" && s.DefaultKey != nil {
		key = s.DefaultKey(ctx)
	}
	st, err := s.connected()
	if err != nil {
		return err
	}
	list, err := s.Remote.Endpoints(ctx, st.URL, st.Session)
	if err != nil {
		return err
	}
	seen, problem, err := s.Remote.Test(ctx, st.URL, st.Session, target, key)
	if err != nil {
		return err
	}
	if len(seen) == 0 {
		return fmt.Errorf("%w: %s", shared.ErrInvalid, unseen(target, problem))
	}
	before, err := s.Remote.Defaults(ctx, st.URL, st.Session)
	if err != nil {
		return err
	}
	ours, ok := find(list, st.Endpoint)
	if !ok {
		for _, e := range list { // added before a Disconnect
			if e.Name == EndpointName && sameAddress(e.BaseURL, target) {
				ours, ok = e, true
				break
			}
		}
	}
	if ok {
		addr := target
		if sameAddress(ours.BaseURL, target) {
			addr = "" // Odysseus in Docker has its own name for this computer
		}
		if err := s.Remote.Update(ctx, st.URL, st.Session, ours.ID, addr, key); err != nil {
			return err
		}
	} else {
		id, err := s.Remote.Create(ctx, st.URL, st.Session, EndpointName, target, key)
		if err != nil {
			return err
		}
		ours.ID = id
	}
	st.Endpoint = ours.ID
	if before.Endpoint != ours.ID {
		st.Previous = before
	}
	if err := s.Store.Save(st); err != nil {
		return err
	}
	return s.Remote.SetDefaults(ctx, st.URL, st.Session, Defaults{Endpoint: ours.ID, Model: model})
}

// Reset removes our endpoint and gives new chats their former model back.
func (s *Service) Reset(ctx context.Context) error {
	st, err := s.connected()
	if err != nil {
		return err
	}
	list, err := s.Remote.Endpoints(ctx, st.URL, st.Session)
	if err != nil {
		return err
	}
	if _, ok := find(list, st.Endpoint); ok {
		now, err := s.Remote.Defaults(ctx, st.URL, st.Session)
		if err != nil {
			return err
		}
		if err := s.Remote.Delete(ctx, st.URL, st.Session, st.Endpoint); err != nil {
			return err
		}
		if _, still := find(list, st.Previous.Endpoint); still && now.Endpoint == st.Endpoint {
			if err := s.Remote.SetDefaults(ctx, st.URL, st.Session, st.Previous); err != nil {
				return err
			}
		}
	}
	st.Endpoint, st.Previous = "", Defaults{}
	return s.Store.Save(st)
}

func (s *Service) connected() (State, error) {
	st, err := s.Store.Load()
	if err == nil && st.URL == "" {
		err = ErrSignIn
	}
	return st, err
}

func find(list []Endpoint, id string) (Endpoint, bool) {
	for _, e := range list {
		if id != "" && e.ID == id {
			return e, true
		}
	}
	return Endpoint{}, false
}

func cleanURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw != "" && !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("%w: the address must look like %s", shared.ErrInvalid, DefaultURLs[0])
	}
	return raw, nil
}

func thisComputer(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0", "host.docker.internal":
		return true
	}
	return false
}

// sameAddress: equal, also when each side has its own name for this computer.
func sameAddress(a, b string) bool {
	x, errX := url.Parse(strings.TrimRight(a, "/"))
	y, errY := url.Parse(strings.TrimRight(b, "/"))
	return errX == nil && errY == nil && x.Scheme == y.Scheme && x.Port() == y.Port() && x.Path == y.Path &&
		(x.Hostname() == y.Hostname() || thisComputer(x.Hostname()) && thisComputer(y.Hostname()))
}

func unseen(target, problem string) string {
	msg := "Odysseus found no models at " + target
	if problem != "" {
		msg += " (" + problem + ")"
	}
	if u, err := url.Parse(target); err == nil && thisComputer(u.Hostname()) {
		msg += ". If Odysseus runs in Docker, 9FlowGo has to accept connections from it: start it with --host 0.0.0.0"
	}
	return msg
}
