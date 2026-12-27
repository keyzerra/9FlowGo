package clitools

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Claude Desktop's third-party mode (9router cowork-settings/route.js). Its
// files: <3p>/configLibrary/_meta.json names the applied config,
// <3p>/configLibrary/<id>.json holds it, <3p>/config.json the skipped
// approvals and <1p>/claude_desktop_config.json the deployment mode.

func (s *Service) coworkFile(thirdParty bool, parts ...string) string {
	return filepath.Join(append([]string{s.Env.claudeDesktop(thirdParty)}, parts...)...)
}

// coworkReadDir is the config library in use: older versions of the app keep
// it in the normal data folder.
func (s *Service) coworkReadDir() string {
	for _, third := range []bool{true, false} {
		if dir := s.coworkFile(third, "configLibrary"); s.dirExists(dir) {
			return dir
		}
	}
	return s.coworkFile(true, "configLibrary")
}

// coworkApplied returns the applied config's id ("" when none) under dir.
func (s *Service) coworkApplied(dir string) string {
	if o, ok := s.readObject(filepath.Join(dir, "_meta.json")); ok && safeID.MatchString(o.str("appliedId")) {
		return o.str("appliedId")
	}
	return ""
}

func (s *Service) coworkInstalled() bool {
	dirs := []string{s.Env.claudeDesktop(true), s.Env.claudeDesktop(false)}
	if s.Env.GOOS == "darwin" {
		dirs = append(dirs, "/Applications/Claude.app", filepath.Join(s.Env.Home, "Applications", "Claude.app"))
	}
	if s.Env.GOOS == "windows" {
		dirs = append(dirs, filepath.Join(s.Env.LocalAppData, "AnthropicClaude"), `C:\Program Files\Claude`, `C:\Program Files\AnthropicClaude`)
	}
	for _, d := range dirs {
		if s.dirExists(d) {
			return true
		}
	}
	return s.Files.OnPath(coworkTool.binary)
}

// coworkStatusOf fills the short status used by the command line.
func (s *Service) coworkStatusOf(st *Status) {
	st.Installed = s.coworkInstalled()
	dir := s.coworkReadDir()
	id := s.coworkApplied(dir)
	if id == "" {
		return
	}
	o, ok := s.readObject(filepath.Join(dir, id+".json"))
	if !ok || o.str("inferenceProvider") != "gateway" {
		return
	}
	st.BaseURL, st.KeyHint = o.str("inferenceGatewayBaseUrl"), mask(o.str("inferenceGatewayApiKey"))
	st.Configured = st.BaseURL != ""
	names := func(key string) (out []string) {
		arr, _ := o.vals[key].([]any)
		for _, e := range arr {
			if m, ok := e.(*object); ok {
				out = append(out, m.str("name"))
			}
		}
		return out
	}
	st.Models, st.MCPServers = names("inferenceModels"), names("managedMcpServers")
}

type coworkResult struct {
	path         string
	bootstrapped bool // third-party mode was off before
	skipped      int
}

func (s *Service) coworkApply(ctx context.Context, p Params) (res coworkResult, err error) {
	invalid := func(err error) error { return fmt.Errorf("%w: %v", shared.ErrInvalid, err) }
	base := p.BaseURL // Claude Desktop wants the address as the user gave it
	if err := validate(&p); err != nil {
		return res, err
	}
	if p.APIKey == "" && s.DefaultKey != nil {
		p.APIKey = s.DefaultKey(ctx)
	}
	if p.APIKey == "" {
		return res, invalid(fmt.Errorf("baseUrl and apiKey are required"))
	}
	ms := models(p)
	if len(ms) == 0 {
		return res, invalid(fmt.Errorf("At least one model is required"))
	}
	servers, err := mcpEntries(p.MCPServers)
	if err != nil {
		return res, invalid(err)
	}

	desktop := s.coworkFile(false, "claude_desktop_config.json")
	if o, ok := s.readObject(desktop); !ok || o.str("deploymentMode") != "3p" {
		res.bootstrapped = true
		if err := s.editJSON("", desktop, func(o *object) { o.set("deploymentMode", "3p") }); err != nil {
			return res, err
		}
	}

	dir := s.coworkFile(true, "configLibrary")
	id := s.coworkApplied(dir)
	if id == "" {
		meta := newObject()
		if from := s.coworkReadDir(); s.coworkApplied(from) != "" {
			meta, _ = s.readObject(filepath.Join(from, "_meta.json"))
		} else {
			entry := newObject()
			entry.set("id", newUUID())
			entry.set("name", "Default")
			meta.set("appliedId", entry.str("id"))
			meta.set("entries", []any{entry})
		}
		id = meta.str("appliedId")
		if err := s.Files.Write(filepath.Join(dir, "_meta.json"), encode(meta)); err != nil {
			return res, err
		}
	}

	res.path = filepath.Join(dir, id+".json")
	err = s.editJSON("", res.path, func(o *object) {
		for _, r := range coworkRelax {
			o.set(r.key, r.val)
		}
		o.set("inferenceProvider", "gateway")
		o.set("inferenceGatewayBaseUrl", base)
		o.set("inferenceGatewayApiKey", p.APIKey)
		list := []any{}
		for _, m := range ms {
			e := newObject()
			e.set("name", m)
			list = append(list, e)
		}
		o.set("inferenceModels", list)
		if len(servers) > 0 {
			o.set("managedMcpServers", servers)
		} else {
			o.del("managedMcpServers")
		}
	})
	if err != nil {
		return res, err
	}
	res.skipped = len(servers)
	return res, s.coworkFinish(servers)
}

// coworkFinish lets the managed servers run without prompts and removes the
// local plugins that earlier versions wrote into the normal config.
func (s *Service) coworkFinish(servers []any) error {
	skip := newObject()
	for _, e := range servers {
		skip.set(e.(*object).str("name"), true)
	}
	if err := s.editJSON("", s.coworkFile(true, "config.json"), func(o *object) { o.set("operonSkipMcpApprovals", skip) }); err != nil {
		return err
	}
	path := s.coworkFile(false, "claude_desktop_config.json")
	if o, ok := s.readObject(path); !ok || o.child("mcpServers", false) == nil {
		return nil
	}
	return s.editJSON("", path, func(o *object) {
		for _, name := range coworkPlugins().localNames() {
			o.child("mcpServers", true).del(name)
		}
		delEmpty(o, "mcpServers")
	})
}

// coworkReset empties the applied config; the deployment mode is the user's
// choice and stays, as in the original. found is false without a config.
func (s *Service) coworkReset() (found bool, err error) {
	dir := s.coworkReadDir()
	id := s.coworkApplied(dir)
	if id == "" {
		return false, nil
	}
	err = s.editJSON("", filepath.Join(dir, id+".json"), func(o *object) {
		for _, k := range []string{"inferenceProvider", "inferenceGatewayBaseUrl", "inferenceGatewayApiKey", "inferenceModels", "managedMcpServers"} {
			o.del(k)
		}
		for _, r := range coworkRelax {
			o.del(r.key)
		}
	})
	if err != nil {
		return true, err
	}
	return true, s.coworkFinish(nil)
}
