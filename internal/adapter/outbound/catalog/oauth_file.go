package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// oauthEntry is one provider in oauth-providers.json. For a built-in provider
// only "oauth" is needed; a new provider also declares format and baseUrl.
type oauthEntry struct {
	Name    string              `json:"name"`
	Format  string              `json:"format"`
	BaseURL string              `json:"baseUrl"`
	Models  []string            `json:"models"`
	OAuth   catalog.OAuthConfig `json:"oauth"`
}

// WithOAuthFile loads the built-in catalog and applies the operator's OAuth
// provider file. A missing file is not an error.
func WithOAuthFile(path string) (*Static, error) {
	ps, err := builtinProviders()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return NewStatic(ps), nil
	}
	if err != nil {
		return nil, err
	}
	var file map[string]oauthEntry
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	ps, err = applyOAuth(ps, file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return NewStatic(ps), nil
}

func applyOAuth(ps []catalog.Provider, file map[string]oauthEntry) ([]catalog.Provider, error) {
	index := map[string]int{}
	for i, p := range ps {
		index[p.ID] = i
	}
	for id, e := range file {
		if err := validateOAuth(id, e.OAuth); err != nil {
			return nil, err
		}
		o := e.OAuth
		if i, ok := index[id]; ok {
			ps[i].OAuth = &o
			continue
		}
		if e.Format == "" || e.BaseURL == "" {
			return nil, fmt.Errorf("%s is not a built-in provider: format and baseUrl are required", id)
		}
		f := shared.Format(e.Format)
		switch f {
		case shared.FormatOpenAI, shared.FormatClaude, shared.FormatOpenAIResponses, shared.FormatGemini:
		default:
			return nil, fmt.Errorf("%s: unsupported format %q", id, e.Format)
		}
		if err := checkURL(id+".baseUrl", e.BaseURL); err != nil {
			return nil, err
		}
		if strings.ContainsAny(id, "/ ") {
			return nil, fmt.Errorf("invalid provider id %q", id)
		}
		p := catalog.Provider{ID: id, Name: e.Name, Format: f, BaseURL: e.BaseURL, Auth: catalog.AuthBearer, OAuth: &o, Custom: true}
		if p.Name == "" {
			p.Name = id
		}
		p.Models = models(e.Models...)
		index[id] = len(ps)
		ps = append(ps, p)
	}
	return ps, nil
}

func validateOAuth(id string, o catalog.OAuthConfig) error {
	if o.ClientID == "" || o.TokenURL == "" {
		return fmt.Errorf("%s: oauth.clientId and oauth.tokenUrl are required", id)
	}
	if !o.SupportsCode() && !o.SupportsDevice() {
		return fmt.Errorf("%s: set oauth.authorizeUrl and/or oauth.deviceCodeUrl", id)
	}
	for name, u := range map[string]string{"tokenUrl": o.TokenURL, "authorizeUrl": o.AuthorizeURL, "deviceCodeUrl": o.DeviceCodeURL} {
		if u == "" {
			continue
		}
		if err := checkURL(id+".oauth."+name, u); err != nil {
			return err
		}
	}
	return nil
}

// checkURL requires https, except plain http to a loopback host (local testing).
func checkURL(field, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s: invalid URL %q", field, raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if u.Scheme == "http" && (host == "localhost" || ip != nil && ip.IsLoopback()) {
		return nil
	}
	return fmt.Errorf("%s: must be an https URL, got %q", field, raw)
}
