package clitools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Port of 9router src/app/api/cli-tools/devin-settings/route.js.
//
// Devin CLI keeps its own credentials (`devin auth login`), so there is nothing
// to write: the endpoint only reports whether the binary is installed, where it
// was found, and its version. The discovery order mirrors resolveDevinBin in
// open-sse/executors/devin-cli.js so the dashboard's status matches what the
// executor actually spawns.

// DevinSettings is the GET response of devin-settings.
type DevinSettings struct {
	Installed  bool   `json:"installed"`
	Source     string `json:"source,omitempty"`
	Version    string `json:"version,omitempty"`
	Message    string `json:"message"`
	InstallURL string `json:"installUrl,omitempty"`
}

// DevinCandidatePaths lists the known installer locations in probe order.
func DevinCandidatePaths(env Env) []string {
	home := env.Home
	if env.GOOS == "windows" {
		local := firstNonEmpty(env.LocalAppData, filepath.Join(home, "AppData", "Local"))
		return []string{
			filepath.Join(local, "devin", "cli", "bin", "devin.exe"),
			filepath.Join(home, ".local", "bin", "devin.exe"),
			filepath.Join(home, "scoop", "shims", "devin.exe"),
			filepath.Join(local, "Programs", "devin", "devin.exe"),
		}
	}
	return []string{
		filepath.Join(home, ".local", "share", "devin", "bin", "devin"),
		filepath.Join(home, ".devin", "bin", "devin"),
		filepath.Join(home, ".local", "bin", "devin"),
		"/opt/homebrew/bin/devin",
		"/usr/local/bin/devin",
		"/usr/bin/devin",
	}
}

// DevinInstalled reports whether the Devin CLI is on this computer.
func DevinInstalled(env Env) bool { return devinSource(env) != "" }

// devinSource is "path", the installed file, or "".
func devinSource(env Env) string {
	if bin := strings.TrimSpace(os.Getenv("CLI_DEVIN_BIN")); bin != "" {
		return bin
	}
	if p, err := exec.LookPath("devin"); err == nil && p != "" {
		return "path"
	}
	for _, c := range DevinCandidatePaths(env) {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// DevinDetect runs the install check: PATH lookup first (which devin / where
// devin), then the known installer paths, then `devin --version`.
func DevinDetect(env Env) DevinSettings {
	source := devinSource(env)
	if source == "" {
		return DevinSettings{
			Installed: false,
			Message:   "Devin CLI is not installed. Install it from https://cli.devin.ai and run `devin auth login`.",
			// The original URL is installUrl.
			InstallURL: "https://cli.devin.ai",
		}
	}
	version := ""
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "devin", "--version").Output(); err == nil {
		version = strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	}
	return DevinSettings{
		Installed: true,
		Source:    source,
		Version:   version,
		Message:   "Devin CLI detected. Make sure `devin auth login` has been run.",
	}
}
