package mitm

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestProcesses(t *testing.T) {
	if !pidExists(os.Getpid()) {
		t.Error("this process does not exist")
	}
	if l := commandLine(os.Getpid()); !strings.Contains(l, "-test.") {
		t.Errorf("command line %q", l)
	}
	c := exec.Command("ping", "-n", "30", "127.0.0.1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	other := c.Process.Pid
	if pidExists(other) {
		t.Error("another program passes for this one")
	}
	if l := commandLine(other); !strings.Contains(l, "127.0.0.1") {
		t.Errorf("command line of ping %q", l)
	}
	_ = c.Process.Kill()
	_ = c.Wait()
	if pidExists(other) {
		t.Error("an ended process exists")
	}
	if got := programName(`C:\\x\\9flow-go.exe.old123`); got != "9flow-go.exe" {
		t.Error(got)
	}
}
