package oauth

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/crypto/pbkdf2"
	_ "modernc.org/sqlite" // Cursor state.vscdb reader

	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Port of 9router src/app/api/oauth/cursor/auto-import/route.js and the
// src/lib/oauth/services/cursor.js token-storage helpers.
//
// Cursor keeps its IDE login in a SQLite database (`state.vscdb`, table
// `itemTable`). The token is read straight from that file; on macOS an
// encrypted value is unwrapped with the "Cursor Safe Storage" keychain password.

// CursorAutoImportKeys are the state.vscdb keys the original probes, in order.
var (
	cursorAccessTokenKeys = []string{"cursorAuth/accessToken", "cursorAuth/token"}
	cursorMachineIDKeys   = []string{"storage.serviceMachineId", "storage.machineId", "telemetry.machineId"}
)

const (
	cursorRefreshTokenKey = "cursorAuth/refreshToken"
	cursorDpopKeyKey      = "cursorAuth/dpopKey"
)

// CursorDBPaths lists the candidate state.vscdb paths for the platform.
func CursorDBPaths(platform string) []string {
	home, _ := os.UserHomeDir()
	switch platform {
	case "darwin":
		return []string{
			filepath.Join(home, "Library/Application Support/Cursor/User/globalStorage/state.vscdb"),
			filepath.Join(home, "Library/Application Support/Cursor - Insiders/User/globalStorage/state.vscdb"),
		}
	case "windows":
		appData := os.Getenv("APPDATA")
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			local = filepath.Join(home, "AppData", "Local")
		}
		return []string{
			filepath.Join(appData, "Cursor", "User", "globalStorage", "state.vscdb"),
			filepath.Join(appData, "Cursor - Insiders", "User", "globalStorage", "state.vscdb"),
			filepath.Join(local, "Cursor", "User", "globalStorage", "state.vscdb"),
			filepath.Join(local, "Programs", "Cursor", "User", "globalStorage", "state.vscdb"),
		}
	default:
		return []string{
			filepath.Join(home, ".config/Cursor/User/globalStorage/state.vscdb"),
			filepath.Join(home, ".config/cursor/User/globalStorage/state.vscdb"),
		}
	}
}

// CursorIDECredentials is what auto-import reads out of state.vscdb.
type CursorIDECredentials struct {
	Found        bool           `json:"found"`
	AccessToken  string         `json:"accessToken,omitempty"`
	RefreshToken string         `json:"refreshToken,omitempty"`
	MachineID    string         `json:"machineId,omitempty"`
	DpopJwk      map[string]any `json:"dpopJwk,omitempty"`
	DBPath       string         `json:"dbPath,omitempty"`
	Error        string         `json:"error,omitempty"`
	// WindowsManual marks the "database found, keys missing" state where the
	// original asks the user to paste the two values by hand.
	WindowsManual bool `json:"windowsManual,omitempty"`
}

func cursorNormalizeValue(v string) string {
	var parsed any
	if json.Unmarshal([]byte(v), &parsed) == nil {
		if s, ok := parsed.(string); ok {
			return s
		}
	}
	return v
}

// readCursorVSCDB reads the itemTable keys through modernc sqlite (the
// better-sqlite3 strategy).
func readCursorVSCDB(path string) (accessToken, machineID, refreshToken, dpopKey string, err error) {
	if _, serr := os.Stat(path); serr != nil {
		return "", "", "", "", serr
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro")
	if err != nil {
		return "", "", "", "", err
	}
	defer db.Close()
	query := func(key string) string {
		var v sql.NullString
		if db.QueryRow("SELECT value FROM itemTable WHERE key = ? LIMIT 1", key).Scan(&v) != nil {
			return ""
		}
		return v.String
	}
	for _, k := range cursorAccessTokenKeys {
		if raw := query(k); raw != "" {
			accessToken = cursorNormalizeValue(raw)
			break
		}
	}
	for _, k := range cursorMachineIDKeys {
		if raw := query(k); raw != "" {
			machineID = cursorNormalizeValue(raw)
			break
		}
	}
	if raw := query(cursorRefreshTokenKey); raw != "" {
		refreshToken = cursorNormalizeValue(raw)
	}
	return accessToken, machineID, refreshToken, query(cursorDpopKeyKey), nil
}

// readCursorSafeStoragePassword reads the macOS keychain item.
func readCursorSafeStoragePassword() (string, error) {
	out, err := exec.Command("security", "find-generic-password",
		"-s", "Cursor Safe Storage", "-a", "Cursor", "-w").Output()
	if err != nil {
		return "", err
	}
	pw := strings.TrimSpace(string(out))
	if pw == "" {
		return "", errors.New("Cursor Safe Storage keychain item is empty")
	}
	return pw, nil
}

// cursorDecodeStoredDpopKey mirrors decodeStoredDpopKey: a plain JWK JSON or a
// safeStorage-encrypted Buffer.
func cursorDecodeStoredDpopKey(raw, password string) map[string]any {
	if raw == "" {
		return nil
	}
	var value any = raw
	var parsed any
	if json.Unmarshal([]byte(raw), &parsed) == nil {
		value = parsed
	}
	if m, ok := value.(map[string]any); ok {
		if m["type"] == "Buffer" {
			data, _ := m["data"].([]any)
			blob := make([]byte, 0, len(data))
			for _, d := range data {
				if f, ok := d.(float64); ok {
					blob = append(blob, byte(f))
				}
			}
			if password == "" {
				return nil
			}
			plain, err := decryptElectronSafeStorage(blob, password)
			if err != nil {
				return nil
			}
			var decoded any
			if json.Unmarshal([]byte(plain), &decoded) != nil {
				return nil
			}
			value = decoded
		}
	}
	m, _ := value.(map[string]any)
	if m == nil {
		return nil
	}
	if m["kty"] == "EC" && m["crv"] == "P-256" {
		if _, ok := m["x"].(string); !ok {
			return nil
		}
		if _, ok := m["y"].(string); !ok {
			return nil
		}
		if _, ok := m["d"].(string); !ok {
			return nil
		}
		return map[string]any{"kty": m["kty"], "crv": m["crv"], "x": m["x"], "y": m["y"], "d": m["d"]}
	}
	return nil
}

// decryptElectronSafeStorage is decryptElectronSafeStorage from cursorSession.js.
func decryptElectronSafeStorage(blob []byte, password string) (string, error) {
	prefix := string(blob[:min(3, len(blob))])
	if prefix != "v10" && prefix != "v11" {
		return "", errors.New("Cursor safe-storage value is not an Electron secret")
	}
	return decryptCursorSafeStorageBlob(blob, password)
}

// wrappedCursorSecret decodes a cursor-safe-storage:v1:<base64> value into its
// Electron blob ("v10"/"v11" + ciphertext) and decrypts it with password.
func wrappedCursorSecret(wrapped string) []byte {
	const prefix = "cursor-safe-storage:v1:"
	if !strings.HasPrefix(wrapped, prefix) {
		return nil
	}
	blob, err := base64.StdEncoding.DecodeString(wrapped[len(prefix):])
	if err != nil {
		return nil
	}
	return blob
}

// cursorSafeStorageKey is Electron's safeStorageKey: PBKDF2-SHA1 with salt
// "saltysalt", 1003 iterations, 16-byte key.
func cursorSafeStorageKey(password string) []byte {
	return pbkdf2SHA1Key([]byte(password), []byte("saltysalt"), 1003, 16)
}

// decryptCursorSafeStorageBlob mirrors decryptElectronSafeStorage: AES-128-CBC
// with a 0x20-filled IV over the blob after the 3-byte "v10"/"v11" prefix.
func decryptCursorSafeStorageBlob(blob []byte, password string) (string, error) {
	if len(blob) < 3 {
		return "", errors.New("Cursor safe-storage value is not an Electron secret")
	}
	prefix := string(blob[:3])
	if prefix != "v10" && prefix != "v11" {
		return "", errors.New("Cursor safe-storage value is not an Electron secret")
	}
	iv := make([]byte, 16)
	for i := range iv {
		iv[i] = 0x20
	}
	plain, err := aesCBCDecryptPKCS7(cursorSafeStorageKey(password), iv, blob[3:])
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// pbkdf2SHA1Key derives a key with PBKDF2-HMAC-SHA1.
func pbkdf2SHA1Key(password, salt []byte, iterations, keyLen int) []byte {
	return pbkdf2.Key(password, salt, iterations, keyLen, sha1.New)
}

// aesCBCDecryptPKCS7 decrypts AES-CBC and strips PKCS#7 padding.
func aesCBCDecryptPKCS7(key, iv, ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errors.New("invalid ciphertext size")
	}
	out := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, ciphertext)
	pad := int(out[len(out)-1])
	if pad == 0 || pad > aes.BlockSize || pad > len(out) {
		return nil, errors.New("invalid padding")
	}
	return out[:len(out)-pad], nil
}

// CursorSessionUnwrap mirrors unwrapCursorStoredSession.
func CursorSessionUnwrap(accessToken, refreshToken, dpopRaw, password string) (token, refresh string, dpop map[string]any, err error) {
	token = accessToken
	if strings.HasPrefix(accessToken, "cursor-safe-storage:v1:") {
		if password == "" {
			return "", "", nil, errors.New("Cursor secret is encrypted at rest")
		}
		token, err = decryptCursorSafeStorageBlob(wrappedCursorSecret(accessToken), password)
		if err != nil {
			return "", "", nil, err
		}
	}
	refresh = refreshToken
	if strings.HasPrefix(refreshToken, "cursor-safe-storage:v1:") {
		if password == "" {
			return "", "", nil, errors.New("Cursor secret is encrypted at rest")
		}
		if refresh, err = decryptCursorSafeStorageBlob(wrappedCursorSecret(refreshToken), password); err != nil {
			return "", "", nil, err
		}
	}
	dpop = cursorDecodeStoredDpopKey(dpopRaw, password)
	return token, refresh, dpop, nil
}

// CursorAutoImport reads the local Cursor login and returns it in the shape
// the dashboard's import form expects.
func CursorAutoImport() CursorIDECredentials {
	platform := runtime.GOOS
	candidates := CursorDBPaths(platform)
	dbPath := ""
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			dbPath = p
			break
		}
	}
	if dbPath == "" {
		return CursorIDECredentials{Found: false,
			Error: "Cursor database not found. Checked locations:\n" + strings.Join(candidates, "\n") +
				"\n\nMake sure Cursor IDE is installed and opened at least once."}
	}
	if platform == "linux" {
		installed := false
		if _, err := exec.LookPath("cursor"); err == nil {
			installed = true
		} else {
			home, _ := os.UserHomeDir()
			if _, err := os.Stat(filepath.Join(home, ".local/share/applications/cursor.desktop")); err == nil {
				installed = true
			}
		}
		if !installed {
			return CursorIDECredentials{Found: false,
				Error: "Cursor config files found but Cursor IDE does not appear to be installed. Skipping auto-import."}
		}
	}
	access, machineID, refresh, dpopRaw, err := readCursorVSCDB(dbPath)
	if err != nil || access == "" || machineID == "" {
		return CursorIDECredentials{Found: false, WindowsManual: true, DBPath: dbPath}
	}
	password := ""
	if strings.HasPrefix(access, "cursor-safe-storage:v1:") || strings.HasPrefix(refresh, "cursor-safe-storage:v1:") {
		if platform != "darwin" {
			return CursorIDECredentials{Found: false,
				Error: "This Cursor login is encrypted at rest. Decrypt it on the Mac that holds the Cursor Safe Storage keychain item."}
		}
		pw, err := readCursorSafeStoragePassword()
		if err != nil {
			return CursorIDECredentials{Found: false, Error: err.Error()}
		}
		password = pw
	}
	token, refreshTok, dpop, err := CursorSessionUnwrap(access, refresh, dpopRaw, password)
	if err != nil {
		return CursorIDECredentials{Found: false, Error: err.Error()}
	}
	return CursorIDECredentials{Found: true, AccessToken: token, RefreshToken: refreshTok, MachineID: machineID, DpopJwk: dpop, DBPath: dbPath}
}

// CursorValidateImport mirrors CursorService.validateImportToken.
func CursorValidateImport(accessToken, machineID string) error {
	if accessToken == "" {
		return errors.New("Access token is required")
	}
	if machineID == "" {
		return errors.New("Machine ID is required")
	}
	if strings.HasPrefix(accessToken, "cursor-safe-storage:") {
		return errors.New("This Cursor login is encrypted at rest. Auto-import decrypts the Cursor Safe Storage keychain item; pasting the database value will not work.")
	}
	if len(accessToken) < 50 {
		return errors.New("Invalid token format. Token appears too short.")
	}
	clean := strings.ReplaceAll(machineID, "-", "")
	if len(clean) < 32 {
		return errors.New("Invalid machine ID format. Expected UUID format.")
	}
	for _, r := range clean {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return errors.New("Invalid machine ID format. Expected UUID format.")
		}
	}
	return nil
}

// CursorExtractUserInfo mirrors extractUserInfo: email/sub from a JWT, if any.
func CursorExtractUserInfo(accessToken string) (email, userID string) {
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return "", ""
	}
	payload := strings.TrimRight(parts[1], "=")
	raw, err := base64.RawURLEncoding.DecodeString(strings.NewReplacer("+", "-", "/", "_").Replace(payload))
	if err != nil {
		if raw, err = base64.RawStdEncoding.DecodeString(payload); err != nil {
			return "", ""
		}
	}
	var claims map[string]any
	if json.Unmarshal(raw, &claims) != nil {
		return "", ""
	}
	email, _ = claims["email"].(string)
	if email == "" {
		email, _ = claims["sub"].(string)
	}
	userID, _ = claims["sub"].(string)
	if userID == "" {
		userID, _ = claims["user_id"].(string)
	}
	return email, userID
}

// CursorImportConnection builds the connection a validated import stores.
func CursorImportConnection(accessToken, machineID, refreshToken string, dpopJwk map[string]any, email string, now time.Time) *connection.Connection {
	name := email
	if name == "" {
		name = "Cursor"
	}
	conn, _ := connection.New("", "cursor", name, connection.AuthOAuth, 0, "", now)
	conn.AccessToken = accessToken
	conn.RefreshToken = ""
	if strings.HasPrefix(refreshToken, "session_rt_") {
		conn.RefreshToken = refreshToken
	}
	exp := now.Add(24 * time.Hour)
	conn.ExpiresAt = &exp
	psd := map[string]any{"machineId": machineID, "authMethod": "imported", "provider": "Imported"}
	if dpopJwk != nil {
		psd["dpopJwk"] = dpopJwk
		psd["tokenType"] = "DPoP"
	}
	connection.SetPSD(conn, psd)
	return conn
}

// CursorSessionRefreshPrefix is the prefix Cursor uses for DPoP-bound refresh
// tokens (cursorSession.js CURSOR_SESSION_REFRESH_PREFIX).
const CursorSessionRefreshPrefix = "session_rt_"

// cursorAccessTokenExpiresAtMs mirrors cursorAccessTokenExpiresAtMs.
func cursorAccessTokenExpiresAtMs(token string) int64 {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return 0
	}
	var payload struct {
		Exp *float64 `json:"exp"`
	}
	if json.Unmarshal(raw, &payload) != nil || payload.Exp == nil {
		return 0
	}
	return int64(*payload.Exp) * 1000
}

// refreshCursorSession mirrors refreshCursorSession: POST the refresh token to
// https://api2.cursor.sh/oauth/token with a DPoP proof. Returns nil when the
// token is not a session_rt_ refresh token.
func (h refreshHTTP) refreshCursorSession(ctx context.Context, creds CredentialOps) *RefreshResult {
	if !strings.HasPrefix(creds.RefreshToken, CursorSessionRefreshPrefix) {
		return nil
	}
	dpopJWK, _ := creds.ProviderSpecificData["dpopJwk"].(map[string]any)
	if !isDpopJwk(dpopJWK) {
		return &RefreshResult{Error: "cursor_dpop_key_missing"}
	}
	const tokenURL = "https://api2.cursor.sh/oauth/token"
	key := "cursor:" + creds.RefreshToken
	return h.dedup.Do(key, func() *RefreshResult {
		proof, err := dpopProof(dpopJWK, tokenURL, randomJti(), h.now().Unix(), "")
		if err != nil {
			return nil
		}
		body, _ := json.Marshal(map[string]any{"grant_type": "refresh_token", "refresh_token": creds.RefreshToken})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, bytes.NewReader(body))
		if err != nil {
			return nil
		}
		req.Header.Set("content-type", "application/json")
		req.Header.Set("DPoP", proof)
		resp, err := h.http.Do(req)
		if err != nil {
			return nil
		}
		defer resp.Body.Close()
		var tokens map[string]any
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tokens)
		access := strToken(tokens["access_token"])
		if resp.StatusCode >= 400 || access == "" {
			code := strToken(tokens["error"])
			if code == "" {
				code = "cursor_refresh_failed"
			}
			return &RefreshResult{Error: code, Status: resp.StatusCode}
		}
		refresh := strToken(tokens["refresh_token"])
		if refresh == "" {
			refresh = creds.RefreshToken
		}
		nowMs := h.now().UnixMilli()
		expiresIn, ok := numToken(tokens["expires_in"])
		if !ok || expiresIn <= 0 {
			if expMs := cursorAccessTokenExpiresAtMs(access); expMs > 0 {
				expiresIn = (expMs - nowMs) / 1000
				if expiresIn < 1 {
					expiresIn = 1
				}
			} else {
				expiresIn = 3600
			}
		}
		return &RefreshResult{Creds: CredentialOps{AccessToken: access, RefreshToken: refresh, ExpiresIn: expiresIn}}
	}, h.now)
}
