// Package selfupdate installs a newer 9FlowGo binary from a release
// manifest:
//
//	{"version":"1.4.0","assets":{"linux-amd64":{"url":"https://…","gzip":"https://…","sha256":"…","signature":"base64 ed25519"}}}
//
// "gzip" is optional: the same binary compressed, fetched instead of "url" when
// it works. The checksum and the signature are always those of the binary.
// The binary is downloaded over https, its SHA-256 must match the manifest
// and, when PublicKey is set, the ed25519 signature over the binary must
// verify (the manifest URL alone is then not enough to push code). The new
// file is written next to the running executable and renamed over it.
package selfupdate

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	appversion "github.com/keyzerra/9FlowGo/internal/application/version"
)

// Updater implements version.Updater.
type Updater struct {
	ManifestURL string
	PublicKey   ed25519.PublicKey // optional; when set, signatures are mandatory
	HTTP        *http.Client
	Executable  string // default os.Executable()
	Platform    string // default GOOS-GOARCH
	MaxSize     int64  // default 256 MiB
	// AllowHTTPLoopback permits http://127.0.0.1 URLs (tests only).
	AllowHTTPLoopback bool
}

var _ appversion.Updater = (*Updater)(nil)

// ParsePublicKey accepts a base64 or hex ed25519 public key.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	s = strings.TrimSpace(s)
	for _, dec := range []func(string) ([]byte, error){base64.StdEncoding.DecodeString, hex.DecodeString} {
		if b, err := dec(s); err == nil && len(b) == ed25519.PublicKeySize {
			return ed25519.PublicKey(b), nil
		}
	}
	return nil, errors.New("UPDATE_PUBLIC_KEY must be a 32-byte ed25519 key (base64 or hex)")
}

func (u *Updater) Signed() bool { return len(u.PublicKey) > 0 }

// Ready reports whether the executable can be replaced by this user.
func (u *Updater) Ready() bool {
	exe, err := u.target()
	if err != nil {
		return false
	}
	f, err := os.CreateTemp(filepath.Dir(exe), "."+filepath.Base(exe)+".check-*")
	if err != nil {
		return false
	}
	_ = f.Close()
	return os.Remove(f.Name()) == nil
}

func (u *Updater) target() (string, error) {
	if u.Executable != "" {
		return u.Executable, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

type asset struct {
	URL       string `json:"url"`
	Gzip      string `json:"gzip"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
}

type manifest struct {
	Version string           `json:"version"`
	Assets  map[string]asset `json:"assets"`
}

func (u *Updater) client() *http.Client {
	if u.HTTP != nil {
		return u.HTTP
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

func (u *Updater) checkURL(raw string) error {
	p, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if p.Scheme == "https" && p.Host != "" {
		return nil
	}
	if u.AllowHTTPLoopback && p.Scheme == "http" && p.Hostname() == "127.0.0.1" {
		return nil
	}
	return fmt.Errorf("refusing non-https update URL")
}

// get fetches a file; percent, when set, hears how much of it has arrived.
func (u *Updater) get(ctx context.Context, raw string, limit int64, percent func(int)) ([]byte, error) {
	if err := u.checkURL(raw); err != nil {
		return nil, err
	}
	cl := *u.client()
	cl.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many redirects")
		}
		return u.checkURL(req.URL.String())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var body io.Reader = resp.Body
	if percent != nil && resp.ContentLength > 0 {
		body = &counter{r: body, total: resp.ContentLength, percent: percent}
	}
	b, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("file too large")
	}
	return b, nil
}

// counter reports the share read so far, in steps of 5 percent.
type counter struct {
	r           io.Reader
	total, read int64
	last        int
	percent     func(int)
}

func (c *counter) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.read += int64(n)
	if p := int(min(100, c.read*100/c.total)) / 5 * 5; p > c.last {
		c.last = p
		c.percent(p)
	}
	return n, err
}

func (u *Updater) Apply(ctx context.Context, current string, progress func(string)) (string, error) {
	if u.ManifestURL == "" {
		return "", appversion.ErrNoUpdater
	}
	progress("Fetching the release manifest…")
	raw, err := u.get(ctx, u.ManifestURL, 1<<20, nil)
	if err != nil {
		return "", fmt.Errorf("manifest: %w", err)
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", fmt.Errorf("manifest: %w", err)
	}
	if m.Version == "" || len(m.Version) > 64 {
		return "", errors.New("manifest has no valid version")
	}
	if appversion.Compare(m.Version, current) <= 0 {
		progress("Already up to date (" + current + ").")
		return "", nil
	}
	plat := u.Platform
	if plat == "" {
		plat = runtime.GOOS + "-" + runtime.GOARCH
	}
	a, ok := m.Assets[plat]
	if !ok || a.URL == "" {
		return "", fmt.Errorf("release %s has no build for %s", m.Version, plat)
	}
	want := strings.ToLower(strings.TrimPrefix(a.SHA256, "sha256:"))
	if len(want) != 64 {
		return "", errors.New("manifest has no SHA-256 for this build; refusing")
	}
	var sig []byte
	if u.Signed() {
		if sig, err = base64.StdEncoding.DecodeString(a.Signature); err != nil || len(sig) != ed25519.SignatureSize {
			return "", errors.New("release is not signed; refusing (UPDATE_PUBLIC_KEY is set)")
		}
	}
	progress("Downloading " + m.Version + "…")
	max := u.MaxSize
	if max <= 0 {
		max = 256 << 20
	}
	percent := func(n int) { progress(fmt.Sprintf("Downloading %s… %d%%", m.Version, n)) }
	matches := func(bin []byte) bool {
		sum := sha256.Sum256(bin)
		return hex.EncodeToString(sum[:]) == want
	}
	var bin []byte
	if a.Gzip != "" {
		if packed, err := u.get(ctx, a.Gzip, max, percent); err == nil {
			bin, _ = unpack(packed, max)
		}
	}
	if !matches(bin) {
		if a.Gzip != "" {
			progress("The compressed download did not work, getting the full one…")
		}
		if bin, err = u.get(ctx, a.URL, max, percent); err != nil {
			return "", fmt.Errorf("download: %w", err)
		}
		if !matches(bin) {
			return "", errors.New("checksum mismatch: the download was discarded")
		}
	}
	if u.Signed() && !ed25519.Verify(u.PublicKey, bin, sig) {
		return "", errors.New("signature does not verify: the download was discarded")
	}
	progress("Verified (SHA-256" + map[bool]string{true: " + ed25519 signature", false: ""}[u.Signed()] + ").")
	if err := u.replace(bin); err != nil {
		return "", fmt.Errorf("install: %w", err)
	}
	progress("Installed " + m.Version + ".")
	return m.Version, nil
}

// unpack undoes gzip, up to limit bytes.
func unpack(packed []byte, limit int64) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("file too large")
	}
	if err != nil {
		return nil, err
	}
	return b, nil
}

// replace writes bin next to the executable and renames it into place. On
// Windows the running file cannot be overwritten, so it is moved aside first.
func (u *Updater) replace(bin []byte) error {
	exe, err := u.target()
	if err != nil {
		return err
	}
	mode := os.FileMode(0o755)
	if st, err := os.Stat(exe); err == nil {
		mode = st.Mode().Perm() | 0o100
	}
	tmp, err := os.CreateTemp(filepath.Dir(exe), "."+filepath.Base(exe)+".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		old, err := MoveAside(exe)
		if err != nil {
			return err
		}
		if err := rename(tmp.Name(), exe); err != nil {
			_ = rename(old, exe)
			return err
		}
		return nil
	}
	return os.Rename(tmp.Name(), exe)
}
