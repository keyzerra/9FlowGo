package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/inbound/cli"
	"github.com/keyzerra/9FlowGo/internal/adapter/inbound/tray"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
	"github.com/keyzerra/9FlowGo/internal/application/doctor"
)

// launch is what `9flow-go` does in a terminal (9router cli.js): it starts the
// gateway, or finds the one that runs, and offers the dashboard, the terminal
// menus and the system tray.
func launch(cfg config, svc *clitools.Service) error {
	ui := cli.NewUI()
	l := &launcher{cfg: cfg, ui: ui, svc: svc, base: localURL(cfg.Addr), token: cfg.AdminToken, updated: os.Getenv(cli.UpdatedFrom)}
	ui.Begin()
	_ = os.Unsetenv(cli.UpdatedFrom) // not for the gateway, nor for the next update
	switch found, busy := probe(cfg.Addr, l.base); {
	case found:
		l.attached = true
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		go func() { <-stop; ui.Restore(); os.Exit(130) }()
		ui.Welcome("9FlowGo "+version, "")()
	case busy:
		return fmt.Errorf("%s is used by another program; choose another port: 9flow-go --port 20129", cfg.Addr)
	default:
		welcome := func() func() { return ui.Welcome("9FlowGo "+version, "Starting…") }
		if l.updated != "" { // the logo goes on where the old version left it
			welcome = func() func() { return ui.Splash(cli.View{Title: "9FlowGo " + version, Busy: "Starting…"}) }
		}
		done := welcome()
		err := l.start()
		if err != nil {
			done()
			return err
		}
		l.look()
		done()
		return l.menu()
	}
	l.look()
	return l.menu()
}

// look asks for a newer version. The menu waits for the answer a moment only.
func (l *launcher) look() {
	l.news = make(chan cli.Version, 1)
	go l.ask(l.token, nil)
	if l.attached {
		return // most likely needs a sign-in first: see client
	}
	select {
	case l.next = <-l.news:
	case <-time.After(1500 * time.Millisecond):
	}
}

func (l *launcher) ask(token string, c *cli.Client) {
	if c == nil {
		var err error
		if c, err = cli.NewClient(l.base, token); err != nil {
			return
		}
	}
	var v cli.Version
	if c.Do("GET", "/api/version", nil, &v) == nil {
		select {
		case l.news <- v:
		default:
		}
	}
}

type launcher struct {
	cfg      config
	ui       *cli.UI
	svc      *clitools.Service
	base     string
	token    string
	attached bool // somebody else started the gateway
	signedIn *cli.Client

	child *exec.Cmd
	ended chan struct{}
	quiet atomic.Bool // the end of the child is wanted
	log   tail

	updated string // the version this one has just replaced

	news chan cli.Version // the answer of the update check, once
	next cli.Version
}

func (l *launcher) start() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if l.token == "" { // known to this process and the gateway only
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		l.token = hex.EncodeToString(b)
	}
	c := exec.Command(exe, "serve")
	c.Env = append(os.Environ(), "ADMIN_TOKEN="+l.token)
	c.Stdout, c.Stderr = &l.log, &l.log
	ownGroup(c) // Ctrl+C reaches the menu, which ends the gateway
	if err := c.Start(); err != nil {
		return err
	}
	l.child, l.ended = c, make(chan struct{})
	go func() {
		_ = c.Wait()
		close(l.ended)
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-stop
		l.exit(130)
	}()
	l.ui.Interrupt = func() { l.exit(130) }

	if err := waitReady(l.base, l.ended); err != nil {
		l.stop()
		return fmt.Errorf("the gateway did not start: %w\n%s", err, l.log.String())
	}
	go func() {
		<-l.ended
		if l.quiet.Load() {
			return
		}
		l.ui.Restore()
		if c.ProcessState.Success() { // ended from the dashboard
			fmt.Print("\n\n9FlowGo was stopped.\n")
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "\n\n9FlowGo ended unexpectedly (%s). Its last messages:\n%s\n", c.ProcessState, l.log.String())
		os.Exit(1)
	}()
	return nil
}

// stop ends the gateway this process started.
func (l *launcher) stop() {
	if l.child == nil {
		return
	}
	l.quiet.Store(true)
	if l.child.Process.Signal(syscall.SIGTERM) != nil { // Windows has no such signal
		_ = l.shutdown()
	}
	select {
	case <-l.ended:
	case <-time.After(10 * time.Second):
		_ = l.child.Process.Kill()
		<-l.ended
	}
	l.child = nil
}

func (l *launcher) exit(code int) {
	l.ui.Restore()
	l.ui.Farewell("Stopping 9FlowGo…", "9FlowGo has been stopped", l.stop)
	os.Exit(code)
}

func (l *launcher) shutdown() error {
	if r, ok := readRunFile(l.cfg.DataDir); ok && localURL(r.Addr) == l.base {
		if err := stopRunning(r); err == nil {
			return nil
		}
	}
	c, err := l.client()
	if err != nil {
		return err
	}
	return c.Do("POST", "/api/version/shutdown", nil, nil)
}

// client is signed in; the password is asked for once at most.
func (l *launcher) client() (*cli.Client, error) {
	if l.signedIn != nil {
		return l.signedIn, nil
	}
	c, err := cli.NewClient(l.base, l.token)
	if err != nil {
		return nil, err
	}
	if err := c.SignIn(l.ui, os.Getenv("ROUTER_PASSWORD")); err != nil {
		return nil, err
	}
	l.signedIn = c
	if l.attached {
		go l.ask("", c)
	}
	return c, nil
}

const (
	openChoice = iota
	menuChoice
	toolsChoice
	doctorChoice
	hideChoice
	stopChoice
	updateChoice
)

func (l *launcher) menu() error {
	last := -1 // the choice made before, which stays selected
	for {
		select {
		case l.next = <-l.news:
		default:
		}
		v := cli.View{Title: "9FlowGo " + version, Header: l.header(), Back: "exit", Rows: []cli.Row{
			{Label: "Open the dashboard", Note: "in the browser"},
			{Label: "Terminal menu", Note: "providers, API keys, combos, CLI tools, settings"},
		}}
		choices := []int{openChoice, menuChoice}
		if terminalTools(l.cfg.DataDir) != nil {
			v.Rows = append(v.Rows, cli.Row{Label: "Coding tools", Note: "install, update or remove Claude Code, Codex and others"})
			choices = append(choices, toolsChoice)
		}
		v.Rows = append(v.Rows, cli.Row{Label: "Check for problems", Note: "accounts, combos, coding tools and the connection"})
		choices = append(choices, doctorChoice)
		if l.attached {
			v.Back = "leave"
			v.Rows = append(v.Rows, cli.Row{Label: "Stop 9FlowGo"}, cli.Row{Label: "Leave", Note: "9FlowGo keeps running"})
			choices = append(choices, stopChoice)
		} else {
			hide := cli.Row{Label: "Hide to the system tray", Note: "keeps running when this terminal is closed"}
			if !tray.Supported {
				hide.Label = "Run in the background"
			}
			v.Rows = append(v.Rows, hide, cli.Row{Label: "Exit", Note: "stops 9FlowGo"})
			choices = append(choices, hideChoice)
		}
		if l.next.HasUpdate {
			v.Rows = append([]cli.Row{{Label: "Update to " + strings.TrimPrefix(l.next.LatestVersion, "v"), Note: "you have " + l.next.CurrentVersion}}, v.Rows...)
			choices = append([]int{updateChoice}, choices...)
		}
		v.Start = max(0, slices.Index(choices, last))
		n, err := l.ui.Choose(v)
		if err != nil || n < 0 || n >= len(choices) {
			if l.attached && err == nil {
				l.ui.SeeYou("9FlowGo keeps running at " + l.base)
			} else if l.attached { // the terminal is gone
				l.ui.Clear()
			} else {
				l.ui.Farewell("Stopping 9FlowGo…", "9FlowGo has been stopped", l.stop)
			}
			return nil
		}
		last = choices[n]
		l.ui.Clear()
		switch choices[n] {
		case openChoice:
			l.ui.Print("Dashboard: %s/dashboard\n", l.base)
			if err := tray.OpenBrowser(l.base + "/dashboard"); err != nil {
				l.ui.Warn("No browser could be opened. Copy the address above.")
			} else {
				l.ui.OK("Your browser opens it")
			}
			err = l.ui.Pause()
		case menuChoice:
			err = l.terminalMenu()
			var gone *cli.Gone
			if errors.As(err, &gone) {
				return gone.Err
			}
		case toolsChoice:
			err = cli.ToolsMenu(l.ui, terminalTools(l.cfg.DataDir), l.svc, "back")
		case doctorChoice:
			l.ui.Page("Check for problems")
			done := l.ui.Busy("Looking…")
			found := doctor.Examine(gatherFacts(l.cfg, l.svc, true))
			done()
			cli.Findings(l.ui, found)
			err = l.ui.Pause()
		case hideChoice:
			return l.hide()
		case updateChoice:
			err = l.update()
		case stopChoice:
			if err = l.shutdown(); err == nil {
				l.ui.Farewell("Stopping 9FlowGo…", "9FlowGo has been stopped", func() {})
				return nil
			}
		}
		if err != nil && !errors.Is(err, cli.ErrBack) {
			l.ui.Fail("%v", err)
			if l.ui.Pause() != nil {
				l.stop()
				return nil
			}
		}
	}
}

func (l *launcher) header() []string {
	h := []string{"Server    " + l.base}
	if l.updated != "" {
		h = append(h, "Updated   from "+l.updated)
	}
	if l.attached {
		h = append(h, "Status    already running, started elsewhere")
	}
	if host, _, _ := net.SplitHostPort(l.cfg.Addr); !l.attached && (host == "" || host == "0.0.0.0" || host == "::") {
		h = append(h, "Network   other computers in your network can reach it")
	}
	var st struct{ UsingDefaultPassword bool }
	if getJSON(l.base+"/api/auth/status", &st) == nil && st.UsingDefaultPassword {
		pw := "123456"
		if l.attached || os.Getenv("INITIAL_PASSWORD") != "" {
			pw = "still the first one"
		}
		h = append(h, "Password  "+pw+", change it in the dashboard's Settings")
	}
	return h
}

func (l *launcher) terminalMenu() error {
	c, err := l.client()
	if err != nil {
		return err
	}
	return cli.Menu(l.ui, c, l.svc, terminalTools(l.cfg.DataDir), "back", tray.OpenBrowser, l.uninstall)
}

// uninstall runs from the menu. A gateway of its own is ended by this process,
// which would otherwise take its end for a crash.
func (l *launcher) uninstall() (bool, error) {
	u, err := newUninstaller(l.cfg, l.ui, l.svc)
	if err != nil {
		return false, err
	}
	if l.child != nil && u.running != nil {
		u.stop = func() error { l.stop(); return nil }
	}
	err = u.run()
	return u.gone, err
}

// update installs the new version and starts it in place of this one.
func (l *launcher) update() error {
	if !l.next.CanSelfUpdate {
		l.ui.Print("9FlowGo cannot replace its own file here. Download the new version:\n  %s", l.next.ReleasePage)
		return l.ui.Pause()
	}
	c, err := l.client()
	if err != nil {
		return err
	}
	// The own gateway ends with this process, any other restarts by itself.
	screen := l.ui.UpdateScreen(l.next.CurrentVersion, l.next.LatestVersion)
	defer screen.Close()
	v, err := c.Update(l.attached, screen.Say)
	if err != nil {
		screen.Close()
		return fmt.Errorf("the update did not work, nothing was changed: %w", err)
	}
	if v == "" {
		l.next.HasUpdate = false
		return nil
	}
	if l.attached {
		if err := waitVersion(c, v); err != nil {
			return err
		}
	}
	l.stop()
	screen.Finish()
	_ = os.Setenv(cli.UpdatedFrom, l.next.CurrentVersion)
	return replaceProcess()
}

// waitVersion waits until the restarted gateway answers with version v.
func waitVersion(c *cli.Client, v string) error {
	for range 120 {
		var now cli.Version
		if c.Do("GET", "/api/version", nil, &now) == nil && strings.TrimPrefix(now.CurrentVersion, "v") == strings.TrimPrefix(v, "v") {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("the new version is installed, but 9FlowGo did not come back; start it again")
}

// hide hands over to a gateway that does not depend on this terminal.
func (l *launcher) hide() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if auto, err := tray.NewAutostart(); err == nil && tray.Supported && !auto.Enabled() {
		yes, err := l.ui.Confirm("Also start 9FlowGo whenever you log in to this computer?")
		if err == nil && yes {
			if err := auto.Enable(); err != nil {
				l.ui.Warn("That did not work: %v", err)
			}
		}
	}
	done := l.ui.Busy("Moving to the background…")
	defer done()
	l.stop()
	mode := "tray"
	if !tray.Supported {
		mode = "serve"
	}
	c := exec.Command(exe, mode)
	c.Env = os.Environ()
	background(c)
	if err := c.Start(); err != nil {
		return err
	}
	ended := make(chan struct{})
	go func() { _ = c.Wait(); close(ended) }()
	if err := waitReady(l.base, ended); err != nil {
		return fmt.Errorf("9FlowGo did not start in the background: %w (run 9flow-go serve to see why)", err)
	}
	done()
	how := "run 9flow-go again."
	if tray.Supported {
		how = "choose Quit in the tray icon, or " + how
	}
	l.ui.OK("9FlowGo runs in the background. You can close this terminal.")
	l.ui.Print("\n  Dashboard: %s/dashboard\n  To stop it: %s", l.base, how)
	return nil
}

// localURL is where this computer reaches a gateway listening on addr.
func localURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

var probeClient = &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}

func getJSON(url string, out any) error {
	resp, err := probeClient.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

func isOurs(base string) bool {
	var h struct{ App string }
	return getJSON(base+"/health", &h) == nil && h.App == "9flow-go"
}

// probe tells whether 9FlowGo answers at base, and else whether something else
// holds the address.
func probe(addr, base string) (found, busy bool) {
	if isOurs(base) {
		return true, false
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return false, true
	}
	_ = ln.Close()
	return false, false
}

func waitReady(base string, ended <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	for {
		if isOurs(base) {
			return nil
		}
		select {
		case <-ended:
			return errors.New("it ended at once")
		case <-ctx.Done():
			return errors.New("no answer after 45 seconds")
		case <-time.After(60 * time.Millisecond):
		}
	}
}

// tail keeps the last messages of the gateway.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if n := len(t.buf) - 4096; n > 0 {
		t.buf = append([]byte{}, t.buf[n:]...)
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.buf)), "\n")
	return strings.Join(lines[max(0, len(lines)-12):], "\n")
}
