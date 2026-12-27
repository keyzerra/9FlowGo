package clitools

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// DirFiles is optionally implemented by Files: directory listing and removal,
// needed by the profile pages.
type DirFiles interface {
	// List returns the names of the entries of dir ("" entries if missing);
	// dirs reports which ones are directories.
	List(dir string) (names []string, dirs map[string]bool, err error)
	Remove(path string) error
}

func (s *Service) dirFiles() (DirFiles, error) {
	d, ok := s.Files.(DirFiles)
	if !ok {
		return nil, fmt.Errorf("%w: profile files are not available", shared.ErrInvalid)
	}
	return d, nil
}

// ---------------- Codex profiles: ~/.codex/<name>.config.toml ----------------
// (9router src/app/api/cli-tools/codex-profiles/route.js)

var (
	codexProfileName = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)
	codexProfileLine = regexp.MustCompile(`(?m)^\s*model\s*=\s*(?:"([^"\n]+)"|'([^'\n]+)')`)
)

// CodexProfile is one profile file.
type CodexProfile struct {
	Name    string `json:"name"`
	Model   string `json:"model"`
	Command string `json:"command"`
}

func (s *Service) codexDir() string { return filepath.Join(s.Env.Home, ".codex") }

// CodexProfiles lists ~/.codex/*.config.toml (config.toml itself excluded).
func (s *Service) CodexProfiles() ([]CodexProfile, error) {
	d, err := s.dirFiles()
	if err != nil {
		return nil, err
	}
	names, dirs, err := d.List(s.codexDir())
	if err != nil {
		return nil, err
	}
	out := []CodexProfile{}
	for _, n := range names {
		name, ok := strings.CutSuffix(n, ".config.toml")
		if !ok || dirs[n] || n == "config.toml" {
			continue
		}
		p := CodexProfile{Name: name, Command: "codex -p " + name}
		if b, ok, err := s.Files.Read(filepath.Join(s.codexDir(), n)); err == nil && ok {
			if m := codexProfileLine.FindSubmatch(b); m != nil {
				p.Model = string(m[1]) + string(m[2])
			}
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return nameLess(out[i].Name, out[j].Name) })
	return out, nil
}

// nameLess orders names as people do: capitals next to small letters.
func nameLess(a, b string) bool {
	if x, y := strings.ToLower(a), strings.ToLower(b); x != y {
		return x < y
	}
	return a > b
}

func cleanCodexProfile(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !codexProfileName.MatchString(name) || name == "config" {
		return "", fmt.Errorf("%w: Profile name can only contain alphanumeric characters, dashes, underscores and cannot be 'config'", shared.ErrInvalid)
	}
	return name, nil
}

func codexProfileText(name, model, provider string) string {
	return "# codex -p " + name + "\nmodel = " + tomlString(model) + "\nmodel_provider = " + tomlString(provider) + "\n"
}

// OwnCodexProfiles names the profiles that are still as SaveCodexProfile wrote
// them. They hold nothing of the user's, and are of no use without the router.
func (s *Service) OwnCodexProfiles() []string {
	all, err := s.CodexProfiles()
	if err != nil {
		return nil
	}
	var own []string
	for _, p := range all {
		b, ok, err := s.Files.Read(filepath.Join(s.codexDir(), p.Name+".config.toml"))
		if err == nil && ok && (string(b) == codexProfileText(p.Name, p.Model, ProviderKey) || string(b) == codexProfileText(p.Name, p.Model, legacyKey)) {
			own = append(own, p.Name)
		}
	}
	return own
}

// SaveCodexProfile writes a profile that uses the router provider.
func (s *Service) SaveCodexProfile(name, model string) (CodexProfile, error) {
	name, err := cleanCodexProfile(name)
	if err != nil {
		return CodexProfile{}, err
	}
	model = strings.TrimSpace(model)
	if model == "" || len(model) > 256 || strings.ContainsAny(model, "\r\n\"\\") {
		return CodexProfile{}, fmt.Errorf("%w: Invalid model name", shared.ErrInvalid)
	}
	if err := s.Files.Write(filepath.Join(s.codexDir(), name+".config.toml"), []byte(codexProfileText(name, model, s.codexKey()))); err != nil {
		return CodexProfile{}, err
	}
	return CodexProfile{Name: name, Model: model, Command: "codex -p " + name}, nil
}

// DeleteCodexProfile removes a profile file.
func (s *Service) DeleteCodexProfile(name string) error {
	name, err := cleanCodexProfile(name)
	if err != nil {
		return fmt.Errorf("%w: Invalid profile name", shared.ErrInvalid)
	}
	d, err := s.dirFiles()
	if err != nil {
		return err
	}
	p := filepath.Join(s.codexDir(), name+".config.toml")
	if _, ok, _ := s.Files.Read(p); !ok {
		return fmt.Errorf("%w: Profile not found", shared.ErrNotFound)
	}
	return d.Remove(p)
}

// ---------------- Hermes profiles ----------------
// ~/.hermes is the "default" profile, ~/.hermes/profiles/<name> a named one
// (a directory counts only when it holds a Hermes identity file).

var (
	hermesProfileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	hermesIdentity    = []string{"config.yaml", ".env", "SOUL.md", "profile.yaml", "auth.json", "state.db"}
)

var displayName = regexp.MustCompile(`(?m)^display_name:[ \t]*["']?([^"'\r\n]+)`)

// HermesProfile is one Hermes home.
type HermesProfile struct {
	Name       string `json:"name"`
	Dir        string `json:"dir"`
	IsDefault  bool   `json:"isDefault"`
	Configured bool   `json:"has9Router"`
	Model      string `json:"activeModel,omitempty"`
	// The original's fields.
	DisplayName *string `json:"displayName"`
	Command     string  `json:"command"`
	Alias       *string `json:"alias"`
	MainModel   *string `json:"model"`
	BaseURL     *string `json:"baseUrl"`
}

func (s *Service) hermesRoot() string { return filepath.Join(s.Env.Home, ".hermes") }

// ForHermesProfile returns a service whose Hermes tool targets profile
// ("" or "default" = ~/.hermes).
func (s *Service) ForHermesProfile(profile string) (*Service, error) {
	profile = strings.TrimSpace(profile)
	if profile == "" || profile == "default" {
		return s, nil
	}
	if !hermesProfileName.MatchString(profile) || strings.EqualFold(profile, "default") {
		return nil, fmt.Errorf("%w: Invalid Hermes profile name (letters, digits, - and _ only, max 64 chars)", shared.ErrInvalid)
	}
	c := *s
	c.Env.HermesHome = filepath.Join(s.hermesRoot(), "profiles", profile)
	// Profiles are made by Hermes itself, never here.
	if !s.dirExists(c.Env.HermesHome) {
		return nil, fmt.Errorf("%w: Hermes profile %q not found", shared.ErrNotFound, profile)
	}
	return &c, nil
}

// HermesProfiles lists the default profile and every named one.
func (s *Service) HermesProfiles() ([]HermesProfile, error) {
	d, err := s.dirFiles()
	if err != nil {
		return nil, err
	}
	add := func(out []HermesProfile, name string, svc *Service, isDefault bool) []HermesProfile {
		_, configured, _ := hermesSettings(svc.hermesDoc())
		st, _ := svc.Status("hermes")
		pr := HermesProfile{Name: name, Dir: svc.Env.hermesHome(), IsDefault: isDefault, Configured: configured, Model: st.Model, Command: "hermes"}
		if !isDefault {
			pr.Command, pr.Alias = "hermes -p "+name, &pr.Name
		}
		opt := func(v string) *string {
			if v == "" {
				return nil
			}
			return &v
		}
		if m := yamlModelBlock.FindStringSubmatch(svc.hermesDoc()); m != nil {
			pr.MainModel, pr.BaseURL = opt(yamlField(m[1], "default")), opt(yamlField(m[1], "base_url"))
		}
		if b, ok, _ := s.Files.Read(filepath.Join(pr.Dir, "profile.yaml")); ok {
			if m := displayName.FindSubmatch(b); m != nil {
				pr.DisplayName = opt(strings.TrimSpace(string(m[1])))
			}
		}
		return append(out, pr)
	}
	out := add(nil, "default", s, true)
	root := filepath.Join(s.hermesRoot(), "profiles")
	names, dirs, err := d.List(root)
	if err != nil {
		return nil, err
	}
	sort.Slice(names, func(i, j int) bool { return nameLess(names[i], names[j]) })
	for _, n := range names {
		if !dirs[n] || !hermesProfileName.MatchString(n) || strings.EqualFold(n, "default") {
			continue
		}
		entries, _, err := d.List(filepath.Join(root, n))
		if err != nil {
			continue
		}
		ident := false
		for _, e := range entries {
			for _, f := range hermesIdentity {
				ident = ident || e == f
			}
		}
		if !ident {
			continue
		}
		svc, err := s.ForHermesProfile(n)
		if err != nil {
			continue
		}
		out = add(out, n, svc, false)
	}
	return out, nil
}
