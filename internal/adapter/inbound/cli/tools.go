package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/toolbox"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

const toolsHelp = `usage: 9flow-go tools                      choose from a menu
       9flow-go tools list                 what is here, and who installed it
       9flow-go tools install <tool...>    install coding tools
       9flow-go tools update [tool...]     update them; without a name, all of them
       9flow-go tools remove <tool...>     remove the program; settings and conversations stay
              --data                       remove those as well
              --yes                        do not ask

Installs the tools of the CLI Tools page on this computer, also while 9FlowGo
is not running. A tool you installed yourself is never touched.
`

// toolSteps says what is being done with a tool.
var toolSteps = map[string]string{
	"waiting":  "Waiting for another installation…",
	"node":     "Downloading Node.js…",
	"download": "Downloading…",
	"install":  "Installing…",
	"finish":   "Finishing…",
	"remove":   "Removing…",
	"data":     "Deleting its data…",
}

// ToolsMenu installs, updates and removes coding tools, without a gateway.
func ToolsMenu(ui *UI, box *toolbox.Manager, svc *clitools.Service, back string) error {
	m := &menu{ui: ui, box: box, svc: svc}
	err := m.loop(nil, "Coding tools", back, func() []string {
		return []string{dim + "Choose a tool to install, update or remove it." + reset}
	}, m.boxItems)
	if errors.Is(err, errClosed) {
		return nil
	}
	return err
}

// boxItems are the tools that can be installed, those that are here first.
func (m *menu) boxItems() ([]item, error) {
	var here, rest []item
	for _, id := range byName() {
		t, name := m.box.Tool(id), toolbox.Name(id)
		it := item{name, toolNote(t), func() error { return m.boxTool(id, name) }}
		if t.Installed {
			here = append(here, it)
		} else {
			rest = append(rest, it)
		}
	}
	return append(here, rest...), nil
}

func (m *menu) boxTool(id, name string) error {
	return m.loop([]string{"Coding tools"}, name, "", func() []string { return toolHeader(m.box.Tool(id)) },
		func() ([]item, error) { return m.toolActions(id, name), nil })
}

func byName() []string {
	ids := toolbox.IDs()
	sort.SliceStable(ids, func(i, j int) bool {
		return strings.ToLower(toolbox.Name(ids[i])) < strings.ToLower(toolbox.Name(ids[j]))
	})
	return ids
}

func toolNote(t toolbox.Tool) string {
	switch {
	case t.Managed:
		return strings.TrimSpace("installed by 9FlowGo  " + t.Version)
	case t.Installed:
		return "installed by you"
	case t.Reason != "":
		return "not possible here: " + t.Reason
	}
	return "not installed"
}

// toolHeader is what is known about a tool, above its actions.
func toolHeader(t toolbox.Tool) []string {
	h := []string{"Status    " + clean(toolNote(t))}
	if t.Installed && len(t.Commands) > 0 {
		h = append(h, "Start     "+accent+t.Commands[0]+reset)
	}
	switch {
	case t.Managed && t.Folder != "":
		h = append(h, "Program   "+dim+clean(t.Folder)+reset)
	case t.Installed && t.Path != "":
		h = append(h, "Program   "+dim+clean(t.Path)+reset, dim+"You installed it yourself, so 9FlowGo leaves it alone."+reset)
	}
	return h
}

// toolActions are the choices for a tool in the state it is in.
func (m *menu) toolActions(id, name string) []item {
	t := m.box.Tool(id)
	switch {
	case t.Managed:
		return []item{
			{"Update", "looks for a newer version first", func() error { return m.updateTool(id, name) }},
			{"Uninstall", "asks what to remove", func() error { return m.uninstallTool(id, name) }},
		}
	case !t.Installed && t.Reason == "":
		return []item{{"Install", "from its makers, no administrator rights", func() error { return m.installTool(id, name) }}}
	}
	return nil
}

// whereItGoes tells what the dashboard tells before an installation.
func whereItGoes(t toolbox.Tool) []string {
	if t.Folder == "" {
		return nil
	}
	out := []string{"The program goes to " + t.Folder}
	if t.InOurs {
		return append(out, "This is 9FlowGo's own folder: if you remove 9FlowGo with its data, the program goes too.",
			"Its command works in every terminal, and its settings stay where its makers keep them.")
	}
	return append(out, "This is a folder of its own, outside of 9FlowGo's.")
}

func (m *menu) installTool(id, name string) error {
	t := m.box.Tool(id)
	for _, l := range whereItGoes(t) {
		m.ui.Print("%s", l)
	}
	if t.Note != "" {
		m.ui.Warn("%s", t.Note)
	}
	yes, err := m.ui.Confirm("Install " + name + "?")
	if err != nil || !yes {
		return err
	}
	if err := work(m.ui, m.box, id, "install", false); err != nil {
		return err
	}
	return m.done("%s", installedText(name, m.box.Tool(id)))
}

func installedText(name string, t toolbox.Tool) string {
	text := strings.TrimSpace(name+" "+t.Version) + " is installed."
	if len(t.Commands) > 0 {
		text += " Start it in a new terminal with: " + t.Commands[0]
	}
	return text
}

func (m *menu) updateTool(id, name string) error {
	done := m.ui.Busy("Looking for an update…")
	v, err := m.box.Latest(context.Background(), id)
	done()
	if err != nil {
		return err
	}
	q := fmt.Sprintf("Update %s from %s to %s?", name, v.Current, v.Latest)
	if !v.Newer {
		m.ui.OK("You have the newest version, %s", v.Current)
		q = "Install it again? Only needed if it does not work properly."
	}
	yes, err := m.ui.Confirm(q)
	if err != nil || !yes {
		return err
	}
	if err := work(m.ui, m.box, id, "update", false); err != nil {
		return err
	}
	return m.done("%s is at version %s", name, m.box.Tool(id).Version)
}

func (m *menu) uninstallTool(id, name string) error {
	t, data := m.box.Tool(id), false
	if t.HasData {
		n, err := m.ui.Choose(View{Title: "What to remove?", Path: []string{"Coding tools", name}, Rows: []Row{
			{"Only the program", "settings, sign-ins and conversations stay"},
			{"The program and all its data", "cannot be undone"},
		}})
		if err != nil || n < 0 {
			return err
		}
		data = n == 1
		m.ui.Page("Uninstall", "Coding tools", name)
	}
	q := "Remove " + name + "?"
	if data {
		for _, l := range dataLines(m.box, id, t) {
			m.ui.Print("%s", l)
		}
		q = "Delete " + name + " and all of this? It cannot be undone."
	}
	yes, err := m.ui.Confirm(q)
	if err != nil || !yes {
		return err
	}
	if err := removeTool(m.ui, m.box, m.svc, id, data); err != nil {
		return err
	}
	return m.done("%s has been removed", name)
}

// dataLines lists what goes together with the data of a tool.
func dataLines(box *toolbox.Manager, id string, t toolbox.Tool) []string {
	folders := box.Data(id)
	if len(folders) == 0 {
		return []string{"It has no data on this computer."}
	}
	out := []string{"This is deleted:"}
	for _, f := range folders {
		out = append(out, fmt.Sprintf("  %s  (%s)", f.Path, sizeText(f.Size)))
	}
	if t.SharedWith != "" {
		out = append(out, "Also used by "+t.SharedWith+".")
	}
	return out
}

func sizeText(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.0f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%d KB", max(1, n/1000))
}

// removeTool takes our settings out first where the tool's own settings stay.
// Those that another app reads too are left: it may go on using 9FlowGo.
func removeTool(ui *UI, box *toolbox.Manager, svc *clitools.Service, id string, data bool) error {
	if !data && box.Tool(id).SharedWith == "" {
		if err := svc.TakeOut(id); err != nil {
			ui.Warn("Its settings still have the key of 9FlowGo: %v", err)
		}
	}
	return work(ui, box, id, "uninstall", data)
}

// work does an action and shows how far it is, until it has ended.
func work(ui *UI, box *toolbox.Manager, id, action string, data bool) error {
	if err := box.Run(id, action, data); err != nil {
		return err
	}
	text := func() string {
		j := box.Tool(id).Job
		if j == nil {
			return toolSteps["finish"]
		}
		s := firstNonEmpty(toolSteps[j.Step], "Working…")
		if j.Line != "" {
			s += "  " + j.Line
		}
		return s
	}
	done := ui.BusyWith(text)
	defer done()
	for {
		switch j := box.Tool(id).Job; {
		case j == nil:
			return nil
		case !j.Running:
			return errors.New(j.Error)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Tools is `9flow-go tools` with something to do. Its output is plain text, so
// that it can be used in scripts too.
func Tools(args []string, box *toolbox.Manager, svc *clitools.Service, in io.Reader, out io.Writer, canAsk bool) error {
	f := flag.NewFlagSet("tools", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	data, yes, help := f.Bool("data", false, ""), f.Bool("yes", false, ""), false
	f.BoolVar(&help, "help", false, "")
	f.BoolVar(&help, "h", false, "")
	var words []string
	for len(args) > 0 { // options may stand anywhere
		if err := f.Parse(args); err != nil {
			return fmt.Errorf("%w (try: 9flow-go tools --help)", err)
		}
		if args = f.Args(); len(args) > 0 {
			words, args = append(words, args[0]), args[1:]
		}
	}
	if help || len(words) > 0 && words[0] == "help" {
		fmt.Fprint(out, toolsHelp)
		return nil
	}
	if len(words) == 0 {
		words = []string{"list"}
	}
	action, names := words[0], words[1:]
	if action == "uninstall" {
		action = "remove"
	}
	if *data && action != "remove" {
		return errors.New("--data belongs to remove")
	}
	ui := NewPlainUI(in, out)
	var ids []string
	for _, n := range names {
		id := toolbox.Find(n)
		if id == "" {
			return fmt.Errorf("there is no tool %q. The names are: %s", n, strings.Join(byName(), ", "))
		}
		ids = append(ids, id)
	}
	switch action {
	case "list":
		w := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
		fmt.Fprintln(w, "TOOL\tNAME\tSTATUS")
		for _, id := range byName() {
			fmt.Fprintf(w, "%s\t%s\t%s\n", id, toolbox.Name(id), toolNote(box.Tool(id)))
		}
		return w.Flush()
	case "install", "remove":
		if len(ids) == 0 {
			return fmt.Errorf("which tool? For example: 9flow-go tools %s claude", action)
		}
	case "update":
		if len(ids) == 0 {
			for _, id := range byName() {
				if box.Tool(id).Managed {
					ids = append(ids, id)
				}
			}
			if len(ids) == 0 {
				fmt.Fprintln(out, "9FlowGo has not installed any tool here.")
				return nil
			}
		}
	default:
		return fmt.Errorf("tools does not know %q (try: 9flow-go tools --help)", action)
	}
	if action == "remove" && *data && !*yes && !canAsk {
		return errors.New("there is nobody to ask here; add --yes to delete the data")
	}
	var errs []error
	for _, id := range ids {
		if err := toolCommand(ui, box, svc, action, id, *data, *yes); err != nil {
			if len(ids) == 1 {
				return err
			}
			errs = append(errs, fmt.Errorf("%s: %w", toolbox.Name(id), err))
		}
	}
	return errors.Join(errs...)
}

func toolCommand(ui *UI, box *toolbox.Manager, svc *clitools.Service, action, id string, data, yes bool) error {
	name, t := toolbox.Name(id), box.Tool(id)
	ui.Print("%s", name)
	switch action {
	case "install":
		if t.Managed {
			ui.OK("It is installed already, version %s. To update it: 9flow-go tools update %s", t.Version, id)
			return nil
		}
		if !t.Installed {
			for _, l := range whereItGoes(t) {
				ui.Print("  %s", l)
			}
			if t.Note != "" {
				ui.Print("  %s", t.Note)
			}
		}
		if err := work(ui, box, id, "install", false); err != nil {
			return err
		}
		ui.OK("%s", installedText(name, box.Tool(id)))
	case "update":
		if t.Managed { // otherwise Run says why not
			v, err := box.Latest(context.Background(), id)
			if err != nil {
				return err
			}
			if !v.Newer {
				ui.OK("You have the newest version, %s", v.Current)
				return nil
			}
			ui.Print("%s → %s", v.Current, v.Latest)
		}
		if err := work(ui, box, id, "update", false); err != nil {
			return err
		}
		ui.OK("%s is at version %s", name, box.Tool(id).Version)
	case "remove":
		if data && t.Managed {
			for _, l := range dataLines(box, id, t) {
				ui.Print("%s", l)
			}
			if !yes {
				ok, err := ui.Confirm("Delete " + name + " and all of this? It cannot be undone.")
				if err != nil || !ok {
					ui.Print("Nothing was changed.")
					return err
				}
			}
		}
		if !t.Managed && !t.Installed {
			ui.OK("It is not installed")
			return nil
		}
		if !t.Managed {
			return errors.New("you installed it yourself, so 9FlowGo leaves it alone")
		}
		if err := removeTool(ui, box, svc, id, data); err != nil {
			return err
		}
		ui.OK("%s has been removed", name)
	}
	return nil
}
