package clitools

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Hermes' auxiliary roles and speech-to-text, and one endpoint for all its
// profiles (9router cli-tools/hermes-settings: route.js, hermesYaml.js). The
// file is edited as text so comments and unknown keys survive.

var (
	yamlAux     = regexp.MustCompile(`(?m)^auxiliary:[ \t]*\r?\n((?:[ \t]+.*\r?\n?|[ \t]*\r?\n)*)`)
	yamlAuxRole = regexp.MustCompile(`(?m)^  ([A-Za-z0-9_]+):[ \t]*\r?\n((?:[ \t]{4,}.*\r?\n?|[ \t]*\r?\n)*)`)
	yamlStt     = regexp.MustCompile(`(?m)^stt:[ \t]*\r?\n((?:[ \t]+.*\r?\n?|[ \t]*\r?\n)*)`)
	yamlSttSub  = regexp.MustCompile(`(?m)^  openai:[ \t]*\r?\n((?:[ \t]{4,}.*\r?\n?|[ \t]*\r?\n)*)`)
	hermesRole  = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)
)

const hermesKeyRef = "${" + hermesKeyEnv + "}"

// replaceMatch swaps the first match of re for repl, taken literally.
func replaceMatch(doc string, re *regexp.Regexp, repl string) string {
	loc := re.FindStringIndex(doc)
	if loc == nil {
		return doc
	}
	return doc[:loc[0]] + repl + doc[loc[1]:]
}

func endLine(s string) string {
	if s != "" && !strings.HasSuffix(s, "\n") {
		return s + "\n"
	}
	return s
}

// hermesAux lists the auxiliary role blocks by role name.
func hermesAux(doc string) map[string]string {
	out := map[string]string{}
	if m := yamlAux.FindStringSubmatch(doc); m != nil {
		for _, r := range yamlAuxRole.FindAllStringSubmatch(m[1], -1) {
			out[r[1]] = r[2]
		}
	}
	return out
}

// hermesSetAux writes one auxiliary role; model "" removes it.
func hermesSetAux(doc, role, model, baseURL string) string {
	block := ""
	if model != "" {
		block = "  " + role + ":\n    provider: \"custom\"\n    model: " + yamlQuote(model) + "\n    base_url: " +
			yamlQuote(baseURL) + "\n    api_key: " + hermesKeyRef + "\n"
	}
	m := yamlAux.FindStringSubmatch(doc)
	if m == nil {
		if block == "" {
			return doc
		}
		return endLine(doc) + "auxiliary:\n" + block
	}
	body, found := m[1], false
	for _, loc := range yamlAuxRole.FindAllStringSubmatchIndex(body, -1) {
		if body[loc[2]:loc[3]] == role {
			body, found = body[:loc[0]]+block+body[loc[1]:], true
			break
		}
	}
	if !found {
		body = endLine(body) + block
	}
	if strings.TrimSpace(body) == "" {
		return replaceMatch(doc, yamlAux, "")
	}
	return replaceMatch(doc, yamlAux, "auxiliary:\n"+body)
}

type hermesSTT struct{ Enabled, Provider, Model, BaseURL, APIKey string }

func parseHermesSTT(doc string) *hermesSTT {
	m := yamlStt.FindStringSubmatch(doc)
	if m == nil {
		return nil
	}
	direct := func(key string) string {
		re := regexp.MustCompile(`(?m)^  ` + key + `:[ \t]*(\S.*)$`)
		if f := re.FindStringSubmatch(m[1]); f != nil {
			return strings.Trim(strings.TrimSpace(f[1]), `"'`)
		}
		return ""
	}
	out := &hermesSTT{Enabled: direct("enabled"), Provider: direct("provider")}
	if sub := yamlSttSub.FindStringSubmatch(m[1]); sub != nil {
		out.Model, out.BaseURL, out.APIKey = yamlField(sub[1], "model"), yamlField(sub[1], "base_url"), yamlField(sub[1], "api_key")
	}
	return out
}

// ours reports whether this router wrote the speech-to-text settings.
func (c *hermesSTT) ours() bool {
	return c != nil && c.Provider == "openai" && c.BaseURL != "" && c.APIKey == hermesKeyRef
}

// setYAMLLine sets "key: value" at an indent in a block body.
func setYAMLLine(body, indent, key, value string) string {
	re := regexp.MustCompile(`(?m)^` + indent + key + `:[^\r\n]*`)
	line := indent + key + ": " + value
	if re.MatchString(body) {
		return replaceMatch(body, re, line)
	}
	return endLine(body) + line + "\n"
}

func hermesSetSTT(doc, model, baseURL string) string {
	m := yamlStt.FindStringSubmatch(doc)
	body := ""
	if m != nil {
		body = m[1]
	}
	body = setYAMLLine(body, "  ", "enabled", "true")
	body = setYAMLLine(body, "  ", "provider", `"openai"`)
	sub := yamlSttSub.FindStringSubmatch(body)
	inner := ""
	if sub != nil {
		inner = sub[1]
	}
	inner = setYAMLLine(inner, "    ", "model", yamlQuote(model))
	inner = setYAMLLine(inner, "    ", "base_url", yamlQuote(baseURL))
	inner = setYAMLLine(inner, "    ", "api_key", hermesKeyRef)
	if sub != nil {
		body = replaceMatch(body, yamlSttSub, "  openai:\n"+inner)
	} else {
		body = endLine(body) + "  openai:\n" + inner
	}
	if m == nil {
		return endLine(doc) + "stt:\n" + body
	}
	return replaceMatch(doc, yamlStt, "stt:\n"+body)
}

// hermesDropSTT removes what hermesSetSTT writes and keeps the rest.
func hermesDropSTT(doc string) string {
	m := yamlStt.FindStringSubmatch(doc)
	if m == nil {
		return doc
	}
	body := m[1]
	for _, re := range []string{`(?m)^  enabled:[ \t]*["']?true["']?[ \t]*\r?\n?`, `(?m)^  provider:[ \t]*["']?openai["']?[ \t]*\r?\n?`} {
		body = replaceMatch(body, regexp.MustCompile(re), "")
	}
	if sub := yamlSttSub.FindStringSubmatch(body); sub != nil {
		inner := sub[1]
		for _, k := range []string{"model", "base_url", "api_key"} {
			inner = replaceMatch(inner, regexp.MustCompile(`(?m)^    `+k+`:[^\r\n]*\r?\n?`), "")
		}
		if strings.TrimSpace(inner) == "" {
			body = replaceMatch(body, yamlSttSub, "")
		} else {
			body = replaceMatch(body, yamlSttSub, "  openai:\n"+inner)
		}
	}
	if strings.TrimSpace(body) == "" {
		return replaceMatch(doc, yamlStt, "")
	}
	return replaceMatch(doc, yamlStt, "stt:\n"+body)
}

// hermesSettings is what the dashboard shows of config.yaml.
func hermesSettings(doc string) (settings map[string]any, configured, stt bool) {
	block := func(body, key string) map[string]any {
		p, u := yamlField(body, "provider"), yamlField(body, "base_url")
		configured = configured || (p == "custom" && localURL.MatchString(u))
		return map[string]any{key: orNull(yamlField(body, key)), "provider": orNull(p), "base_url": orNull(u)}
	}
	settings = map[string]any{"model": nil, "delegation": nil, "stt": nil}
	if m := yamlModelBlock.FindStringSubmatch(doc); m != nil {
		b := block(m[1], "default")
		b["api_key"] = nil
		if yamlField(m[1], "api_key") == hermesKeyRef { // a reference, never a key
			b["api_key"] = hermesKeyRef
		}
		settings["model"] = b
	}
	if m := yamlDelegation.FindStringSubmatch(doc); m != nil {
		settings["delegation"] = block(m[1], "model")
	}
	aux := map[string]any{}
	for role, body := range hermesAux(doc) {
		aux[role] = block(body, "model")
	}
	settings["auxiliary"] = aux
	if c := parseHermesSTT(doc); c != nil {
		key := orNull(c.APIKey)
		if c.APIKey != "" && c.APIKey != hermesKeyRef {
			key = mask(c.APIKey)
		}
		settings["stt"] = map[string]any{"enabled": orNull(c.Enabled), "provider": orNull(c.Provider),
			"model": orNull(c.Model), "base_url": orNull(c.BaseURL), "api_key": key}
		stt = c.ours()
	}
	return settings, configured, stt
}

// hermesProfileInfo names the profile this service targets.
func (s *Service) hermesProfileInfo() map[string]any {
	dir, name := s.Env.hermesHome(), "default"
	if s.Env.HermesHome != "" && s.Env.HermesHome != filepath.Join(s.Env.Home, ".hermes") {
		name = filepath.Base(dir)
	}
	return map[string]any{"name": name, "dir": dir, "isDefault": name == "default"}
}

func (s *Service) hermesDoc() string {
	b, _, _ := s.Files.Read(dashPath(s, "hermes"))
	return string(b)
}

// hermesResetReport tells what a reset removes and what it leaves alone.
func hermesResetReport(doc string) (removed map[string]any, kept []string) {
	kept = []string{}
	section := func(re *regexp.Regexp, name string) bool {
		m := re.FindStringSubmatch(doc)
		if m != nil && !hermesOurs(m[1]) {
			kept = append(kept, name)
		}
		return m != nil && hermesOurs(m[1])
	}
	aux := []string{}
	removed = map[string]any{"model": section(yamlModelBlock, "model"), "delegation": section(yamlDelegation, "delegation")}
	for role, body := range hermesAux(doc) {
		if hermesOurs(body) {
			aux = append(aux, role)
		}
	}
	sort.Strings(aux)
	c := parseHermesSTT(doc)
	if c != nil && (!c.ours() || parseHermesSTT(hermesDropSTT(doc)) != nil) {
		kept = append(kept, "stt")
	}
	removed["auxiliary"], removed["stt"] = aux, c.ours()
	return removed, kept
}

// HermesApplyAll points every profile that already uses this router (or has no
// model yet) at baseURL. Profiles on another provider are reported, not changed.
func (s *Service) HermesApplyAll(ctx context.Context, baseURL, apiKey, model string) (map[string]any, error) {
	profiles, err := s.HermesProfiles()
	if err != nil {
		return nil, err
	}
	results, updated := []map[string]any{}, 0
	add := func(name, status, key, value string) {
		results = append(results, map[string]any{"profile": name, "status": status, key: value})
	}
	for _, pr := range profiles {
		svc, err := s.ForHermesProfile(pr.Name)
		if err != nil {
			add(pr.Name, "failed", "reason", err.Error())
			continue
		}
		doc := svc.hermesDoc()
		p := Params{BaseURL: baseURL, APIKey: apiKey, Model: model, Aux: map[string]string{}}
		if m := yamlModelBlock.FindStringSubmatch(doc); m != nil && yamlField(m[1], "default") != "" {
			p.Model = yamlField(m[1], "default")
			if prov := yamlField(m[1], "provider"); prov != "custom" {
				if prov == "" {
					prov = "unknown"
				}
				add(pr.Name, "skipped", "reason", fmt.Sprintf("main model uses provider %q — configure this profile individually", prov))
				continue
			}
			if d := yamlDelegation.FindStringSubmatch(doc); d != nil && hermesOurs(d[1]) && yamlField(d[1], "model") != "" {
				p.SubagentModel = yamlField(d[1], "model")
			}
			for role, body := range hermesAux(doc) {
				if hermesOurs(body) && yamlField(body, "model") != "" {
					p.Aux[role] = yamlField(body, "model")
				}
			}
		}
		if p.Model == "" {
			add(pr.Name, "skipped", "reason", "no main model configured")
			continue
		}
		if _, err := svc.Apply(ctx, "hermes", p); err != nil {
			add(pr.Name, "failed", "reason", err.Error())
			continue
		}
		updated++
		add(pr.Name, "updated", "model", p.Model)
	}
	return map[string]any{"success": updated > 0, "bulk": true, "results": results, "updated": updated,
		"skipped": len(results) - updated, "message": fmt.Sprintf("Updated endpoint on %d profile(s)", updated)}, nil
}

// applyHermesExtras writes the auxiliary roles and speech-to-text of p.
func applyHermesExtras(doc string, p Params) (string, error) {
	roles := make([]string, 0, len(p.Aux))
	for r := range p.Aux {
		if !hermesRole.MatchString(r) {
			return "", fmt.Errorf("%w: invalid Hermes role %q", shared.ErrInvalid, r)
		}
		roles = append(roles, r)
	}
	sort.Strings(roles)
	for _, r := range roles {
		doc = hermesSetAux(doc, r, p.Aux[r], withV1(p.BaseURL))
	}
	switch {
	case p.STTModel == nil:
	case *p.STTModel != "":
		doc = hermesSetSTT(doc, *p.STTModel, withV1(p.BaseURL))
	case parseHermesSTT(doc).ours():
		doc = hermesDropSTT(doc)
	}
	return doc, nil
}

func resetHermesExtras(doc string) string {
	for role, body := range hermesAux(doc) {
		if hermesOurs(body) {
			doc = hermesSetAux(doc, role, "", "")
		}
	}
	if parseHermesSTT(doc).ours() {
		doc = hermesDropSTT(doc)
	}
	return doc
}
