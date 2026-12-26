// Package tunnel implements tunnel drivers on top of locally installed
// programs (cloudflared, tailscale) and their installers.
package tunnel

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	apptunnel "github.com/keyzerra/9FlowGo/internal/application/tunnel"
)

// ---------------- cloudflared ----------------

var quickURL = regexp.MustCompile(`https://([a-z0-9-]+)\.trycloudflare\.com`)

// ParseQuickTunnelURL extracts the quick-tunnel URL from a cloudflared log
// line ("api.trycloudflare.com" is the control endpoint, not the tunnel).
func ParseQuickTunnelURL(line string) string {
	var found string
	for _, m := range quickURL.FindAllStringSubmatch(line, -1) {
		if m[1] != "api" {
			found = m[0]
		}
	}
	return found
}

// Cloudflared runs a quick tunnel (random *.trycloudflare.com URL) or, when
// Token is set, a named tunnel whose public hostname is PublicURL. The token
// is passed through the TUNNEL_TOKEN environment variable, never argv, so it
// does not show up in the process list.
type Cloudflared struct {
	Binary    string // default "cloudflared" on PATH
	Fallback  string // used when not on PATH (e.g. DATA_DIR/bin/cloudflared)
	Token     string
	PublicURL string
	Timeout   time.Duration
	// PIDFile lets a later run end a process left behind by a crash.
	PIDFile string
	// OnURL is told when a reconnected quick tunnel got a new address, OnExit
	// when a connected tunnel ends by itself.
	OnURL  func(string)
	OnExit func()

	mu   sync.Mutex // guards the fields below; never held while waiting
	cmd  *exec.Cmd
	done chan struct{}
	stop bool // the exit is wanted
}

var _ apptunnel.Driver = (*Cloudflared)(nil)

func (c *Cloudflared) Name() string { return "cloudflare" }

func (c *Cloudflared) bin() string {
	if c.Binary != "" {
		return c.Binary
	}
	if _, err := exec.LookPath("cloudflared"); err != nil && c.Fallback != "" {
		if st, err := os.Stat(c.Fallback); err == nil && !st.IsDir() {
			return c.Fallback
		}
	}
	return "cloudflared"
}

func (c *Cloudflared) Available() bool {
	if _, err := exec.LookPath(c.bin()); err != nil {
		return false
	}
	return c.Token == "" || c.PublicURL != ""
}

func (c *Cloudflared) Running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done == nil {
		return false
	}
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// quickProtocol is the transport of quick tunnels: http2 passes networks
// that block QUIC.
func quickProtocol() string {
	for _, k := range []string{"TUNNEL_TRANSPORT_PROTOCOL", "CLOUDFLARED_PROTOCOL"} {
		switch v := strings.ToLower(strings.TrimSpace(os.Getenv(k))); v {
		case "http2", "quic", "auto":
			return v
		}
	}
	return "http2"
}

func (c *Cloudflared) Start(ctx context.Context, opts apptunnel.StartOptions) (apptunnel.StartResult, error) {
	var none apptunnel.StartResult
	c.end()
	c.endLeftover()
	// An empty config file keeps ~/.cloudflared/config.yml from interfering.
	dir, err := os.MkdirTemp("", "9flow-go-cloudflared-")
	if err != nil {
		return none, err
	}
	cfg := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(cfg, []byte("# 9flow-go quick tunnel\n"), 0o600); err != nil {
		os.RemoveAll(dir)
		return none, err
	}
	var args []string
	env := os.Environ()
	if c.Token != "" {
		args = []string{"tunnel", "--no-autoupdate", "--config", cfg, "run"}
		env = append(env, "TUNNEL_TOKEN="+c.Token)
	} else {
		args = []string{"tunnel", "--url", "http://127.0.0.1:" + strconv.Itoa(opts.Port), "--config", cfg,
			"--no-autoupdate", "--retries", "99"}
		env = append(env, "TUNNEL_TRANSPORT_PROTOCOL="+quickProtocol())
	}
	cmd := exec.Command(c.bin(), args...)
	cmd.Env, cmd.Dir = env, dir
	stderr, err := cmd.StderrPipe()
	if err != nil {
		os.RemoveAll(dir)
		return none, err
	}
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return none, fmt.Errorf("start cloudflared: %w", err)
	}
	if c.PIDFile != "" {
		_ = os.MkdirAll(filepath.Dir(c.PIDFile), 0o700)
		_ = os.WriteFile(c.PIDFile, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	}
	done, urls, tail := make(chan struct{}), make(chan string, 1), &logTail{}
	c.mu.Lock()
	c.cmd, c.done, c.stop = cmd, done, false
	c.mu.Unlock()
	connected := make(chan struct{})
	read := make(chan struct{})
	go func() {
		defer close(read)
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		last := ""
		for sc.Scan() {
			line := sc.Text()
			tail.add(line)
			u := ParseQuickTunnelURL(line)
			if c.Token != "" && strings.Contains(line, "Registered tunnel connection") {
				u = strings.TrimRight(c.PublicURL, "/")
			}
			if u == "" || u == last {
				continue
			}
			first := last == ""
			if last = u; first {
				urls <- u
			} else if c.OnURL != nil && c.Token == "" {
				c.OnURL(u)
			}
		}
		_, _ = io.Copy(io.Discard, stderr) // an overlong line must not block it
	}()
	go func() {
		<-read
		_ = cmd.Wait()
		os.RemoveAll(dir)
		if c.PIDFile != "" {
			os.Remove(c.PIDFile)
		}
		close(done)
		c.mu.Lock()
		wanted := c.stop
		c.mu.Unlock()
		select {
		case <-connected:
			if !wanted && c.OnExit != nil {
				c.OnExit()
			}
		default:
		}
	}()

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case u := <-urls:
		close(connected)
		return apptunnel.StartResult{URL: u}, nil
	case <-done:
		return none, fmt.Errorf("cloudflared exited (code %d). Common causes: outbound port 7844 blocked, or a TryCloudflare service issue. Last log: %s",
			cmd.ProcessState.ExitCode(), tail.String())
	case <-timer.C:
		c.end()
		return none, fmt.Errorf("Quick tunnel timed out. Last log: %s", tail.String())
	case <-ctx.Done():
		c.end()
		return none, ctx.Err()
	}
}

func (c *Cloudflared) Stop(context.Context) error {
	c.end()
	return nil
}

// end stops the running process and waits for it.
func (c *Cloudflared) end() {
	c.mu.Lock()
	cmd, done := c.cmd, c.done
	c.stop, c.cmd = true, nil
	c.mu.Unlock()
	if cmd == nil || done == nil {
		return
	}
	select {
	case <-done:
		return
	default:
	}
	if cmd.Process.Signal(os.Interrupt) != nil {
		_ = cmd.Process.Kill()
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

// endLeftover ends the cloudflared of an earlier run that crashed. The PID
// may belong to something else by now, so its name is checked first.
func (c *Cloudflared) endLeftover() {
	if c.PIDFile == "" || runtime.GOOS == "windows" {
		return
	}
	b, err := os.ReadFile(c.PIDFile)
	if err != nil {
		return
	}
	os.Remove(c.PIDFile)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return
	}
	out, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil || !strings.Contains(string(out), "cloudflared") {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Signal(os.Interrupt)
	}
}

// logTail keeps the last few lines of a program's output for error messages.
type logTail struct {
	mu    sync.Mutex
	lines []string
}

func (t *logTail) add(l string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(l) > 300 {
		l = l[:300]
	}
	t.lines = append(t.lines, l)
	if len(t.lines) > 5 {
		t.lines = t.lines[len(t.lines)-5:]
	}
}

func (t *logTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, " | ")
}
