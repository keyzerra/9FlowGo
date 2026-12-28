package toolbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/proc"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Versions compares the installed version with the newest one.
type Versions struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
	Newer   bool   `json:"newer"` // there is something to update to
}

// Latest looks up the newest version of an installed tool, without fetching it.
func (m *Manager) Latest(ctx context.Context, id string) (Versions, error) {
	s, ok := specs[id]
	t := m.Tool(id)
	if !ok || !t.Managed {
		return Versions{}, fmt.Errorf("%w: 9FlowGo did not install this tool", shared.ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	v := Versions{Current: t.Version}
	var err error
	switch {
	case s.npm != "":
		var raw string
		if raw, err = text(ctx, m.HTTP, "https://registry.npmjs.org/"+url.PathEscape(s.npm)+"/latest"); err == nil {
			var p struct{ Version string }
			err = json.Unmarshal([]byte(raw), &p)
			v.Latest = p.Version
		}
	case s.github != nil:
		v.Latest, err = m.latestTag(ctx, s.github.repo)
		v.Latest = strings.TrimPrefix(v.Latest, "v")
	case s.devin:
		var raw string
		if raw, err = text(ctx, m.HTTP, devinManifest); err == nil {
			var p struct{ Version string }
			err = json.Unmarshal([]byte(raw), &p)
			v.Latest = p.Version
		}
	case s.hermes:
		if now := m.hermesVersion(ctx); now != "" {
			v.Current = now // it can update itself
		}
		v.Latest, err = m.latestTag(ctx, "NousResearch/hermes-agent")
		v.Latest = strings.TrimPrefix(v.Latest, "v")
	case s.vscode != "":
		v.Latest, err = m.latestExtension(ctx, s.vscode)
	}
	if err != nil {
		return Versions{}, fmt.Errorf("could not look up the newest version: %w", err)
	}
	if v.Latest == "" {
		return Versions{}, errors.New("could not look up the newest version")
	}
	v.Newer = v.Latest != v.Current
	return v, nil
}

// latestTag reads it from the address of the latest release, which has none of
// the limits of GitHub's API.
func (m *Manager) latestTag(ctx context.Context, repo string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://github.com/"+repo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Request.URL.Path, "/releases/tag/") {
		return "", fmt.Errorf("found no release of %s", repo)
	}
	return path.Base(resp.Request.URL.Path), nil
}

func (m *Manager) hermesVersion(ctx context.Context) string {
	bin := m.hermesBin()
	if bin == "" || !exists(bin) {
		return ""
	}
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = Environ()
	proc.Hide(cmd)
	out, _ := cmd.Output()
	return versionIn(string(out))
}

// latestExtension asks the marketplace of VS Code.
func (m *Manager) latestExtension(ctx context.Context, id string) (string, error) {
	body, err := json.Marshal(map[string]any{"flags": 0x10000 | 0x10, // the newest stable and trial versions, and which is which
		"filters": []any{map[string]any{"criteria": []any{map[string]any{"filterType": 7, "value": id}}}}})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://marketplace.visualstudio.com/_apis/public/gallery/extensionquery", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json;api-version=3.0-preview.1")
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	v, err := stableExtension(resp.Body)
	if err == nil && v == "" {
		err = fmt.Errorf("the marketplace has no %s", id)
	}
	return v, err
}

// stableExtension is the newest version in an answer of the marketplace that
// is not a trial version: VS Code does not install those by itself.
func stableExtension(answer io.Reader) (string, error) {
	var out struct {
		Results []struct {
			Extensions []struct {
				Versions []struct {
					Version    string
					Properties []struct{ Key, Value string }
				}
			}
		}
	}
	if err := json.NewDecoder(answer).Decode(&out); err != nil {
		return "", err
	}
	for _, r := range out.Results {
		for _, e := range r.Extensions {
		versions:
			for _, v := range e.Versions {
				for _, p := range v.Properties {
					if p.Key == "Microsoft.VisualStudio.Code.PreRelease" && p.Value == "true" {
						continue versions
					}
				}
				return v.Version, nil
			}
		}
	}
	return "", nil
}
