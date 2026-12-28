package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/adapter/inbound/cli"
	"github.com/keyzerra/9FlowGo/internal/adapter/inbound/tray"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/mitm"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/toolbox"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

const uninstallHelp = `usage: 9flow-go uninstall [--yes [--delete-data]]

Stops 9FlowGo, takes its settings out of the coding tools on this computer,
turns off starting at login, and removes the program. It asks before anything
happens, and whether to delete your accounts, API keys and history as well.

  --yes          do not ask; the data stays
  --delete-data  with --yes: delete the data too
`

// uninstaller holds what there is to take away.
type uninstaller struct {
	ui *cli.UI

	exe, dataDir, defaultDir string
	running                  *runFile
	port                     string
	tools                    []usedTool
	auto                     *tray.Autostart
	installed                *toolbox.Manager // the coding tools 9FlowGo installed
	other9Router             bool             // an installed 9Router may be who the tools use

	yes, deleteData bool

	stop func() error // ends the running gateway
	gone bool         // it has been stopped, there is no way back

	said    []func() // messages for the end
	failure error
}

func runUninstall(cfg config, svc *clitools.Service, args []string) error {
	f := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	f.Usage = func() { fmt.Print(uninstallHelp) }
	yes := f.Bool("yes", false, "")
	deleteData := f.Bool("delete-data", false, "")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *deleteData && !*yes {
		return errors.New("--delete-data needs --yes; without it you are asked")
	}
	if !*yes && !cli.Interactive() {
		return errors.New("there is nobody to ask here; use 9flow-go uninstall --yes")
	}
	u, err := newUninstaller(cfg, cli.NewUI(), svc)
	if err != nil {
		return err
	}
	u.yes, u.deleteData = *yes, *deleteData
	return u.run()
}

// newUninstaller looks what there is to take away.
func newUninstaller(cfg config, ui *cli.UI, svc *clitools.Service) (*uninstaller, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	u := &uninstaller{ui: ui, exe: exe, dataDir: cfg.DataDir, defaultDir: filepath.Join(home, ".9flow-go"),
		installed: toolbox.New(home, filepath.Join(cfg.DataDir, "tools"))}
	if r, ok := readRunFile(cfg.DataDir); ok && isOurs(localURL(r.Addr)) {
		u.running = &r
		u.stop = func() error { return stopRunning(r) }
	} else if isOurs(localURL(cfg.Addr)) {
		return nil, fmt.Errorf("9FlowGo is running at %s with other data. Stop it first", localURL(cfg.Addr))
	}
	addr := cfg.Addr
	if u.running != nil {
		addr = u.running.Addr
	}
	_, u.port, _ = net.SplitHostPort(addr)
	if mitm.InUse(cfg.DataDir) {
		return nil, errors.New("the MITM proxy is still on. Turn it off in the dashboard, under CLI Tools, and try again: it has changed settings of this computer that only it can undo")
	}
	u.tools = usedTools(svc, u.port)
	if a, err := tray.NewAutostart(); err == nil && a.Enabled() {
		u.auto = a
	}
	_, err = os.Stat(filepath.Join(home, ".9router"))
	u.other9Router = err == nil
	return u, nil
}

// usedTool is a tool, or one profile of it, that uses this gateway.
type usedTool struct {
	name  string
	reset func() error
}

func usedTools(svc *clitools.Service, port string) []usedTool {
	var used []usedTool
	reset := func(s *clitools.Service, id string) func() error {
		return func() error { _, err := s.Reset(id); return err }
	}
	for _, st := range ownTools(svc.All(), port) {
		used = append(used, usedTool{st.Name, reset(svc, st.ID)})
		if st.ID == "codex" {
			for _, name := range svc.OwnCodexProfiles() {
				used = append(used, usedTool{"Codex profile " + name, func() error { return svc.DeleteCodexProfile(name) }})
			}
		}
	}
	profiles, _ := svc.HermesProfiles()
	for _, p := range profiles {
		if p.IsDefault {
			continue // among the tools above
		}
		s, err := svc.ForHermesProfile(p.Name)
		if err != nil {
			continue
		}
		if st, err := s.Status("hermes"); err == nil && len(ownTools([]clitools.Status{st}, port)) == 1 {
			used = append(used, usedTool{"Hermes profile " + p.Name, reset(s, "hermes")})
		}
	}
	return used
}

// ownTools are the tools that use the gateway on this computer. One that was
// pointed at another address is somebody else's business.
func ownTools(all []clitools.Status, port string) []clitools.Status {
	var own []clitools.Status
	for _, st := range all {
		a, err := url.Parse(st.BaseURL)
		if err != nil || !st.Configured || a.Port() != port {
			continue
		}
		if ip := net.ParseIP(a.Hostname()); a.Hostname() == "localhost" || ip != nil && ip.IsLoopback() {
			own = append(own, st)
		}
	}
	return own
}

// fromSource reports whether the program lies in the folder it was built in.
func fromSource(exe string) bool {
	_, err := os.Stat(filepath.Join(filepath.Dir(exe), "go.mod"))
	return err == nil
}

func (u *uninstaller) run() error {
	err := u.questionsAndWork()
	if errors.Is(err, cli.ErrBack) { // Esc: every question comes before the work
		u.ui.Print("Nothing was changed.")
		return nil
	}
	return err
}

func (u *uninstaller) questionsAndWork() error {
	names := make([]string, len(u.tools))
	for i, st := range u.tools {
		names[i] = st.name
	}
	list := strings.Join(names, ", ")
	u.ui.Page("Uninstall 9FlowGo")
	u.ui.Print("This takes 9FlowGo off this computer:")
	if u.running != nil {
		u.ui.Print("  - stops the 9FlowGo that is running at %s", localURL(u.running.Addr))
	}
	if list != "" {
		u.ui.Print("  - takes its settings out of all coding tools that use it (%d found):\n    %s", len(names), list)
	} else {
		u.ui.Print("  - changes no coding tool, because none uses it")
	}
	if u.auto != nil {
		u.ui.Print("  - no longer starts it when you log in")
	}
	if fromSource(u.exe) {
		u.ui.Print("  - leaves %s because it was built there from the source code", u.exe)
	} else {
		u.ui.Print("  - removes %s", u.exe)
	}
	u.ui.Print("Your accounts, API keys and history stay unless you say otherwise.")
	u.ui.Print("")
	if ok, err := u.ask("Continue?"); err != nil || !ok {
		u.ui.Print("Nothing was changed.")
		return err
	}

	resetTools := len(u.tools) > 0
	if resetTools && u.other9Router {
		u.ui.Print("\n9Router is on this computer too, and may use the same address.")
		if u.yes {
			u.ui.Print("The settings of your coding tools were left alone: %s.\nUndo them in the program they belong to.", list)
			resetTools = false
		} else {
			ok, err := u.ask("Do the settings in the coding tools above belong to 9FlowGo?")
			if err != nil {
				return err
			}
			resetTools = ok
		}
	}
	deleteData, err := u.askData()
	if err != nil {
		return err
	}
	password := ""
	cert := mitm.CertTrusted(u.dataDir)
	if cert && !u.yes && mitm.NeedsPassword() {
		u.ui.Print("\n9FlowGo's certificate is still trusted on this computer.")
		if password, err = u.ui.Secret("Password of this computer (sudo), to remove it: "); err != nil {
			return err
		}
	}
	u.ui.Print("")

	// The program goes last: whatever fails before can be tried again.
	var steps []step
	if u.running != nil {
		steps = append(steps, step{"Stop the program", u.stopProgram})
	}
	if resetTools {
		steps = append(steps, step{"Free all coding tools", u.resetTools})
	}
	if u.auto != nil {
		steps = append(steps, step{"Do not start at login", func() error {
			if err := u.auto.Disable(); err != nil {
				return u.fail("Starting at login: %v", err)
			}
			u.ok("Does not start at login any more")
			return nil
		}})
	}
	if cert {
		steps = append(steps, step{"Remove the certificate", func() error { return u.removeCert(password) }})
	}
	if deleteData && u.toolsStay() {
		steps = append(steps, step{"Remove the tools it installed", func() error {
			if err := u.unlessFailed(); err != nil {
				return err
			}
			list := strings.Join(u.installed.Starters(), ", ")
			if err := u.installed.RemoveAll(); err != nil {
				return u.fail("The tools 9FlowGo installed: %v", err)
			}
			u.ok("Removed the tools 9FlowGo installed: %s", list)
			return nil
		}})
	}
	if deleteData {
		steps = append(steps, step{"Delete your data", func() error {
			if err := u.unlessFailed(); err != nil {
				return err
			}
			if err := os.RemoveAll(u.dataDir); err != nil {
				return u.fail("Your data could not be deleted: %v", err)
			}
			u.ok("Deleted %s", u.dataDir)
			return nil
		}})
	}
	if !fromSource(u.exe) {
		steps = append(steps, step{"Remove the program", u.removeProgram})
	}

	failed := u.work(steps, deleteData)
	for _, say := range u.said {
		say()
	}
	if failed != nil {
		return failed
	}
	u.ui.Print("\n9FlowGo is gone.")
	if _, err := os.Stat(u.dataDir); err == nil {
		u.ui.Print("Your data is still in %s, for the next time you install it.", u.dataDir)
	}
	return nil
}

type step struct {
	name string
	do   func() error
}

var (
	errLeft = errors.New("something is left, see above. The program and your data are still here, so that you can try again")
	errStop = errors.New("stop") // ends the work at once
)

// work does the steps behind the moving logo. What they have to say comes
// after it, so that it stays on the screen.
func (u *uninstaller) work(steps []step, deleteData bool) error {
	names := make([]string, len(steps))
	for i, s := range steps {
		names[i] = s.name
	}
	note := "Your data stays."
	if deleteData {
		note = "Your data is deleted as well."
	}
	if len(steps) == 0 {
		return nil
	}
	screen := u.ui.UninstallScreen(names, note)
	defer screen.Close()
	for i, s := range steps {
		screen.Step(i)
		if err := s.do(); errors.Is(err, errStop) {
			return u.failure
		}
	}
	if u.failure != nil {
		return u.failure
	}
	screen.Finish()
	return nil
}

// ok and fail keep a message for when the logo is gone.
func (u *uninstaller) ok(format string, args ...any) {
	u.said = append(u.said, func() { u.ui.OK(format, args...) })
}

func (u *uninstaller) fail(format string, args ...any) error {
	u.said = append(u.said, func() { u.ui.Fail(format, args...) })
	u.failure = errLeft
	return errLeft
}

// unlessFailed keeps data and program when something before went wrong.
func (u *uninstaller) unlessFailed() error {
	if u.failure != nil {
		return errStop
	}
	return nil
}

func (u *uninstaller) stopProgram() error {
	if err := u.stop(); err != nil {
		u.failure = fmt.Errorf("9FlowGo could not be stopped: %w. Nothing was removed", err)
		return errStop
	}
	u.gone = true
	u.ok("Stopped")
	return nil
}

func (u *uninstaller) resetTools() error {
	var free []string
	for _, st := range u.tools {
		if err := st.reset(); err != nil {
			_ = u.fail("%s: %v", st.name, err)
		} else {
			free = append(free, st.name)
		}
	}
	if len(free) > 0 {
		u.ok("%d of %d coding tools have their own settings back: %s", len(free), len(u.tools), strings.Join(free, ", "))
	}
	return nil
}

func (u *uninstaller) removeProgram() error {
	if err := u.unlessFailed(); err != nil {
		return err
	}
	dir := filepath.Dir(u.exe)
	if u.toolsStay() && sameDir(dir, u.installed.BinDir) {
		u.said = append(u.said, func() {
			u.ui.Print("  These tools stay, and need %s and %s: %s", dir, u.installed.Root, strings.Join(u.installed.Starters(), ", "))
		})
	} else if err := cleanPath(dir); err != nil {
		u.said = append(u.said, func() { u.ui.Warn("%s is still in your PATH: %v", dir, err) })
	}
	if err := removeProgram(u.exe); err != nil {
		u.failure = fmt.Errorf("the program could not be removed: %w. Delete %s yourself", err, u.exe)
		return errStop
	}
	u.ok("Removed %s", u.exe)
	return nil
}

func (u *uninstaller) ask(q string) (bool, error) {
	if u.yes {
		return true, nil
	}
	return u.ui.Confirm(q)
}

// askData finds out whether the data goes too. Only the folder 9FlowGo made
// for itself is ever deleted: DATA_DIR can name one with other things in it.
func (u *uninstaller) askData() (bool, error) {
	if _, err := os.Stat(filepath.Join(u.dataDir, "router.db")); err != nil {
		return false, nil
	}
	own := filepath.Clean(u.dataDir) == u.defaultDir
	if u.yes {
		if u.deleteData && !own {
			return false, fmt.Errorf("the data is in a folder of your choice, %s. Delete it yourself", u.dataDir)
		}
		return u.deleteData, nil
	}
	if !own {
		return false, nil
	}
	u.ui.Print("\nYour accounts, API keys and history are in %s (%s).", u.dataDir, folderSize(u.dataDir))
	u.ui.Print("Deleting them cannot be undone.")
	a, err := u.ui.Ask(`Type "delete" to delete them, or press Enter to keep them: `)
	return strings.EqualFold(a, "delete"), err
}

func (u *uninstaller) removeCert(password string) error {
	if u.yes {
		return u.fail("This computer still trusts 9FlowGo's certificate. Remove it in the dashboard, under CLI Tools")
	}
	if err := mitm.RemoveCert(u.dataDir, password); err != nil {
		return u.fail("Certificate: %v", err)
	}
	u.ok("Certificate removed")
	return nil
}

func folderSize(dir string) string {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if i, err := d.Info(); err == nil {
				n += i.Size()
			}
		}
		return nil
	})
	return fmt.Sprintf("%.1f MB", float64(n)/1e6)
}

// pathMark is the line install.sh writes above its own in a shell's settings.
const pathMark = "# added by the 9FlowGo installer"

// withoutMark takes the installer's lines out of a shell's settings: the mark,
// the line below, and the empty line above. ok is false when there are none,
// or when the line below is not about dir.
func withoutMark(text, dir string) (_ string, ok bool) {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if l != pathMark || i+1 >= len(lines) || !strings.Contains(lines[i+1], `"`+dir) {
			continue
		}
		from := i
		if i > 0 && lines[i-1] == "" {
			from--
		}
		return strings.Join(append(append([]string{}, lines[:from]...), lines[i+2:]...), "\n"), true
	}
	return text, false
}

// toolsStay reports coding tools that 9FlowGo installed and that are still there.
func (u *uninstaller) toolsStay() bool {
	return u.installed != nil && len(u.installed.Starters()) > 0
}

func sameDir(a, b string) bool {
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}
