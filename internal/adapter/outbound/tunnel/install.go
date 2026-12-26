package tunnel

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	apptunnel "github.com/keyzerra/9FlowGo/internal/application/tunnel"
)

// ---------------- cloudflared download ----------------

// CloudflaredInstaller downloads the latest cloudflared release into Dir.
// The asset's SHA-256 is taken from the GitHub release API ("digest") and
// verified before the binary is moved into place; a release without a
// digest is refused rather than trusted.
type CloudflaredInstaller struct {
	Dir        string // e.g. DATA_DIR/bin
	HTTP       *http.Client
	ReleaseAPI string // default GitHub API URL for cloudflare/cloudflared latest
	GOOS, Arch string // default runtime values
	// AllowedHosts are the hosts downloads may come from (redirects included).
	AllowedHosts []string

	percent atomic.Int32
	active  atomic.Bool
}

var _ apptunnel.Downloader = (*CloudflaredInstaller)(nil)

// Download reports a running download and its progress in percent.
func (c *CloudflaredInstaller) Download() (bool, int) { return c.active.Load(), int(c.percent.Load()) }

// countingReader keeps the percentage up to date.
type countingReader struct {
	r           io.Reader
	done, total int64
	percent     *atomic.Int32
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.done += int64(n); c.total > 0 {
		c.percent.Store(int32(c.done * 100 / c.total))
	}
	return n, err
}

func (c *CloudflaredInstaller) goos() string {
	if c.GOOS != "" {
		return c.GOOS
	}
	return runtime.GOOS
}

func (c *CloudflaredInstaller) arch() string {
	if c.Arch != "" {
		return c.Arch
	}
	return runtime.GOARCH
}

// assetName mirrors the original's platform mapping.
func (c *CloudflaredInstaller) assetName() (string, error) {
	switch c.goos() {
	case "linux":
		switch c.arch() {
		case "amd64":
			return "cloudflared-linux-amd64", nil
		case "arm64":
			return "cloudflared-linux-arm64", nil
		case "arm":
			return "cloudflared-linux-arm", nil
		case "386":
			return "cloudflared-linux-386", nil
		}
	case "darwin":
		if c.arch() == "arm64" {
			return "cloudflared-darwin-arm64.tgz", nil
		}
		return "cloudflared-darwin-amd64.tgz", nil
	case "windows":
		if c.arch() == "amd64" {
			return "cloudflared-windows-amd64.exe", nil
		}
		return "cloudflared-windows-386.exe", nil
	}
	return "", fmt.Errorf("no cloudflared build for %s/%s", c.goos(), c.arch())
}

// Path is where the installed binary lives.
func (c *CloudflaredInstaller) Path() string {
	name := "cloudflared"
	if c.goos() == "windows" {
		name += ".exe"
	}
	return filepath.Join(c.Dir, name)
}

func (c *CloudflaredInstaller) client() *http.Client {
	allowed := c.AllowedHosts
	if len(allowed) == 0 {
		allowed = []string{"api.github.com", "github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"}
	}
	base := c.HTTP
	if base == nil {
		base = &http.Client{Timeout: 5 * time.Minute}
	}
	cl := *base
	cl.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many redirects")
		}
		if !hostAllowed(req.URL, allowed) {
			return fmt.Errorf("refusing redirect to %s", req.URL.Host)
		}
		return nil
	}
	return &cl
}

func hostAllowed(u *url.URL, allowed []string) bool {
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost")) {
		return false
	}
	for _, h := range allowed {
		if strings.EqualFold(u.Host, h) || strings.EqualFold(u.Hostname(), h) {
			return true
		}
	}
	return false
}

func (c *CloudflaredInstaller) Install(ctx context.Context, _ apptunnel.InstallOptions, progress func(string)) (apptunnel.InstallResult, error) {
	asset, err := c.assetName()
	if err != nil {
		return apptunnel.InstallResult{}, err
	}
	api := c.ReleaseAPI
	if api == "" {
		api = "https://api.github.com/repos/cloudflare/cloudflared/releases/latest"
	}
	cl := c.client()
	progress("Looking up the latest cloudflared release…")
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := cl.Do(req)
	if err != nil {
		return apptunnel.InstallResult{}, fmt.Errorf("release lookup: %w", err)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		return apptunnel.InstallResult{}, fmt.Errorf("release lookup failed (HTTP %d)", resp.StatusCode)
	}
	var dl, want string
	for _, a := range rel.Assets {
		if a.Name == asset {
			dl, want = a.URL, strings.TrimPrefix(strings.ToLower(a.Digest), "sha256:")
		}
	}
	if dl == "" {
		return apptunnel.InstallResult{}, fmt.Errorf("release %s has no asset %s", rel.TagName, asset)
	}
	if len(want) != 64 {
		return apptunnel.InstallResult{}, fmt.Errorf("release %s publishes no SHA-256 for %s; refusing an unverified binary", rel.TagName, asset)
	}
	du, err := url.Parse(dl)
	if err != nil || !hostAllowed(du, append(c.AllowedHosts, "github.com")) {
		return apptunnel.InstallResult{}, fmt.Errorf("unexpected download URL host")
	}
	progress(fmt.Sprintf("Downloading %s (%s)…", asset, rel.TagName))
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, dl, nil)
	resp, err = cl.Do(req)
	if err != nil {
		return apptunnel.InstallResult{}, fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return apptunnel.InstallResult{}, fmt.Errorf("download failed (HTTP %d)", resp.StatusCode)
	}
	c.percent.Store(0)
	c.active.Store(true)
	defer c.active.Store(false)
	data, err := io.ReadAll(&countingReader{r: io.LimitReader(resp.Body, 200<<20), total: resp.ContentLength, percent: &c.percent})
	if err != nil {
		return apptunnel.InstallResult{}, fmt.Errorf("download: %w", err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != want {
		return apptunnel.InstallResult{}, errors.New("checksum mismatch: the downloaded file was discarded")
	}
	progress("Checksum verified.")
	bin := data
	if strings.HasSuffix(asset, ".tgz") {
		if bin, err = extractTarGz(data, "cloudflared"); err != nil {
			return apptunnel.InstallResult{}, err
		}
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return apptunnel.InstallResult{}, err
	}
	tmp, err := os.CreateTemp(c.Dir, ".cloudflared-*")
	if err != nil {
		return apptunnel.InstallResult{}, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return apptunnel.InstallResult{}, err
	}
	tmp.Close()
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return apptunnel.InstallResult{}, err
	}
	if err := os.Rename(tmp.Name(), c.Path()); err != nil {
		return apptunnel.InstallResult{}, err
	}
	progress("Installed to " + c.Path())
	return apptunnel.InstallResult{Path: c.Path()}, nil
}

func extractTarGz(data []byte, name string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, fmt.Errorf("%s not found in archive", name)
		}
		if err != nil {
			return nil, err
		}
		if filepath.Base(h.Name) == name && h.Typeflag == tar.TypeReg {
			return io.ReadAll(io.LimitReader(tr, 200<<20))
		}
	}
}

// ---------------- Tailscale install ----------------

// Runner runs a program, feeding stdin and reporting output lines.
type Runner func(ctx context.Context, name string, args []string, stdin string, line func(string)) error

func execRunner(ctx context.Context, name string, args []string, stdin string, line func(string)) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 64<<10)
		for sc.Scan() {
			line(sc.Text())
		}
	}()
	err := cmd.Wait()
	pw.Close()
	wg.Wait()
	return err
}

// TailscaleInstaller installs Tailscale with the official installers and
// starts the login flow. The sudo password is written to sudo's stdin (-S)
// and nowhere else; sudo's prompt is suppressed (-p "").
type TailscaleInstaller struct {
	GOOS     string
	HTTP     *http.Client
	Run      Runner
	LookPath func(string) (string, error)
	// URLs (overridable in tests).
	ScriptURL, PkgURL, MSIURL string
	TempDir                   string
	// Driver starts the daemon and the login after the install.
	Driver interface {
		StartDaemon(ctx context.Context, sudoPassword string) error
		Login(ctx context.Context, hostname string) (authURL string, err error)
	}
}

var _ apptunnel.Installer = (*TailscaleInstaller)(nil)

var authURLRe = regexp.MustCompile(`https://login\.tailscale\.com/[A-Za-z0-9/_\-]+`)

func (t *TailscaleInstaller) goos() string {
	if t.GOOS != "" {
		return t.GOOS
	}
	return runtime.GOOS
}

func (t *TailscaleInstaller) run() Runner {
	if t.Run != nil {
		return t.Run
	}
	return execRunner
}

func (t *TailscaleInstaller) lookPath(n string) bool {
	lp := t.LookPath
	if lp == nil {
		lp = exec.LookPath
	}
	_, err := lp(n)
	return err == nil
}

func (t *TailscaleInstaller) download(ctx context.Context, raw, pattern string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || !hostAllowed(u, []string{"tailscale.com", "pkgs.tailscale.com", u.Host}) || (u.Scheme != "https" && u.Hostname() != "127.0.0.1") {
		return "", fmt.Errorf("refusing non-https download %s", raw)
	}
	cl := t.HTTP
	if cl == nil {
		cl = &http.Client{Timeout: 10 * time.Minute}
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	resp, err := cl.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: HTTP %d", u.Host, resp.StatusCode)
	}
	f, err := os.CreateTemp(t.TempDir, pattern)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, io.LimitReader(resp.Body, 512<<20)); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	f.Close()
	return f.Name(), nil
}

func sudoErr(err error, out *strings.Builder) error {
	s := out.String()
	if strings.Contains(s, "incorrect password") || strings.Contains(s, "Sorry, try again") {
		return errors.New("Wrong sudo password")
	}
	if len(s) > 400 {
		s = s[len(s)-400:]
	}
	return fmt.Errorf("%v: %s", err, strings.TrimSpace(s))
}

func (t *TailscaleInstaller) Install(ctx context.Context, opts apptunnel.InstallOptions, progress func(string)) (apptunnel.InstallResult, error) {
	run := t.run()
	pw := opts.SudoPassword
	sudo := func(args ...string) error {
		var out strings.Builder
		err := run(ctx, "sudo", append([]string{"-S", "-p", ""}, args...), pw+"\n", func(l string) {
			out.WriteString(l + "\n")
			if !strings.Contains(l, "[sudo]") {
				progress(l)
			}
		})
		if err != nil {
			return sudoErr(err, &out)
		}
		return nil
	}
	switch t.goos() {
	case "linux":
		if pw == "" {
			return apptunnel.InstallResult{}, errors.New("Sudo password is required")
		}
		progress("Downloading the Tailscale install script…")
		script, err := t.download(ctx, firstNonEmpty(t.ScriptURL, "https://tailscale.com/install.sh"), "tailscale-install-*.sh")
		if err != nil {
			return apptunnel.InstallResult{}, err
		}
		defer os.Remove(script)
		progress("Running the install script…")
		if err := sudo("sh", script); err != nil {
			return apptunnel.InstallResult{}, err
		}
	case "darwin":
		if t.lookPath("brew") {
			progress("Installing with Homebrew…")
			if err := run(ctx, "brew", []string{"install", "tailscale"}, "", progress); err != nil {
				return apptunnel.InstallResult{}, fmt.Errorf("brew install tailscale: %w", err)
			}
		} else {
			if pw == "" {
				return apptunnel.InstallResult{}, errors.New("Sudo password is required")
			}
			progress("Downloading the Tailscale package…")
			pkg, err := t.download(ctx, firstNonEmpty(t.PkgURL, "https://pkgs.tailscale.com/stable/tailscale-latest.pkg"), "tailscale-*.pkg")
			if err != nil {
				return apptunnel.InstallResult{}, err
			}
			defer os.Remove(pkg)
			if err := sudo("installer", "-pkg", pkg, "-target", "/"); err != nil {
				return apptunnel.InstallResult{}, err
			}
		}
	case "windows":
		progress("Downloading the Tailscale installer…")
		msi, err := t.download(ctx, firstNonEmpty(t.MSIURL, "https://pkgs.tailscale.com/stable/tailscale-setup-latest-amd64.msi"), "tailscale-*.msi")
		if err != nil {
			return apptunnel.InstallResult{}, err
		}
		defer os.Remove(msi)
		progress("Installing (a Windows UAC prompt will appear)…")
		ps := "Start-Process msiexec -ArgumentList '/i','" + strings.ReplaceAll(msi, "'", "''") + "','TS_NOLAUNCH=true','/quiet','/norestart' -Verb RunAs -Wait"
		if err := run(ctx, "powershell", []string{"-NoProfile", "-NonInteractive", "-Command", ps}, "", progress); err != nil {
			return apptunnel.InstallResult{}, fmt.Errorf("msiexec: %w", err)
		}
		_ = run(ctx, "net", []string{"start", "Tailscale"}, "", func(string) {})
	default:
		return apptunnel.InstallResult{}, fmt.Errorf("automatic Tailscale install is not supported on %s", t.goos())
	}
	if t.goos() == "windows" || t.Driver == nil {
		return apptunnel.InstallResult{}, nil // logging in happens when connecting
	}
	progress("Starting daemon...")
	if err := t.Driver.StartDaemon(ctx, pw); err != nil {
		return apptunnel.InstallResult{}, err
	}
	progress("Logging in...")
	u, err := t.Driver.Login(ctx, opts.Hostname)
	return apptunnel.InstallResult{AuthURL: u}, err
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// ---------------- tunnel registry (opt-in) ----------------

// RegistryClient registers quick-tunnel URLs with a registry worker that
// serves https://r<shortId>.<registry host>. Compatible with the original's
// TUNNEL_WORKER_URL protocol; used only when the operator configures one.
type RegistryClient struct {
	BaseURL string
	HTTP    *http.Client
}

var _ apptunnel.Registry = (*RegistryClient)(nil)

func (r *RegistryClient) client() *http.Client {
	if r.HTTP != nil {
		return r.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (r *RegistryClient) post(ctx context.Context, path string, body any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(r.BaseURL, "/")+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client().Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("registry: HTTP %d", resp.StatusCode)
	}
	return nil
}

func (r *RegistryClient) Register(ctx context.Context, shortID, tunnelURL string) (string, error) {
	u, err := url.Parse(r.BaseURL)
	if err != nil || u.Hostname() == "" {
		return "", errors.New("invalid registry URL")
	}
	if err := r.post(ctx, "/api/tunnel/register", map[string]string{"shortId": shortID, "tunnelUrl": tunnelURL}); err != nil {
		return "", err
	}
	return "https://r" + shortID + "." + u.Hostname(), nil
}

// Unregister is a no-op: the registry protocol has no delete; the short id
// keeps pointing at the last URL until the next registration (as before).
func (r *RegistryClient) Unregister(context.Context, string) {}
