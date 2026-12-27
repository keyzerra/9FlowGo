package clitools

import (
	"fmt"
	"path/filepath"
	"strings"
)

// AgentStatus is one OpenClaw agent and the model its models.json routes to.
type AgentStatus struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	AgentDir string `json:"agentDir,omitempty"`
	Model    string `json:"agentModel,omitempty"`
}

// openclawAgents lists agents.list of an openclaw.json.
func openclawAgents(b []byte) []AgentStatus {
	o, err := parseObject(b)
	if err != nil {
		return nil
	}
	ag := o.child("agents", false)
	if ag == nil {
		return nil
	}
	list, _ := ag.vals["list"].([]any)
	var out []AgentStatus
	for _, e := range list {
		a, ok := e.(*object)
		if !ok {
			continue
		}
		out = append(out, AgentStatus{ID: a.str("id"), Name: a.str("name"), AgentDir: a.str("agentDir")})
	}
	return out
}

// openclawAgentModel reads the router model of an agent's models.json
// (9router readAgentModel: the first model of the provider).
func (s *Service) openclawAgentModel(dir string) string {
	dir = s.agentDir(dir)
	if !filepath.IsAbs(dir) {
		return ""
	}
	b, ok, err := s.load("pi", filepath.Join(dir, "models.json"))
	if err != nil || !ok {
		return ""
	}
	o, err := parseObject(b)
	if err != nil {
		return ""
	}
	if pr := o.child("providers", false); pr != nil {
		if r := pr.child(ProviderKey, false); r != nil {
			if arr, _ := r.vals["models"].([]any); len(arr) > 0 {
				if m, ok := arr[0].(*object); ok {
					return m.str("id")
				}
			}
		}
	}
	return ""
}

// writeOpenClawAgents writes <agentDir>/models.json for every agent with an
// agentDir (9router openclaw-settings writeAgentModels): the agent's own
// model, else the default one.
func (s *Service) writeOpenClawAgents(settings []byte, p Params) error {
	def, err := firstModel(p)
	if err != nil {
		return err
	}
	for _, a := range openclawAgents(settings) {
		dir := s.agentDir(a.AgentDir)
		if dir == "" {
			continue
		}
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("agent %s: agentDir must be an absolute path", a.ID)
		}
		model := firstNonEmpty(p.AgentModels[a.ID], def)
		path := filepath.Join(filepath.Clean(dir), "models.json")
		b, _, err := s.load("pi", path) // same providers layout as Pi's
		if err != nil {
			return err
		}
		o, err := parseObject(b)
		if err != nil {
			o = newObject() // like the original: unreadable → start fresh
		}
		r := newObject()
		r.set("baseUrl", withV1(p.BaseURL))
		r.set("apiKey", firstNonEmpty(p.APIKey, "your_api_key"))
		r.set("api", "openai-completions")
		e := newObject()
		e.set("id", model)
		name := model
		if i := strings.LastIndex(model, "/"); i >= 0 && i < len(model)-1 {
			name = model[i+1:]
		}
		e.set("name", name)
		r.set("models", []any{e})
		o.child("providers", true).set(ProviderKey, r)
		if err := s.Files.Write(path, encode(o)); err != nil {
			return err
		}
	}
	return nil
}

// agentDir expands a leading "~/" against the user's home.
func (s *Service) agentDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if strings.HasPrefix(dir, "~/") {
		dir = filepath.Join(s.Env.Home, dir[2:])
	}
	return dir
}
