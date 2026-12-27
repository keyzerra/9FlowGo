// Package access holds the LocalAPIKey aggregate: keys clients use to call the
// gateway, their key format and their per-key model allow list.
package access

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// KeyFormat generates and verifies keys of the form sk-{machineId}-{keyId}-{crc8},
// where crc8 = first 8 hex chars of HMAC-SHA256(secret, machineId+keyId).
// It is byte-compatible with src/shared/utils/apiKey.js so existing keys keep working.
type KeyFormat struct {
	Secret []byte
}

const keyIDAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func (f KeyFormat) crc(machineID, keyID string) string {
	m := hmac.New(sha256.New, f.Secret)
	m.Write([]byte(machineID + keyID))
	return hex.EncodeToString(m.Sum(nil))[:8]
}

// Generate creates a new key bound to machineID.
func (f KeyFormat) Generate(machineID string) (key, keyID string, err error) {
	if machineID == "" || strings.Contains(machineID, "-") {
		return "", "", fmt.Errorf("%w: machineId must be non-empty without '-'", shared.ErrInvalid)
	}
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	id := make([]byte, 6)
	for i, b := range buf {
		id[i] = keyIDAlphabet[int(b)%len(keyIDAlphabet)]
	}
	keyID = string(id)
	return "sk-" + machineID + "-" + keyID + "-" + f.crc(machineID, keyID), keyID, nil
}

// Verify checks the key structure and CRC. Legacy keys "sk-xxxx" (2 parts) are
// structurally valid; they are accepted only if they exist in the repository.
func (f KeyFormat) Verify(key string) bool {
	if !strings.HasPrefix(key, "sk-") {
		return false
	}
	parts := strings.Split(key, "-")
	switch len(parts) {
	case 4:
		return hmac.Equal([]byte(parts[3]), []byte(f.crc(parts[1], parts[2])))
	case 2:
		return parts[1] != ""
	}
	return false
}

// APIKey is the aggregate root.
type APIKey struct {
	ID         string
	Key        string
	Name       string
	MachineID  string
	Active     bool
	Restricted bool
	// Allow lists combo names and "provider/model" entries (resolved, case-insensitive).
	Allow     []string
	ExpiresAt *time.Time
	CreatedAt time.Time
	Note      string
	Limit     *Limit // nil = no spending cap
	// Dashboard lets the holder sign in with the key, to the portal only.
	Dashboard bool
}

// Target is the resolved destination of a request, used for authorization.
type Target struct {
	Combo string           // set when the request routes to a combo
	Model catalog.ModelRef // set when it routes to a concrete model
}

// Usable reports whether the key may authenticate at now.
func (k *APIKey) Usable(now time.Time) error {
	if !k.Active {
		return fmt.Errorf("%w: API key is disabled", shared.ErrUnauthorized)
	}
	if k.ExpiresAt != nil && !k.ExpiresAt.After(now) {
		return fmt.Errorf("%w: API key expired at %s", shared.ErrUnauthorized, k.ExpiresAt.Format(time.RFC3339))
	}
	return nil
}

// Allows reports whether a restricted key may call target. Matching is exact and
// case-insensitive on resolved identities: a combo by name, a model by
// canonical "providerId/model". Unrestricted keys allow everything.
func (k *APIKey) Allows(t Target) bool {
	if !k.Restricted {
		return true
	}
	want := ""
	if t.Combo != "" {
		want = strings.ToLower(t.Combo)
	} else {
		want = strings.ToLower(t.Model.String())
	}
	for _, a := range k.Allow {
		if strings.ToLower(strings.TrimSpace(a)) == want {
			return true
		}
	}
	return false
}
