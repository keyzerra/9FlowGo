package clitools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Files is the driven port for reading and writing local config files.
type Files interface {
	// Read returns the file content; exists is false when it is missing.
	Read(path string) (data []byte, exists bool, err error)
	// Write replaces the file (keeping a one-time backup of the original).
	Write(path string, data []byte) error
	// OnPath reports whether an executable is on PATH.
	OnPath(binary string) bool
}

// KeySource returns a gateway API key to write when the caller sent none.
type KeySource func(ctx context.Context) string

// Service implements status / apply / reset for every supported tool.
type Service struct {
	Env        Env
	Files      Files
	DefaultKey KeySource // optional
	// OMPCredential, when set, also writes the key into Oh My Pi's agent.db
	// (best-effort; only when the database already exists).
	OMPCredential func(path, provider string, data []byte, now time.Time) error
	// Levels lists the reasoning levels of "provider/model" (optional).
	Levels func(model string) []string
	// Context is the context window of "provider/model" (optional).
	Context func(model string) int
}

func (s *Service) find(id string) (tool, error) {
	for _, t := range tools {
		if t.id == id {
			return t, nil
		}
	}
	return tool{}, fmt.Errorf("%w: unknown CLI tool %q", shared.ErrNotFound, id)
}

// IDs lists the supported tool ids.
func IDs() []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = t.id
	}
	return out
}

// Status reports one tool.
func (s *Service) Status(id string) (Status, error) {
	t, err := s.find(id)
	if err != nil {
		return Status{}, err
	}
	path := s.path(t)
	st := Status{ID: t.id, Name: t.name, ConfigPath: path}
	b, exists, err := s.load(t.id, path)
	if err != nil {
		st.Error = "cannot read config"
		return st, nil
	}
	st.Installed = exists || s.Files.OnPath(t.binary)
	if exists {
		if err := t.status(b, &st); err != nil {
			st.Error = "config file is not valid: " + err.Error()
		}
	}
	for _, sf := range t.side {
		if sf.status == nil {
			continue
		}
		if sb, ok, err := s.readSide(sf, sf.resolve(s.Env, b)); err == nil && ok {
			sf.status(sb, &st)
		}
	}
	if t.id == "openclaw" && exists {
		for _, a := range openclawAgents(b) {
			if a.AgentDir != "" {
				a.Model = s.openclawAgentModel(a.AgentDir)
			}
			st.Agents = append(st.Agents, a)
		}
	}
	if t.id == "cowork" {
		s.coworkStatusOf(&st)
	}
	st.Note = t.note
	return st, nil
}

// All reports every tool.
func (s *Service) All() []Status {
	out := make([]Status, 0, len(tools))
	for _, t := range tools {
		st, _ := s.Status(t.id)
		out = append(out, st)
	}
	return out
}

// Apply writes the router settings into the tool's config.
func (s *Service) Apply(ctx context.Context, id string, p Params) (Status, error) {
	t, err := s.find(id)
	if err != nil {
		return Status{}, err
	}
	if err := validate(&p); err != nil {
		return Status{}, err
	}
	if id == "cowork" {
		if _, err := s.coworkApply(ctx, p); err != nil {
			return Status{}, err
		}
		return s.Status(id)
	}
	if p.APIKey == "" && s.DefaultKey != nil && !t.ownKey {
		p.APIKey, p.KeyDefaulted = s.DefaultKey(ctx), true
	}
	path := s.path(t)
	b, _, err := s.load(t.id, path)
	if err != nil {
		return Status{}, err
	}
	p.Levels = s.Levels
	out, err := t.apply(b, p)
	if err != nil {
		return Status{}, fmt.Errorf("%w: %v", shared.ErrInvalid, err)
	}
	// Prepare side files first so a bad one fails before anything is written.
	type write struct {
		path     string
		data     []byte
		optional bool
	}
	var writes []write
	for _, sf := range t.side {
		sp := sf.resolve(s.Env, out)
		if sp == "" {
			continue
		}
		sb, exists, err := s.readSide(sf, sp)
		if err != nil || (sf.inDir && !s.dirExists(filepath.Dir(sp))) {
			if sf.optional {
				continue
			}
			return Status{}, err
		}
		data, err := sf.apply(sb, p)
		if err != nil {
			if sf.optional {
				continue
			}
			return Status{}, fmt.Errorf("%w: %v", shared.ErrInvalid, err)
		}
		if !exists && len(data) == 0 {
			continue
		}
		writes = append(writes, write{sp, data, sf.optional})
	}
	if err := s.Files.Write(path, out); err != nil {
		return Status{}, err
	}
	for _, w := range writes {
		if err := s.Files.Write(w.path, w.data); err != nil && !w.optional {
			return Status{}, err
		}
	}
	s.dropOldSides(t, out)
	s.dropDead(t)
	s.followRename(id, out)
	if id == "openclaw" {
		if err := s.writeOpenClawAgents(out, p); err != nil {
			return Status{}, err
		}
	}
	if id == "omp" && s.OMPCredential != nil {
		db := filepath.Join(s.Env.Home, ".omp", "agent", "agent.db")
		if _, ok, _ := s.Files.Read(db); ok {
			data, _ := json.Marshal(map[string]string{"apiKey": p.APIKey, "baseUrl": p.BaseURL})
			_ = s.OMPCredential(db, ProviderKey, data, time.Now()) // non-critical, like the original
		}
	}
	return s.Status(id)
}

// Reset removes the router's keys from the tool's config.
func (s *Service) Reset(id string) (Status, error) {
	t, err := s.find(id)
	if err != nil {
		return Status{}, err
	}
	if id == "cowork" {
		if _, err := s.coworkReset(); err != nil {
			return Status{}, err
		}
		return s.Status(id)
	}
	path := s.path(t)
	b, exists, err := s.load(t.id, path)
	if err != nil {
		return Status{}, err
	}
	if exists {
		out, err := t.reset(b)
		if err != nil {
			return Status{}, fmt.Errorf("%w: config file is not valid: %v", shared.ErrInvalid, err)
		}
		text := strings.TrimSpace(string(out))
		d, derr := s.dirFiles()
		if t.removeEmpty && (text == "" || text == t.empty) && derr == nil {
			err = d.Remove(path) // nothing of the user's was in it
		} else {
			err = s.Files.Write(path, out)
		}
		if err != nil {
			return Status{}, err
		}
	}
	s.dropOldSides(t, b)
	s.dropDead(t)
	if id == "codex" {
		if err := s.cleanCodexAuth(context.Background(), b); err != nil {
			return Status{}, err
		}
	}
	for _, sf := range t.side {
		sp := sf.resolve(s.Env, b)
		if sp == "" {
			continue
		}
		sb, exists, err := s.Files.Read(sp)
		if err != nil || !exists || sf.reset == nil {
			continue
		}
		if data, err := sf.reset(sb); err == nil {
			if err := s.Files.Write(sp, data); err != nil && !sf.optional {
				return Status{}, err
			}
		}
	}
	return s.Status(id)
}

// maxValue only stops nonsense; the original has no limits.
const maxValue = 64 << 10

func clean(s string, max int) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) > max {
		return "", fmt.Errorf("%w: value too long", shared.ErrInvalid)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("%w: control characters are not allowed", shared.ErrInvalid)
		}
	}
	return s, nil
}

func validate(p *Params) error {
	var err error
	if p.BaseURL, err = clean(p.BaseURL, maxValue); err != nil {
		return err
	}
	u, perr := url.Parse(p.BaseURL)
	if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: baseUrl must be an http(s) URL without credentials", shared.ErrInvalid)
	}
	if p.APIKey, err = clean(p.APIKey, maxValue); err != nil {
		return err
	}
	if p.Model, err = clean(p.Model, maxValue); err != nil {
		return err
	}
	if p.SubagentModel, err = clean(p.SubagentModel, maxValue); err != nil {
		return err
	}
	for i := range p.Models {
		if p.Models[i], err = clean(p.Models[i], maxValue); err != nil {
			return err
		}
	}
	for k, v := range p.ModelMap {
		if p.ModelMap[k], err = clean(v, maxValue); err != nil {
			return err
		}
	}
	for k, v := range p.AgentModels {
		if _, err := clean(k, maxValue); err != nil {
			return err
		}
		if p.AgentModels[k], err = clean(v, maxValue); err != nil {
			return err
		}
	}
	if p.ContextWindow < 0 || p.ContextWindow > 10_000_000 {
		return fmt.Errorf("%w: contextWindow out of range", shared.ErrInvalid)
	}
	return nil
}

// readSide reads a side file, from its old place while it has no new one.
func (s *Service) readSide(sf sideFile, path string) ([]byte, bool, error) {
	b, ok, err := s.Files.Read(path)
	if err == nil && !ok && sf.oldPath != nil {
		return s.Files.Read(sf.oldPath(s.Env))
	}
	return b, ok, err
}

// dropOldSides removes side files under the 9router name, unless the config
// still uses them. What is not the router's in them stays.
func (s *Service) dropOldSides(t tool, config []byte) {
	for _, sf := range t.side {
		if sf.oldPath == nil || sf.reset == nil {
			continue
		}
		path := sf.oldPath(s.Env)
		if strings.Contains(string(config), "[providers."+legacyKey+"]") {
			continue
		}
		b, ok, err := s.Files.Read(path)
		if err != nil || !ok {
			continue
		}
		left, err := sf.reset(b)
		if err != nil {
			continue
		}
		if d, derr := s.dirFiles(); derr == nil && strings.TrimSpace(string(left)) == "" {
			_ = d.Remove(path)
		} else {
			_ = s.Files.Write(path, left)
		}
	}
}

func (sf sideFile) resolve(env Env, main []byte) string {
	if sf.pathFrom != nil {
		return sf.pathFrom(env, main)
	}
	return sf.path(env)
}
