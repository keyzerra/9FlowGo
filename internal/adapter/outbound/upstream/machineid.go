package upstream

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Port of 9router/src/shared/utils/machineId.js (node-machine-id + persisted
// raw id + CLI secret). open-sse/shared/machineId.js is the same without
// persistence/CLI secret.

const cliAuthSalt = "9r-cli-auth"

// RawMachineID returns DATA_DIR/machine-id, creating it on first use from the
// platform machine id (hashed like node-machine-id's machineIdSync) or a
// random UUID when the platform lookup fails.
func RawMachineID(dataDir string) string {
	path := filepath.Join(dataDir, "machine-id")
	if b, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(b)); id != "" {
			return id
		}
	}
	id := osMachineID()
	if id == "" {
		id = randomUUID()
	}
	if os.MkdirAll(dataDir, 0o700) == nil {
		_ = os.WriteFile(path, []byte(id), 0o600)
	}
	return id
}

// ConsistentMachineID hashes raw machine id with salt (default
// MACHINE_ID_SALT or "endpoint-proxy-salt") and, for the CLI auth salt,
// a persisted random secret. Returns the first 16 hex chars.
func ConsistentMachineID(dataDir, salt string) string {
	if salt == "" {
		salt = os.Getenv("MACHINE_ID_SALT")
	}
	if salt == "" {
		salt = "endpoint-proxy-salt"
	}
	raw := RawMachineID(dataDir)
	extra := ""
	if salt == cliAuthSalt {
		extra = cliSecret(dataDir)
	}
	sum := sha256.Sum256([]byte(raw + salt + extra))
	return hex.EncodeToString(sum[:])[:16]
}

func cliSecret(dataDir string) string {
	path := filepath.Join(dataDir, "auth", "cli-secret")
	if b, err := os.ReadFile(path); err == nil {
		if s := strings.TrimSpace(string(b)); s != "" {
			return s
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	s := hex.EncodeToString(buf)
	if os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		_ = os.WriteFile(path, []byte(s), 0o600)
	}
	return s
}

// osMachineID mirrors node-machine-id machineIdSync(): read the OS guid, strip
// whitespace and quotes, lowercase, then sha256 hex.
func osMachineID() string {
	var raw string
	switch runtime.GOOS {
	case "linux":
		for _, p := range []string{"/var/lib/dbus/machine-id", "/etc/machine-id"} {
			if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
				raw = strings.SplitN(string(b), "\n", 2)[0]
				break
			}
		}
		if raw == "" {
			raw, _ = os.Hostname()
		}
	case "darwin":
		raw = ioregUUID()
	case "freebsd":
		raw = commandOutput("kenv", "-q", "smbios.system.uuid")
		if raw == "" {
			raw = commandOutput("sysctl", "-n", "kern.hostuuid")
		}
	case "windows":
		out := commandOutput("reg", "QUERY", `HKEY_LOCAL_MACHINE\SOFTWARE\Microsoft\Cryptography`, "/v", "MachineGuid")
		if i := strings.Index(out, "REG_SZ"); i >= 0 {
			raw = out[i+len("REG_SZ"):]
		}
	}
	raw = strings.ToLower(strings.Join(strings.Fields(raw), ""))
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

var uuidLine = regexp.MustCompile(`"IOPlatformUUID"\s*=\s*"([^"]+)"`)

func ioregUUID() string {
	out := commandOutput("ioreg", "-rd1", "-c", "IOPlatformExpertDevice")
	if m := uuidLine.FindStringSubmatch(out); len(m) == 2 {
		return strings.ToLower(strings.Join(strings.Fields(m[1]), ""))
	}
	return ""
}

func commandOutput(name string, args ...string) string {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func randomUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", os.Getpid())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
