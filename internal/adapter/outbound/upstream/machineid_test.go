package upstream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConsistentMachineIDUsesPersistedRawID(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "machine-id"), []byte("raw-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := ConsistentMachineID(dir, ""), sha16("raw-123endpoint-proxy-salt"); got != want {
		t.Fatalf("default salt: got %s want %s", got, want)
	}
	if got, want := ConsistentMachineID(dir, "grok-cli-agent"), sha16("raw-123grok-cli-agent"); got != want {
		t.Fatalf("custom salt: got %s want %s", got, want)
	}
	t.Setenv("MACHINE_ID_SALT", "env-salt")
	if got, want := ConsistentMachineID(dir, ""), sha16("raw-123env-salt"); got != want {
		t.Fatalf("env salt: got %s want %s", got, want)
	}
}

func TestConsistentMachineIDCreatesRawIDAndCliSecret(t *testing.T) {
	dir := t.TempDir()
	id := ConsistentMachineID(dir, "")
	if len(id) != 16 {
		t.Fatalf("id length %d: %q", len(id), id)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "machine-id"))
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		t.Fatalf("machine-id not persisted: %v %q", err, raw)
	}
	cli := ConsistentMachineID(dir, cliAuthSalt)
	secret, err := os.ReadFile(filepath.Join(dir, "auth", "cli-secret"))
	if err != nil || len(strings.TrimSpace(string(secret))) != 64 {
		t.Fatalf("cli-secret wrong: %v %q", err, secret)
	}
	want := sha16(strings.TrimSpace(string(raw)) + cliAuthSalt + strings.TrimSpace(string(secret)))
	if cli != want {
		t.Fatalf("cli id: got %s want %s", cli, want)
	}
	if cli == id {
		t.Fatal("cli salt must differ from default")
	}
	// Existing secret reused across calls (and processes).
	if again := ConsistentMachineID(dir, cliAuthSalt); again != cli {
		t.Fatalf("cli id changed: %s -> %s", cli, again)
	}
}

func TestOSMachineIDHashesLikeNodeMachineID(t *testing.T) {
	// Linux reads /var/lib/dbus/machine-id or /etc/machine-id, falls back to
	// hostname; result is sha256 hex of stripped lowercased guid.
	if got := osMachineID(); len(got) != 64 {
		t.Fatalf("os machine id should be 64 hex chars, got %q", got)
	}
}
