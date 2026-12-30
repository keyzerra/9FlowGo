package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/toolbox"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

// Menu shows the terminal menus of a running 9FlowGo (9router terminalUI).
// open shows a dashboard page in the browser.
//
// uninstall, when set, takes the program off this computer and reports whether
// it is gone; the menu then ends with a *Gone. It is nil for a 9FlowGo on
// another computer. box installs coding tools; nil where that is not possible.
func Menu(ui *UI, c *Client, svc *clitools.Service, box *toolbox.Manager, back string, open func(url string) error, uninstall func() (bool, error)) error {
	m := &menu{ui: ui, c: c, svc: svc, box: box, open: open, uninstall: uninstall}
	err := m.loop(nil, "9FlowGo", back, m.header, func() ([]item, error) {
		return []item{
			{"Providers", "accounts and API keys of AI services", m.providers},
			{"API keys", "keys your tools use to reach 9FlowGo", m.keys},
			{"Combos", "several models behind one name", m.combos},
			{"CLI tools", "install coding tools and point them here", m.cliTools},
			{"Settings", "tunnel, token saver, strategies, password", m.settings},
		}, nil
	})
	if errors.Is(err, errClosed) {
		return nil
	}
	return err
}

type item struct {
	label, note string
	run         func() error
}

// Gone ends every menu: the 9FlowGo behind them has been taken away. Err is
// what went wrong on the way, if anything.
type Gone struct{ Err error }

func (g *Gone) Error() string { return "9FlowGo has been uninstalled" }

type menu struct {
	uninstall func() (bool, error)

	ui   *UI
	c    *Client
	svc  *clitools.Service
	box  *toolbox.Manager
	open func(string) error
}

// errBack also leaves a menu whose subject is gone, or a question left empty.
var errBack = ErrBack

// loop shows a menu until the user goes back. The rows are read again each
// time, so they show what the last choice changed.
func (m *menu) loop(path []string, title, back string, header func() []string, rows func() ([]item, error)) error {
	at := 0
	for {
		items, err := rows()
		if err != nil {
			return err
		}
		v := View{Title: title, Path: path, Start: at, Back: back, Tone: stateTone}
		if header != nil {
			v.Header = header()
		}
		for _, it := range items {
			v.Rows = append(v.Rows, Row{it.label, it.note})
		}
		n, err := m.ui.Choose(v)
		if err != nil {
			return err
		}
		if n < 0 {
			return nil
		}
		at = n
		m.ui.Clear()
		var gone *Gone
		switch err := items[n].run(); {
		case errors.Is(err, errClosed), errors.As(err, &gone):
			return err
		case errors.Is(err, errBack):
			if items[n].label == "Delete" {
				return nil
			}
		case err != nil:
			m.ui.Fail("%v", err)
			if err := m.ui.Pause(); err != nil {
				return err
			}
		}
	}
}

// done reports what happened and waits for the user to have read it.
func (m *menu) done(format string, args ...any) error {
	m.ui.OK(format, args...)
	return m.ui.Pause()
}

// need asks for something that must not be empty; empty goes back.
func (m *menu) need(q string) (string, error) {
	a, err := m.ui.Ask(q)
	if err == nil && a == "" {
		err = errBack
	}
	return a, err
}

func (m *menu) remove(what, path string) error {
	yes, err := m.ui.Confirm("Delete " + what + "?")
	if err != nil || !yes {
		return err
	}
	if err := m.c.Do("DELETE", path, nil, nil); err != nil {
		return err
	}
	return errBack
}

func (m *menu) header() []string {
	h := []string{"Endpoint  " + accent + m.c.Base + "/v1" + reset}
	var tun []tunnelState
	_ = m.c.Do("GET", "/api/tunnel", nil, &tun)
	for _, t := range tun {
		if t.Running && t.address() != "" {
			h = append(h, "Tunnel    "+accent+clean(t.address())+"/v1"+reset+dim+"  "+clean(t.Provider)+reset)
		}
	}
	ks, _ := m.listKeys()
	switch len(ks) {
	case 0:
		h = append(h, "API key   "+dim+"none yet"+reset)
	case 1:
		h = append(h, "API key   "+clean(ks[0].Name)+dim+"  "+mask(ks[0].Key)+reset)
	default:
		h = append(h, fmt.Sprintf("API keys  %d", len(ks)))
	}
	return h
}

type tunnelState struct {
	Provider, PublicURL, URL string
	Running                  bool
}

func (t tunnelState) address() string {
	return strings.TrimRight(firstNonEmpty(t.PublicURL, t.URL), "/")
}

// ---------------- providers ----------------

type conn struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	AuthType string `json:"authType"`
	Active   bool   `json:"isActive"`
	Status   string `json:"status"`
}

type provider struct {
	ID, Name             string
	OAuth, NoAuth        bool
	Hidden, Custom       bool
	Options              []string
	Prefix, Type, NodeID string // custom ones
}

type node struct {
	ID, Name, Prefix, BaseURL, Type string
}

func (m *menu) nodes() ([]node, error) {
	var r struct{ Nodes []node }
	err := m.c.Do("GET", "/api/provider-nodes", nil, &r)
	return r.Nodes, err
}

// names maps provider ids and prefixes to what the dashboard calls them.
func (m *menu) allProviders() ([]provider, map[string]string, error) {
	var ps []provider
	if err := m.c.Do("GET", "/api/catalog/providers", nil, &ps); err != nil {
		return nil, nil, err
	}
	ns, err := m.nodes()
	if err != nil {
		return nil, nil, err
	}
	names := map[string]string{}
	for _, p := range ps {
		names[p.ID] = p.Name
	}
	for _, n := range ns {
		names[n.Prefix], names[n.ID] = n.Name, n.Name
		ps = append(ps, provider{ID: n.ID, Name: n.Name, Prefix: n.Prefix, Custom: true})
	}
	sort.SliceStable(ps, func(i, j int) bool { return strings.ToLower(ps[i].Name) < strings.ToLower(ps[j].Name) })
	return ps, names, nil
}

func (m *menu) providers() error {
	return m.loop([]string{"9FlowGo"}, "Providers", "", nil, func() ([]item, error) {
		_, names, err := m.allProviders()
		if err != nil {
			return nil, err
		}
		var cs []conn
		if err := m.c.Do("GET", "/api/connections", nil, &cs); err != nil {
			return nil, err
		}
		sort.SliceStable(cs, func(i, j int) bool {
			return strings.ToLower(names[cs[i].Provider]) < strings.ToLower(names[cs[j].Provider])
		})
		items := []item{
			{"+ Add a connection", "", m.addConnection},
			{"+ Custom providers", "OpenAI or Anthropic compatible", m.customProviders},
		}
		for _, c := range cs {
			name := firstNonEmpty(names[c.Provider], c.Provider)
			items = append(items, item{name + " / " + c.Name, c.state(), func() error { return m.connection(c.ID, name) }})
		}
		return items, nil
	})
}

// stateTone makes accounts with a problem stand out in a list.
func stateTone(note string) string {
	switch note {
	case "active":
		return green
	case "error", "unavailable":
		return red
	}
	return ""
}

func (c conn) state() string {
	if !c.Active {
		return "off"
	}
	return firstNonEmpty(c.Status, "on")
}

func (m *menu) connection(id, provider string) error {
	return m.loop([]string{"9FlowGo", "Providers"}, provider, "", nil, func() ([]item, error) {
		var cs []conn
		if err := m.c.Do("GET", "/api/connections", nil, &cs); err != nil {
			return nil, err
		}
		for _, c := range cs {
			if c.ID != id {
				continue
			}
			path := "/api/connections/" + url.PathEscape(id)
			toggle := "Turn off"
			if !c.Active {
				toggle = "Turn on"
			}
			return []item{
				{"Test", c.state(), func() error { return m.test(id) }},
				{"Rename", c.Name, func() error {
					name, err := m.need("New name: ")
					if err != nil {
						return err
					}
					return m.c.Do("PATCH", path, map[string]any{"name": name}, nil)
				}},
				{toggle, "", func() error { return m.c.Do("PATCH", path, map[string]any{"isActive": !c.Active}, nil) }},
				{"Delete", "", func() error { return m.remove(provider+" / "+c.Name, path) }},
			}, nil
		}
		return nil, errors.New("this connection is gone")
	})
}

func (m *menu) test(id string) error {
	done := m.ui.Busy("Testing…")
	var r struct {
		Valid     bool
		Error     string
		LatencyMs int
	}
	err := m.c.Do("POST", "/api/providers/"+url.PathEscape(id)+"/test", nil, &r)
	done()
	if err != nil {
		return err
	}
	if !r.Valid {
		return errors.New(firstNonEmpty(r.Error, "the provider did not accept this connection"))
	}
	return m.done("It works (%d ms)", r.LatencyMs)
}

// needsDashboard: signing in or filling in more than a key happens there.
func (p provider) needsDashboard() bool {
	return p.OAuth || len(p.Options) > 0 || strings.HasSuffix(p.ID, "-web") || p.ID == "cursor"
}

func (m *menu) addConnection() error {
	all, _, err := m.allProviders()
	if err != nil {
		return err
	}
	var ps []provider
	v := View{Title: "Add a connection", Path: []string{"9FlowGo", "Providers"}, Filter: true}
	for _, p := range all {
		if p.Hidden || p.NoAuth {
			continue
		}
		note := "API key"
		if p.needsDashboard() {
			note = "in the dashboard"
		} else if p.Custom {
			note = "API key, custom"
		}
		ps, v.Rows = append(ps, p), append(v.Rows, Row{p.Name, note})
	}
	n, err := m.ui.Choose(v)
	if err != nil || n < 0 {
		return err
	}
	m.ui.Clear()
	return m.connect(ps[n])
}

func (m *menu) connect(p provider) error {
	if p.needsDashboard() {
		page := m.c.Base + "/dashboard/providers/" + url.PathEscape(p.ID)
		m.ui.Print("%s is connected in the dashboard:\n  %s", clean(p.Name), page)
		_ = m.open(page)
		return m.ui.Pause()
	}
	m.ui.Print("Connect %s (leave empty to go back)", clean(p.Name))
	key, err := m.ui.Secret("API key (not shown): ")
	if err != nil || key == "" {
		return err
	}
	name, err := m.ui.Ask("Name [" + clean(p.Name) + "]: ")
	if err != nil {
		return err
	}
	var r struct{ Connection conn }
	if err := m.c.Do("POST", "/api/providers", map[string]any{"provider": p.ID, "name": firstNonEmpty(name, p.Name), "apiKey": key}, &r); err != nil {
		return err
	}
	m.ui.OK("Added")
	return m.test(r.Connection.ID)
}

func (m *menu) customProviders() error {
	return m.loop([]string{"9FlowGo", "Providers"}, "Custom providers", "", nil, func() ([]item, error) {
		ns, err := m.nodes()
		if err != nil {
			return nil, err
		}
		items := []item{{"+ Add a custom provider", "", m.addNode}}
		for _, n := range ns {
			items = append(items, item{n.Name, n.Prefix + "/…  " + n.BaseURL, func() error { return m.node(n.ID) }})
		}
		return items, nil
	})
}

func (m *menu) addNode() error {
	kinds := []Row{{"OpenAI compatible, chat completions", "/chat/completions"}, {"OpenAI compatible, responses", "/responses"}, {"Anthropic compatible", "/messages"}}
	k, err := m.ui.Choose(View{Title: "Add a custom provider", Path: []string{"9FlowGo", "Providers"}, Rows: kinds})
	if err != nil || k < 0 {
		return err
	}
	m.ui.Clear()
	body := map[string]any{"type": "openai-compatible", "apiType": "chat"}
	switch k {
	case 1:
		body["apiType"] = "responses"
	case 2:
		body = map[string]any{"type": "anthropic-compatible"}
	}
	for _, q := range [][2]string{{"name", "Name: "}, {"prefix", "Prefix, used in model names (e.g. myapi): "}, {"baseUrl", "Base URL (e.g. https://api.example.com/v1): "}} {
		if body[q[0]], err = m.need(q[1]); err != nil {
			return err
		}
	}
	var r struct{ Node node }
	if err := m.c.Do("POST", "/api/provider-nodes", body, &r); err != nil {
		return err
	}
	m.ui.OK("Provider added. Now its API key.")
	return m.connect(provider{ID: r.Node.ID, Name: r.Node.Name, Custom: true})
}

func (m *menu) node(id string) error {
	path := "/api/provider-nodes/" + url.PathEscape(id)
	return m.loop([]string{"9FlowGo", "Providers"}, "Custom provider", "", nil, func() ([]item, error) {
		ns, err := m.nodes()
		if err != nil {
			return nil, err
		}
		for _, n := range ns {
			if n.ID != id {
				continue
			}
			edit := func(label, field, now string) item {
				return item{label, now, func() error {
					v, err := m.need(label + ": ")
					if err != nil {
						return err
					}
					body := map[string]any{"name": n.Name, "prefix": n.Prefix, "baseUrl": n.BaseURL}
					body[field] = v
					return m.c.Do("PUT", path, body, nil)
				}}
			}
			return []item{
				edit("Name", "name", n.Name), edit("Prefix", "prefix", n.Prefix), edit("Base URL", "baseUrl", n.BaseURL),
				{"+ Add an API key", "", func() error { return m.connect(provider{ID: n.ID, Name: n.Name, Custom: true}) }},
				{"Delete", "with all its connections", func() error { return m.remove(n.Name+" and all its connections", path) }},
			}, nil
		}
		return nil, errors.New("this provider is gone")
	})
}

// ---------------- API keys ----------------

type apiKey struct {
	ID, Key, Name string
	Active        bool `json:"isActive"`
}

func (m *menu) listKeys() ([]apiKey, error) {
	var r struct{ Keys []apiKey }
	err := m.c.Do("GET", "/api/keys", nil, &r)
	return r.Keys, err
}

func (m *menu) keys() error {
	return m.loop([]string{"9FlowGo"}, "API keys", "", nil, func() ([]item, error) {
		ks, err := m.listKeys()
		if err != nil {
			return nil, err
		}
		items := []item{{"+ Create a key", "", func() error { _, err := m.createKey(); return err }}}
		for _, k := range ks {
			items = append(items, item{k.Name, k.note(), func() error { return m.key(k.ID) }})
		}
		return items, nil
	})
}

func (k apiKey) note() string {
	if !k.Active {
		return mask(k.Key) + "  off"
	}
	return mask(k.Key)
}

func (m *menu) createKey() (apiKey, error) {
	name, err := m.need("Name of the new key (e.g. laptop): ")
	if err != nil {
		return apiKey{}, err
	}
	var k apiKey
	if err := m.c.Do("POST", "/api/keys", map[string]any{"name": name}, &k); err != nil {
		return k, err
	}
	m.ui.OK("Key created")
	return k, m.showKey(k.Key)
}

func (m *menu) showKey(key string) error {
	m.ui.Print("\n  %s\n", clean(key))
	if m.ui.tty && copyText(key) {
		m.ui.OK("Copied to the clipboard")
	}
	return m.ui.Pause()
}

func (m *menu) key(id string) error {
	path := "/api/keys/" + url.PathEscape(id)
	return m.loop([]string{"9FlowGo"}, "API key", "", nil, func() ([]item, error) {
		ks, err := m.listKeys()
		if err != nil {
			return nil, err
		}
		for _, k := range ks {
			if k.ID != id {
				continue
			}
			toggle := "Turn off"
			if !k.Active {
				toggle = "Turn on"
			}
			return []item{
				{"Show and copy", k.note(), func() error { return m.showKey(k.Key) }},
				{"Rename", k.Name, func() error {
					name, err := m.need("New name: ")
					if err != nil {
						return err
					}
					return m.c.Do("PUT", path, map[string]any{"name": name}, nil)
				}},
				{toggle, "", func() error { return m.c.Do("PUT", path, map[string]any{"isActive": !k.Active}, nil) }},
				{"Delete", "tools that use it stop working", func() error { return m.remove("the key "+k.Name, path) }},
			}, nil
		}
		return nil, errors.New("this key is gone")
	})
}

// pickKey returns a usable key for a tool, made on the spot if there is none.
func (m *menu) pickKey(path ...string) (string, error) {
	all, err := m.listKeys()
	if err != nil {
		return "", err
	}
	var ks []apiKey
	v := View{Title: "Which API key?", Path: path}
	for _, k := range all {
		if k.Active {
			ks, v.Rows = append(ks, k), append(v.Rows, Row{k.Name, mask(k.Key)})
		}
	}
	switch len(ks) {
	case 0:
		m.ui.Warn("There is no API key yet.")
		k, err := m.createKey()
		return k.Key, err
	case 1:
		return ks[0].Key, nil
	}
	n, err := m.ui.Choose(v)
	if err != nil {
		return "", err
	}
	if n < 0 {
		return "", errBack
	}
	return ks[n].Key, nil
}

// ---------------- combos ----------------

type comboRow struct {
	ID, Name, Strategy string
	Models             []string
}

var strategies = []Row{
	{"fallback", "the next model when one fails"},
	{"round-robin", "models take turns"},
	{"fastest", "the model that answers fastest"},
	{"smart", "a router model picks per request"},
	{"fusion", "all answer, a judge combines"},
}

func (m *menu) combos() error {
	return m.loop([]string{"9FlowGo"}, "Combos", "", nil, func() ([]item, error) {
		var r struct{ Combos []comboRow }
		if err := m.c.Do("GET", "/api/combos", nil, &r); err != nil {
			return nil, err
		}
		items := []item{{"+ Create a combo", "", m.createCombo}}
		for _, c := range r.Combos {
			items = append(items, item{c.Name, c.note(), func() error { return m.combo(c.ID) }})
		}
		return items, nil
	})
}

func (c comboRow) note() string {
	return firstNonEmpty(c.Strategy, "default") + "  " + strings.Join(c.Models, ", ")
}

func (m *menu) createCombo() error {
	name, err := m.need("Name of the combo (letters, numbers, - _ .): ")
	if err != nil {
		return err
	}
	models, err := m.pickModels(nil)
	if err != nil {
		return err
	}
	if len(models) == 0 {
		return errBack
	}
	if err := m.c.Do("POST", "/api/combos", map[string]any{"name": name, "models": models}, nil); err != nil {
		return err
	}
	m.ui.Clear()
	return m.done("Combo created. Use %q as the model name.", name)
}

func (m *menu) combo(id string) error {
	path := "/api/combos/" + url.PathEscape(id)
	put := func(k string, v any) error { return m.c.Do("PUT", path, map[string]any{k: v}, nil) }
	return m.loop([]string{"9FlowGo"}, "Combo", "", nil, func() ([]item, error) {
		var c comboRow
		if err := m.c.Do("GET", path, nil, &c); err != nil {
			return nil, err
		}
		return []item{
			{"Rename", c.Name, func() error {
				name, err := m.need("New name: ")
				if err != nil {
					return err
				}
				return put("name", name)
			}},
			{"Models", strings.Join(c.Models, ", "), func() error {
				models, err := m.pickModels(c.Models)
				if err != nil || len(models) == 0 {
					return err
				}
				return put("models", models)
			}},
			{"Strategy", firstNonEmpty(c.Strategy, "default"), func() error {
				n, err := m.ui.Choose(View{Title: "Strategy", Path: []string{"9FlowGo", "Combos"}, Rows: strategies})
				if err != nil || n < 0 {
					return err
				}
				return put("strategy", strategies[n].Label)
			}},
			{"Delete", "", func() error { return m.remove("the combo "+c.Name, path) }},
		}, nil
	})
}

func (m *menu) models() ([]Row, error) {
	var r struct {
		Data []struct{ ID string }
	}
	done := m.ui.Busy("Loading models…")
	open := &Client{Base: m.c.Base, HTTP: m.c.HTTP} // the token is no API key
	err := open.Do("GET", "/v1/models", nil, &r)
	done()
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(r.Data))
	for _, d := range r.Data {
		rows = append(rows, Row{Label: d.ID})
	}
	if len(rows) == 0 {
		return nil, errors.New("no models yet: connect a provider first")
	}
	return rows, nil
}

// pickModels edits the ordered list of models of a combo. An empty result
// means the user left without saving.
func (m *menu) pickModels(list []string) ([]string, error) {
	all, err := m.models()
	if err != nil {
		return nil, err
	}
	list = append([]string{}, list...)
	for at := 0; ; {
		v := View{Title: "Models of the combo", Path: []string{"9FlowGo", "Combos"}, Start: at, Back: "cancel",
			Header: []string{dim + "Tried from top to bottom. Choose a model to remove it." + reset},
			Rows:   []Row{{Label: "+ Add a model"}}}
		if len(list) > 0 {
			v.Rows = append(v.Rows, Row{Label: "Save"})
		}
		first := len(v.Rows)
		for i, id := range list {
			v.Rows = append(v.Rows, Row{Label: fmt.Sprintf("%d. %s", i+1, id)})
		}
		n, err := m.ui.Choose(v)
		if err != nil || n < 0 {
			return nil, err
		}
		switch {
		case n == 0:
			k, err := m.ui.Choose(View{Title: "Add a model", Path: v.Path, Rows: all, Filter: true})
			if err != nil {
				return nil, err
			}
			if k >= 0 {
				list = append(list, all[k].Label)
				at = 1
			}
		case n < first:
			return list, nil
		default:
			list = append(list[:n-first], list[n-first+1:]...)
			at = 0
		}
	}
}

// ---------------- CLI tools (local files) ----------------

func (m *menu) cliTools() error {
	return m.loop([]string{"9FlowGo"}, "CLI tools", "", nil, func() ([]item, error) {
		var items []item
		known := map[string]bool{}
		for _, st := range m.svc.All() {
			known[st.ID] = true
			note := "not found on this computer"
			if m.box != nil && toolbox.Name(st.ID) != "" {
				t := m.box.Tool(st.ID)
				st.Installed = st.Installed || t.Installed
				note = toolNote(t)
			}
			switch {
			case st.Error != "":
				note = st.Error
			case st.Configured:
				note = strings.TrimSpace("uses 9FlowGo  " + firstNonEmpty(st.Model, strings.Join(st.Models, ", ")))
			case st.Installed:
				note = "found, not set up"
			}
			items = append(items, item{st.Name, note, func() error { return m.tool(st.ID, st.Name) }})
		}
		if m.box != nil { // those that need no settings from here
			for _, id := range byName() {
				if name := toolbox.Name(id); !known[id] {
					items = append(items, item{name, toolNote(m.box.Tool(id)), func() error { return m.boxTool(id, name) }})
				}
			}
		}
		return items, nil
	})
}

func (m *menu) tool(id, name string) error {
	var header func() []string
	if m.box != nil && toolbox.Name(id) != "" {
		header = func() []string { return toolHeader(m.box.Tool(id)) }
	}
	return m.loop([]string{"9FlowGo", "CLI tools"}, name, "", header, func() ([]item, error) {
		st, err := m.svc.Status(id)
		if err != nil {
			return nil, err
		}
		var first, last []item
		if header != nil {
			if last = m.toolActions(id, name); !m.box.Tool(id).Installed {
				first, last = last, nil // nothing to set up before it is here
			}
		}
		return append(append(first, []item{
			{"Set up", st.ConfigPath, func() error { return m.setUp(id, name) }},
			{"Undo", "take the 9FlowGo settings out again", func() error {
				yes, err := m.ui.Confirm("Remove the 9FlowGo settings from " + name + "?")
				if err != nil || !yes {
					return err
				}
				if _, err := m.svc.Reset(id); err != nil {
					return err
				}
				return m.done("Removed")
			}},
		}...), last...), nil
	})
}

func (m *menu) setUp(id, name string) error {
	key, err := m.pickKey("9FlowGo", "CLI tools", name)
	if err != nil {
		return err
	}
	rows, err := m.models()
	if err != nil {
		return err
	}
	n, err := m.ui.Choose(View{Title: "Which model?", Path: []string{"9FlowGo", "CLI tools", name}, Rows: rows, Filter: true})
	if err != nil || n < 0 {
		return err
	}
	m.ui.Clear()
	model := rows[n].Label
	st, err := m.svc.Apply(context.Background(), id, toolParams(id, m.c.Base+"/v1", key, model))
	if err != nil {
		return err
	}
	return m.done("%s now uses %s (%s)", name, model, st.ConfigPath)
}

// ---------------- settings ----------------

func (m *menu) settings() error {
	return m.loop([]string{"9FlowGo"}, "Settings", "", nil, func() ([]item, error) {
		var s map[string]any
		if err := m.c.Do("GET", "/api/settings", nil, &s); err != nil {
			return nil, err
		}
		patch := func(k string, v any) error { return m.c.Do("PATCH", "/api/settings", map[string]any{k: v}, nil) }
		toggle := func(label, k string) item {
			on, _ := s[k].(bool)
			return item{label, onOff(on), func() error { return patch(k, !on) }}
		}
		pick := func(label, k string, rows []Row) item {
			now, _ := s[k].(string)
			return item{label, now, func() error {
				n, err := m.ui.Choose(View{Title: label, Path: []string{"9FlowGo", "Settings"}, Rows: rows})
				if err != nil || n < 0 {
					return err
				}
				return patch(k, rows[n].Label)
			}}
		}
		items := []item{m.tunnel(),
			toggle("Require an API key", "requireApiKey"),
			toggle("Token Saver", "rtkEnabled"),
			toggle("Headroom", "headroomEnabled"),
			pick("Account strategy", "fallbackStrategy", []Row{{"fill-first", "one account until it is used up"}, {"round-robin", "accounts take turns"}}),
			pick("Combo strategy", "comboStrategy", strategies[:2]),
			{"Reset the dashboard password", "back to the first one", func() error {
				yes, err := m.ui.Confirm("Reset the dashboard password? Everyone is signed out.")
				if err != nil || !yes {
					return err
				}
				if err := m.c.Do("POST", "/api/auth/reset-password", nil, nil); err != nil {
					return err
				}
				return m.done("The first password works again. Change it in the dashboard.")
			}},
		}
		if mode, _ := s["authMode"].(string); mode != "" && mode != "password" {
			items = append(items, item{"Sign in with the password again", mode + " now", func() error {
				yes, err := m.ui.Confirm("Turn single sign-on off?")
				if err != nil || !yes {
					return err
				}
				return patch("authMode", "password")
			}})
		}
		if m.uninstall != nil {
			items = append(items, item{"Uninstall 9FlowGo", "asks before anything is removed", func() error {
				gone, err := m.uninstall()
				if gone {
					return &Gone{err}
				}
				return err
			}})
		}
		return items, nil
	})
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (m *menu) tunnel() item {
	var ts []tunnelState
	_ = m.c.Do("GET", "/api/tunnel", nil, &ts)
	for _, t := range ts {
		if t.Provider == "cloudflare" && t.Running {
			return item{"Tunnel", "on  " + t.address(), func() error {
				if err := m.c.Do("POST", "/api/tunnel/disable", nil, nil); err != nil {
					return err
				}
				return m.done("Tunnel closed")
			}}
		}
	}
	return item{"Tunnel", "off", func() error {
		yes, err := m.ui.Confirm("Open a Cloudflare tunnel? 9FlowGo can then be reached from the internet.")
		if err != nil || !yes {
			return err
		}
		done := m.ui.Busy("Opening the tunnel… (this can take a minute the first time)")
		var r struct{ PublicURL, TunnelURL string }
		err = m.c.Do("POST", "/api/tunnel/enable", nil, &r)
		done()
		if err != nil {
			return err
		}
		return m.done("Tunnel open: %s", firstNonEmpty(r.PublicURL, r.TunnelURL))
	}}
}
