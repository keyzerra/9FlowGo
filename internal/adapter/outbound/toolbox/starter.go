package toolbox

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/proc"
)

// starterMark tells our starters from other files.
const starterMark = "made by the 9FlowGo tool installer"

// throughNode reports whether a program is a script for Node.js.
func throughNode(file string) bool {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".js", ".mjs", ".cjs":
		return true
	}
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	line, _ := bufio.NewReaderSize(f, 256).ReadSlice('\n')
	return bytes.HasPrefix(line, []byte("#!")) && bytes.Contains(line, []byte("node"))
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// writeStarter makes the command bin. Our Node.js goes last in the PATH: the
// tool may need npx, but the user's own version comes first in what it runs.
func (m *Manager) writeStarter(bin, target string, s spec) error {
	node := s.npm != "" && throughNode(target)
	var b strings.Builder
	if m.windows() {
		esc := func(s string) string { return strings.ReplaceAll(s, "%", "%%") }
		b.WriteString("@echo off\r\nrem " + starterMark + "\r\nsetlocal\r\n")
		for _, kv := range s.env {
			b.WriteString("set \"" + esc(kv) + "\"\r\n")
		}
		if s.npm != "" {
			b.WriteString("set \"PATH=%PATH%;" + esc(m.nodeBin()) + "\"\r\n")
		}
		if node {
			b.WriteString("\"" + esc(m.node()) + "\" ")
		}
		b.WriteString("\"" + esc(target) + "\" %*\r\n")
	} else {
		b.WriteString("#!/bin/sh\n# " + starterMark + "\n")
		for _, kv := range s.env {
			k, v, _ := strings.Cut(kv, "=")
			b.WriteString("export " + k + "=" + shQuote(v) + "\n")
		}
		if s.npm != "" {
			b.WriteString("PATH=\"$PATH:\"" + shQuote(m.nodeBin()) + "\nexport PATH\n")
		}
		b.WriteString("exec ")
		if node {
			b.WriteString(shQuote(m.node()) + " ")
		}
		b.WriteString(shQuote(target) + " \"$@\"\n")
	}
	if err := os.MkdirAll(m.BinDir, 0o755); err != nil {
		return err
	}
	at := m.starter(bin)
	tmp := at + ".new"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, at)
}

// pathMark is the line of install.sh, so that only one of the two adds the folder.
const pathMark = "# added by the 9FlowGo installer"

// addToPath makes the starters work in new terminals, as install.sh and
// install.ps1 do for 9FlowGo itself.
func (m *Manager) addToPath(ctx context.Context) error {
	if m.windows() {
		return m.addToWindowsPath(ctx)
	}
	if m.shellHas(ctx) {
		return nil
	}
	rc := m.profile()
	if b, err := os.ReadFile(rc); err == nil && bytes.Contains(b, []byte(pathMark)) {
		return nil
	}
	line := fmt.Sprintf("\n%s\nexport PATH=\"%s:$PATH\"\n", pathMark, m.BinDir)
	if strings.HasSuffix(rc, ".fish") {
		line = fmt.Sprintf("%s\nfish_add_path \"%s\"\n", pathMark, m.BinDir)
	}
	if err := os.MkdirAll(filepath.Dir(rc), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(rc, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line)
	return err
}

// shellHas asks the user's shell whether it finds the starters.
func (m *Manager) shellHas(ctx context.Context) bool {
	sh := os.Getenv("SHELL")
	if sh == "" {
		return slices.Contains(filepath.SplitList(os.Getenv("PATH")), m.BinDir)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, "-lic", `printf '\n%s\n' "$PATH"`)
	// Without our own addition to the PATH, see main.go.
	var dirs []string
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if d != m.BinDir {
			dirs = append(dirs, d)
		}
	}
	cmd.Env = Environ("PATH=" + strings.Join(dirs, string(os.PathListSeparator)))
	proc.Detach(cmd) // no terminal to change
	out, _ := cmd.Output()
	return strings.Contains(strings.NewReplacer("\n", ":", " ", ":").Replace(string(out)), ":"+m.BinDir+":")
}

// profile is the file install.sh would choose.
func (m *Manager) profile() string {
	switch filepath.Base(os.Getenv("SHELL")) {
	case "zsh":
		if d := os.Getenv("ZDOTDIR"); d != "" {
			return filepath.Join(d, ".zshrc")
		}
		return filepath.Join(m.Home, ".zshrc")
	case "bash":
		if m.GOOS == "darwin" {
			return filepath.Join(m.Home, ".bash_profile")
		}
		return filepath.Join(m.Home, ".bashrc")
	case "fish":
		conf := os.Getenv("XDG_CONFIG_HOME")
		if conf == "" {
			conf = filepath.Join(m.Home, ".config")
		}
		return filepath.Join(conf, "fish", "conf.d", "9flow-go.fish")
	}
	return filepath.Join(m.Home, ".profile")
}

// The user's PATH as it is stored, with names such as %USERPROFILE% left alone.
const windowsPath = `$ErrorActionPreference='Stop'
$key=[Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment',$true)
$now=[string]$key.GetValue('Path','','DoNotExpandEnvironmentNames')
$entries=@($now -split ';' | Where-Object { $_ })
$dir=$env:FLOWGO_BIN
if(-not ($entries | Where-Object { [Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') -eq $dir.TrimEnd('\') })) {
  $key.SetValue('Path',(($entries + $dir) -join ';'),'ExpandString')
  [Environment]::SetEnvironmentVariable('FLOWGO_INSTALLER',$null,'User')
}
$key.Close()`

func (m *Manager) addToWindowsPath(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", windowsPath)
	cmd.Env = Environ("FLOWGO_BIN=" + m.BinDir)
	proc.Hide(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("could not add %s to your PATH: %s", m.BinDir, strings.TrimSpace(string(out)))
	}
	return nil
}
