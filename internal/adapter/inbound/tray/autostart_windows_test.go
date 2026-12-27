package tray

import "testing"

func TestRunEntry(t *testing.T) {
	a := &Autostart{Exe: `C:\Some Folder\9flow-go.exe`}
	if a.Enabled() {
		t.Skip("9FlowGo starts at login here")
	}
	if err := a.Disable(); err != nil {
		t.Errorf("nothing to remove: %v", err)
	}
	defer a.Disable()
	if err := a.Enable(); err != nil || !a.Enabled() {
		t.Fatalf("enable: %v, enabled %v", err, a.Enabled())
	}
	if err := a.Disable(); err != nil || a.Enabled() {
		t.Errorf("disable: %v, enabled %v", err, a.Enabled())
	}
}
