package proc

import (
	"encoding/base64"
	"os/exec"
	"strings"
	"testing"
	"unicode/utf16"
)

// A program started by a detached one must not get a window either.
func TestDetachOpensNoWindow(t *testing.T) {
	const visible = `Add-Type -Namespace W -Name N -MemberDefinition '[DllImport("kernel32.dll")] public static extern IntPtr GetConsoleWindow(); [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr w);'; [W.N]::IsWindowVisible([W.N]::GetConsoleWindow())`
	var b []byte
	for _, u := range utf16.Encode([]rune(visible)) {
		b = append(b, byte(u), byte(u>>8))
	}
	cmd := exec.Command("powershell", "-NoProfile", "-Command", "powershell -NoProfile -EncodedCommand "+base64.StdEncoding.EncodeToString(b))
	Detach(cmd)
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "False" {
		t.Errorf("a window is visible: %s (%v)", out, err)
	}
}
