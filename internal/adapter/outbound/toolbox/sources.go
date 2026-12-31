package toolbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// ---------------- Node.js ----------------

const nodeDist = "https://nodejs.org/dist/"

// nodeName is the end of the archive's name, "" where there is no build.
func nodeName(goos, arch string) string {
	return pick(goos+"/"+arch, map[string]string{
		"linux/amd64": "linux-x64.tar.gz", "linux/arm64": "linux-arm64.tar.gz",
		"darwin/amd64": "darwin-x64.tar.gz", "darwin/arm64": "darwin-arm64.tar.gz",
		"windows/amd64": "win-x64.zip", "windows/arm64": "win-arm64.zip"})
}

func (m *Manager) nodeDir() string { return filepath.Join(m.Root, "node") }

func (m *Manager) nodeBin() string {
	if m.windows() {
		return m.nodeDir()
	}
	return filepath.Join(m.nodeDir(), "bin")
}

func (m *Manager) node() string {
	if m.windows() {
		return filepath.Join(m.nodeDir(), "node.exe")
	}
	return filepath.Join(m.nodeBin(), "node")
}

// ensureNode has the newest long-term version of Node.js, once.
func (m *Manager) ensureNode(ctx context.Context, id string) error {
	if exists(m.node()) {
		return nil
	}
	m.step(id, "node")
	index, err := text(ctx, m.HTTP, nodeDist+"index.json")
	if err != nil {
		return fmt.Errorf("could not look up Node.js: %w", err)
	}
	var list []struct {
		Version string `json:"version"`
		LTS     any    `json:"lts"`
	}
	if err := json.Unmarshal([]byte(index), &list); err != nil {
		return err
	}
	for _, v := range list { // newest first
		if _, lts := v.LTS.(string); !lts {
			continue
		}
		name := "node-" + v.Version + "-" + nodeName(m.GOOS, m.GOARCH)
		sums, err := text(ctx, m.HTTP, nodeDist+v.Version+"/SHASUMS256.txt")
		if err != nil {
			return err
		}
		next := m.nodeDir() + ".new"
		_ = os.RemoveAll(next)
		defer os.RemoveAll(next)
		if err := m.fetch(ctx, id, nodeDist+v.Version+"/"+name, sumOf(sums, name), next, true); err != nil {
			return fmt.Errorf("could not get Node.js: %w", err)
		}
		return m.swap(next, m.nodeDir())
	}
	return errors.New("found no version of Node.js")
}

// fetch downloads an archive and unpacks it in dir.
func (m *Manager) fetch(ctx context.Context, id, url, sum, dir string, strip bool) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	file := filepath.Join(m.Root, "download-"+path.Base(url))
	defer os.Remove(file)
	if err := m.download(ctx, id, url, sum, file); err != nil {
		return err
	}
	m.step(id, "install")
	return unpack(file, dir, strip)
}

// ---------------- npm ----------------

func (m *Manager) npmInstall(ctx context.Context, id string, s spec, dir string) (string, map[string]string, error) {
	if err := m.ensureNode(ctx, id); err != nil {
		return "", nil, err
	}
	m.step(id, "install")
	npm := filepath.Join(m.nodeDir(), "lib", "node_modules", "npm", "bin", "npm-cli.js")
	if m.windows() {
		npm = filepath.Join(m.nodeDir(), "node_modules", "npm", "bin", "npm-cli.js")
	}
	// Our Node.js first: the packages' own scripts start "node".
	env := Environ("PATH="+m.nodeBin()+string(os.PathListSeparator)+os.Getenv("PATH"),
		"npm_config_cache="+filepath.Join(m.Root, "cache"), "npm_config_update_notifier=false")
	// From version 12 on npm runs only the installation scripts named here.
	pkgJSON, err := json.Marshal(map[string]any{"private": true, "allowScripts": map[string]bool{s.npm: true}})
	if err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), pkgJSON, 0o644); err != nil {
		return "", nil, err
	}
	args := []string{npm, "install", s.npm + "@latest", "--no-audit", "--no-fund", "--loglevel=http"}
	if slices.Contains(s.oneBuild, m.GOOS) {
		args = append(args, "--omit=optional")
		// The script downloads to the temporary folder. In here it counts for the
		// progress, and the program is moved instead of copied.
		tmp := filepath.Join(dir, "tmp")
		if err := os.Mkdir(tmp, 0o700); err != nil {
			return "", nil, err
		}
		defer os.RemoveAll(tmp)
		env = append(env, "TMPDIR="+tmp, "TEMP="+tmp, "TMP="+tmp)
	}
	if err := m.run(ctx, id, dir, env, m.node(), args...); err != nil {
		return "", nil, err
	}
	_ = os.RemoveAll(filepath.Join(m.Root, "cache"))
	pkg := filepath.Join("node_modules", filepath.FromSlash(s.npm))
	b, err := os.ReadFile(filepath.Join(dir, pkg, "package.json"))
	if err != nil {
		return "", nil, err
	}
	var p struct {
		Version string            `json:"version"`
		Bin     map[string]string `json:"bin"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return "", nil, err
	}
	targets := map[string]string{}
	for _, bin := range s.bins {
		if p.Bin[bin] == "" {
			return "", nil, fmt.Errorf("the package %s has no command %q any more", s.npm, bin)
		}
		targets[bin] = filepath.Join(pkg, filepath.FromSlash(p.Bin[bin]))
	}
	return p.Version, targets, nil
}

// ---------------- GitHub releases ----------------

func (m *Manager) githubInstall(ctx context.Context, id string, s spec, dir string) (string, map[string]string, error) {
	m.step(id, "download")
	base := "https://github.com/" + s.github.repo + "/releases"
	tag, err := m.latestTag(ctx, s.github.repo)
	if err != nil {
		return "", nil, err
	}
	from := base + "/download/" + tag + "/"
	version := strings.TrimPrefix(tag, "v")
	name := strings.ReplaceAll(s.github.asset(m.GOOS, m.GOARCH), "{v}", version)
	var sum string
	if s.github.sums == "" {
		sum, err = m.githubDigest(ctx, s.github.repo, tag, name)
	} else {
		var sums string
		sums, err = text(ctx, m.HTTP, from+s.github.sums)
		sum = sumOf(sums, name)
	}
	if err != nil {
		return "", nil, err
	}
	if !strings.HasSuffix(name, ".tar.gz") && !strings.HasSuffix(name, ".zip") { // the program itself
		exe := s.bins[0]
		if m.windows() {
			exe += ".exe"
		}
		file := filepath.Join(dir, exe)
		if err := m.download(ctx, id, from+name, sum, file); err != nil {
			return "", nil, err
		}
		return version, map[string]string{s.bins[0]: exe}, os.Chmod(file, 0o755)
	}
	if err := m.fetch(ctx, id, from+name, sum, dir, false); err != nil {
		return "", nil, err
	}
	targets := map[string]string{}
	for _, bin := range s.bins {
		if targets[bin], err = program(dir, bin, strings.TrimSuffix(strings.TrimSuffix(name, ".tar.gz"), ".zip")); err != nil {
			return "", nil, err
		}
	}
	return version, targets, nil
}

// githubDigest is the checksum GitHub itself made of a release's file.
func (m *Manager) githubDigest(ctx context.Context, repo, tag, name string) (string, error) {
	raw, err := text(ctx, m.HTTP, "https://api.github.com/repos/"+repo+"/releases/tags/"+tag)
	if err != nil {
		// The API answers only so often per address; the page of the release
		// shows the same.
		if page, err := text(ctx, m.HTTP, "https://github.com/"+repo+"/releases/expanded_assets/"+tag); err == nil {
			if sum := digestIn(page, name); sum != "" {
				return sum, nil
			}
		}
		return "", fmt.Errorf("GitHub did not give the checksum, try again later: %w", err)
	}
	var r struct {
		Assets []struct{ Name, Digest string }
	}
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return "", err
	}
	for _, a := range r.Assets {
		if a.Name == name {
			return strings.TrimPrefix(a.Digest, "sha256:"), nil
		}
	}
	return "", fmt.Errorf("the release has no file %s", name)
}

var digest = regexp.MustCompile(`sha256:([0-9a-f]{64})`)

// digestIn reads the checksum of a file from the list of a release's files: it
// stands between the link to that file and the link to the next one.
func digestIn(page, name string) string {
	_, rest, ok := strings.Cut(page, "/"+name+`"`)
	if !ok {
		return ""
	}
	rest, _, _ = strings.Cut(rest, "/releases/download/")
	if m := digest.FindStringSubmatch(rest); m != nil {
		return m[1]
	}
	return ""
}

// program finds the program in an unpacked archive: by its name, or by the
// archive's, with ".exe" on Windows.
func program(dir string, names ...string) (string, error) {
	found := ""
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		for _, n := range names {
			if d.Name() == n || d.Name() == n+".exe" {
				found = p
				return fs.SkipAll
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("the download has no program %s", names[0])
	}
	if err := os.Chmod(found, 0o755); err != nil {
		return "", err
	}
	return filepath.Rel(dir, found)
}

// ---------------- Devin ----------------

const devinManifest = "https://static.devin.ai/cli/current/manifest.json"

func (m *Manager) devinInstall(ctx context.Context, id, dir string) (string, map[string]string, error) {
	m.step(id, "download")
	raw, err := text(ctx, m.HTTP, devinManifest)
	if err != nil {
		return "", nil, err
	}
	var man struct {
		Version   string `json:"version"`
		Platforms map[string]struct{ URL, SHA256 string }
	}
	if err := json.Unmarshal([]byte(raw), &man); err != nil {
		return "", nil, err
	}
	p := man.Platforms[devinTarget(m.GOOS, m.GOARCH)]
	if !strings.HasPrefix(p.URL, "https://static.devin.ai/") {
		return "", nil, errors.New("there is no version for this computer")
	}
	if err := m.fetch(ctx, id, p.URL, p.SHA256, dir, false); err != nil {
		return "", nil, err
	}
	file, err := program(dir, "devin")
	return man.Version, map[string]string{"devin": file}, err
}

// ---------------- Hermes ----------------

func (m *Manager) hermesHome() string {
	if h := os.Getenv("HERMES_HOME"); filepath.IsAbs(h) {
		return h
	}
	return m.hermesDefault()
}

func (m *Manager) hermesDefault() string {
	if m.windows() {
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			return filepath.Join(la, "hermes")
		}
		return filepath.Join(m.Home, "AppData", "Local", "hermes")
	}
	return filepath.Join(m.Home, ".hermes")
}

// hermesBin is the command its installer makes.
func (m *Manager) hermesBin() string {
	if m.windows() {
		for _, p := range []string{filepath.Join("bin", "hermes.cmd"), filepath.Join("bin", "hermes.exe"),
			filepath.Join("hermes-agent", "venv", "Scripts", "hermes.exe")} {
			if at := filepath.Join(m.hermesHome(), p); exists(at) {
				return at
			}
		}
		if p, err := exec.LookPath("hermes"); err == nil {
			return p
		}
		return ""
	}
	return filepath.Join(m.Home, ".local", "bin", "hermes")
}

func (m *Manager) installHermes(ctx context.Context, id string) error {
	m.step(id, "download")
	name, args, shell := "install.sh", []string{"--non-interactive", "--skip-browser", "--skip-computer-use", "--no-gateway-service"}, []string{"bash"}
	if m.windows() {
		name, args = "install.ps1", []string{"-NonInteractive", "-SkipBrowser", "-SkipComputerUse", "-NoGatewayService"}
		shell = []string{"powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File"}
	}
	script, err := text(ctx, m.HTTP, "https://hermesagent.com/"+name)
	if err != nil {
		return err
	}
	file := filepath.Join(m.Root, name)
	if err := os.MkdirAll(m.Root, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
		return err
	}
	defer os.Remove(file)
	m.step(id, "install")
	if err := m.run(ctx, id, m.Home, Environ(), shell[0], append(append(shell[1:], file), args...)...); err != nil {
		return err
	}
	bin := m.hermesBin()
	if bin == "" || !exists(bin) {
		return errors.New("its installer ended, but the command hermes is not there")
	}
	return m.save(m.app(id), record{Version: m.hermesVersion(ctx), Bins: []string{"hermes"}})
}

func versionIn(s string) string { return regexp.MustCompile(`\d+(\.\d+)+`).FindString(s) }

func (m *Manager) uninstallHermes(ctx context.Context, id string) error {
	bin := m.hermesBin()
	if bin == "" || !exists(bin) {
		return nil
	}
	return m.run(ctx, id, m.Home, Environ(), bin, "uninstall", "--yes")
}

// ---------------- VS Code ----------------

// code is the command of VS Code, "" when it is not installed.
func (m *Manager) code() string {
	if p, err := exec.LookPath("code"); err == nil {
		return p
	}
	for _, p := range []string{"/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code",
		filepath.Join(m.Home, "Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Microsoft VS Code", "bin", "code.cmd"),
		filepath.Join(os.Getenv("PROGRAMFILES"), "Microsoft VS Code", "bin", "code.cmd")} {
		if exists(p) {
			return p
		}
	}
	return ""
}

func (m *Manager) codeRun(ctx context.Context, id string, args ...string) error {
	bin := m.code()
	if bin == "" {
		return errors.New("VS Code was not found on this computer")
	}
	return m.run(ctx, id, m.Home, Environ(), bin, args...)
}

// extension is the installed version of a VS Code extension, or "".
func (m *Manager) extension(id string) string {
	b, err := os.ReadFile(filepath.Join(m.Home, ".vscode", "extensions", "extensions.json"))
	if err != nil {
		return ""
	}
	var list []struct {
		Identifier struct{ ID string }
		Version    string
	}
	_ = json.Unmarshal(b, &list)
	for _, e := range list {
		if strings.EqualFold(e.Identifier.ID, id) {
			return e.Version
		}
	}
	return ""
}
