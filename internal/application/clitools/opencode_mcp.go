package clitools

import (
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// The MCP servers of OpenCode (9FlowGo only). OpenCode merges opencode.json and
// opencode.jsonc of its global folder; those of a single project are not seen
// here.
//
// Version 1 keeps a server at mcp.<name>, version 2 at mcp.servers.<name>.
// Version 2 and 1.19 read both forms, but 1.0 calls the whole config invalid
// when it meets the new one. So a server goes to the old place, unless the
// file uses the new one already.

// OpenCodeMCP is one server as the dashboard shows it. Values of headers and
// variables may be secrets, so only their names leave the file.
type OpenCodeMCP struct {
	Name    string   `json:"name"`
	Local   bool     `json:"local"`
	URL     string   `json:"url,omitempty"`
	Command []string `json:"command,omitempty"`
	Secrets []string `json:"secrets,omitempty"`
	Enabled bool     `json:"enabled"`
	// Locked: its file has comments, which rewriting would remove.
	Locked bool   `json:"locked,omitempty"`
	File   string `json:"file"`
}

// OpenCodeMCPInput adds a server: a URL with headers, or a command line with
// variables.
type OpenCodeMCPInput struct {
	Name        string            `json:"name"`
	URL         string            `json:"url"`
	Command     string            `json:"command"`
	Headers     map[string]string `json:"headers"`
	Environment map[string]string `json:"environment"`
}

type mcpFile struct {
	path     string
	config   *object
	comments bool
}

// openCodeFiles reads the global configs. The first is where new servers go.
func (s *Service) openCodeFiles() ([]mcpFile, error) {
	first := dashPath(s, "opencode")
	var out []mcpFile
	for _, path := range []string{first, strings.TrimSuffix(first, filepath.Ext(first)) + ".jsonc"} {
		b, exists, err := s.load("opencode", path)
		if err != nil {
			return nil, err
		}
		if !exists && path != first {
			continue
		}
		plain := stripComments(b)
		o, err := parseObject(plain)
		if err != nil {
			return nil, fmt.Errorf("%w: %s is not valid JSON: %v", shared.ErrInvalid, filepath.Base(path), err)
		}
		out = append(out, mcpFile{path: path, config: o, comments: len(plain) != len(b)})
	}
	return out, nil
}

// stripComments removes // and /* */ outside of strings.
func stripComments(b []byte) []byte {
	out := make([]byte, 0, len(b))
	inString := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case inString:
			if c == '\\' && i+1 < len(b) {
				out = append(out, c)
				i++
				c = b[i]
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			if i == len(b) {
				return out
			}
			c = '\n'
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			end := strings.Index(string(b[i+2:]), "*/")
			if end < 0 {
				return out
			}
			i += end + 3
			continue
		}
		out = append(out, c)
	}
	return out
}

// newMCPForm returns mcp.servers when the config uses it. A version 1 server
// may be called "servers" itself: that one has a type.
func newMCPForm(config *object) *object {
	if mcp := config.child("mcp", false); mcp != nil {
		if servers := mcp.child("servers", false); servers != nil && servers.str("type") == "" {
			return servers
		}
	}
	return nil
}

// mcpPlaces are the objects of a config that hold servers, with whether each
// has the new form.
func mcpPlaces(config *object) map[bool]*object {
	out := map[bool]*object{}
	if mcp := config.child("mcp", false); mcp != nil {
		out[false] = mcp
	}
	if servers := newMCPForm(config); servers != nil {
		out[true] = servers
	}
	return out
}

func stringsOf(v any) (out []string) {
	list, _ := v.([]any)
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// OpenCodeMCPs lists the servers of the global config, by name.
func (s *Service) OpenCodeMCPs() ([]OpenCodeMCP, error) {
	files, err := s.openCodeFiles()
	if err != nil {
		return nil, err
	}
	found := map[string]OpenCodeMCP{}
	for _, f := range files { // the later file wins in OpenCode as well
		for _, isNew := range []bool{false, true} {
			place := mcpPlaces(f.config)[isNew]
			if place == nil {
				continue
			}
			for _, name := range place.keys {
				e := place.child(name, false)
				if e == nil || e.str("type") != "local" && e.str("type") != "remote" {
					continue
				}
				m := OpenCodeMCP{Name: name, Local: e.str("type") == "local", URL: hideQuery(e.str("url")), Enabled: true, File: f.path,
					Locked: f.comments || found[name].Locked}
				if v, ok := e.get("command"); ok {
					m.Command = stringsOf(v)
				}
				for _, k := range []string{"headers", "environment"} {
					if c := e.child(k, false); c != nil {
						m.Secrets = append(m.Secrets, c.keys...)
					}
				}
				if v, _ := e.get("enabled"); v == false {
					m.Enabled = false
				}
				if v, _ := e.get("disabled"); v == true {
					m.Enabled = false
				}
				found[name] = m
			}
		}
	}
	out := make([]OpenCodeMCP, 0, len(found))
	for _, name := range slices.Sorted(maps.Keys(found)) {
		out = append(out, found[name])
	}
	return out, nil
}

// hideQuery leaves out what may hold a key.
func hideQuery(link string) string {
	if before, _, found := strings.Cut(link, "?"); found {
		return before + "?…"
	}
	return link
}

var (
	mcpName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	hdrName = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
)

func invalidMCP(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{shared.ErrInvalid}, a...)...)
}

func mcpPairs(what string, name *regexp.Regexp, in map[string]string) (*object, error) {
	if len(in) == 0 {
		return nil, nil
	}
	o := newObject()
	for _, k := range slices.Sorted(maps.Keys(in)) {
		if !name.MatchString(k) || len(in[k]) > 8192 || strings.ContainsFunc(in[k], unicode.IsControl) {
			return nil, invalidMCP("Invalid %s %q", what, k)
		}
		o.set(k, in[k])
	}
	return o, nil
}

// entry builds the config of a new server.
func (in OpenCodeMCPInput) entry(isNew bool) (*object, error) {
	e := newObject()
	link, command := strings.TrimSpace(in.URL), strings.TrimSpace(in.Command)
	switch {
	case (link == "") == (command == ""):
		return nil, invalidMCP("Give either a URL or a command")
	case link != "":
		u, err := url.Parse(link)
		if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" || len(link) > 2048 {
			return nil, invalidMCP("The URL must start with http:// or https://")
		}
		headers, err := mcpPairs("header", hdrName, in.Headers)
		if err != nil {
			return nil, err
		}
		e.set("type", "remote")
		e.set("url", link)
		if headers != nil {
			e.set("headers", headers)
		}
	default:
		args, err := splitCommand(command)
		if err != nil {
			return nil, err
		}
		env, err := mcpPairs("variable", envName, in.Environment)
		if err != nil {
			return nil, err
		}
		list := make([]any, len(args))
		for i, a := range args {
			list[i] = a
		}
		e.set("type", "local")
		e.set("command", list)
		if env != nil {
			e.set("environment", env)
		}
	}
	if !isNew {
		e.set("enabled", true)
	}
	return e, nil
}

// splitCommand cuts a command line at spaces outside of quotes. A backslash
// stays as it is: it belongs to Windows paths.
func splitCommand(line string) ([]string, error) {
	if len(line) > 4096 || strings.ContainsFunc(line, unicode.IsControl) {
		return nil, invalidMCP("The command must be a single line")
	}
	var out []string
	var cur strings.Builder
	var quote rune
	started := false
	for _, c := range line {
		switch {
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(c)
		case c == '"' || c == '\'':
			quote, started = c, true
		case c == ' ':
			if started {
				out = append(out, cur.String())
				cur.Reset()
				started = false
			}
		default:
			cur.WriteRune(c)
			started = true
		}
	}
	if quote != 0 {
		return nil, invalidMCP("A quote in the command is not closed")
	}
	if started {
		out = append(out, cur.String())
	}
	if out[0] == "" {
		return nil, invalidMCP("The command is empty")
	}
	return out, nil
}

const errMCPComments = "%s has comments, which 9FlowGo would remove. Change it in the file itself"

// AddOpenCodeMCP adds a server. A name in use is refused.
func (s *Service) AddOpenCodeMCP(in OpenCodeMCPInput) error {
	name := strings.TrimSpace(in.Name)
	// The two words have a meaning of their own under "mcp".
	if !mcpName.MatchString(name) || name == "servers" || name == "timeout" {
		return invalidMCP("The name may have letters, numbers, - and _")
	}
	files, err := s.openCodeFiles()
	if err != nil {
		return err
	}
	for _, f := range files {
		for _, place := range mcpPlaces(f.config) {
			if _, taken := place.get(name); taken {
				return invalidMCP("This name is in use already")
			}
		}
	}
	f := files[0]
	if f.comments {
		return invalidMCP(errMCPComments, filepath.Base(f.path))
	}
	place := newMCPForm(f.config)
	e, err := in.entry(place != nil)
	if err != nil {
		return err
	}
	if place == nil {
		place = f.config.child("mcp", true)
	}
	place.set(name, e)
	return s.Files.Write(f.path, encode(f.config))
}

// SetOpenCodeMCP turns a server on or off.
func (s *Service) SetOpenCodeMCP(name string, on bool) error {
	return s.eachOpenCodeMCP(name, func(place *object, isNew bool) {
		e := place.child(name, false)
		switch {
		case e == nil:
		case !isNew:
			e.del("disabled")
			e.set("enabled", on)
		case on:
			e.del("disabled")
			e.del("enabled")
		default:
			e.del("enabled")
			e.set("disabled", true)
		}
	})
}

// RemoveOpenCodeMCP deletes a server.
func (s *Service) RemoveOpenCodeMCP(name string) error {
	return s.eachOpenCodeMCP(name, func(place *object, _ bool) { place.del(name) })
}

// eachOpenCodeMCP changes a server wherever it is written, or nowhere.
func (s *Service) eachOpenCodeMCP(name string, change func(place *object, isNew bool)) error {
	files, err := s.openCodeFiles()
	if err != nil {
		return err
	}
	var changed []mcpFile
	for _, f := range files {
		hit := false
		for isNew, place := range mcpPlaces(f.config) {
			if e := place.child(name, false); e == nil || e.str("type") == "" {
				continue
			}
			change(place, isNew)
			hit = true
		}
		if !hit {
			continue
		}
		if f.comments {
			return invalidMCP(errMCPComments, filepath.Base(f.path))
		}
		if servers := newMCPForm(f.config); servers != nil {
			delEmpty(f.config.child("mcp", false), "servers")
		}
		delEmpty(f.config, "mcp")
		changed = append(changed, f)
	}
	if len(changed) == 0 {
		return fmt.Errorf("%w: MCP %s", shared.ErrNotFound, name)
	}
	for _, f := range changed {
		if err := s.Files.Write(f.path, encode(f.config)); err != nil {
			return err
		}
	}
	return nil
}
