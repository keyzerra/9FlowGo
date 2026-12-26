package upstream

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// Port of 9router open-sse/services/minimaxCodeLease.js: borrow the access
// token of the MiniMax Code desktop app over its local auth-lease socket.
// Adapted from MiniMax-AI/minimax-code packages/oauth-lease-protocol,
// Copyright (c) 2026 MiniMax Code, MIT License. The desktop app owns token
// refresh; leased tokens stay in memory and are never stored or logged.

const (
	leaseMaxFrame    = 64 * 1024
	leaseMinValidity = 5 * time.Minute
	leaseMargin      = time.Minute
)

var (
	leaseCapability = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	leaseMessages   = map[string]string{
		"AUTH_REQUIRED":       "Desktop authentication is required.",
		"BROKER_UNAVAILABLE":  "Desktop authentication integration is unavailable.",
		"CAPABILITY_REJECTED": "Desktop authentication capability was rejected.",
		"PROTOCOL_MISMATCH":   "Desktop authentication protocol is incompatible.",
		"INVALID_REQUEST":     "Desktop authentication request is invalid.",
		"INTERNAL_ERROR":      "Desktop authentication request failed.",
	}
)

// LeaseError is a failure of the desktop auth broker (AuthLeaseError).
type LeaseError struct{ Code, Message string }

func (e *LeaseError) Error() string { return e.Message }

func leaseErr(code, msg string) error {
	if msg == "" {
		msg = leaseMessages[code]
	}
	return &LeaseError{Code: code, Message: msg}
}

// LeaseErrorCode is the broker error code of err, INTERNAL_ERROR otherwise.
func LeaseErrorCode(err error) string {
	var le *LeaseError
	if errors.As(err, &le) {
		return le.Code
	}
	return "INTERNAL_ERROR"
}

// MiniMaxDataDir locates the desktop app's data directory: the connection's
// override, MINIMAX_DESKTOP_DATA_DIR, then ~/.minimax.
func MiniMaxDataDir(override string) string {
	for _, d := range []string{override, os.Getenv("MINIMAX_DESKTOP_DATA_DIR")} {
		if d = strings.TrimSpace(d); d != "" {
			if abs, err := filepath.Abs(d); err == nil {
				return abs
			}
			return d
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".minimax")
}

func leaseEndpoint(dataDir string) (endpoint, capabilityFile string, err error) {
	if !filepath.IsAbs(dataDir) {
		return "", "", leaseErr("INVALID_REQUEST", "dataDir must be an absolute path.")
	}
	dir := filepath.Clean(dataDir)
	endpoint = filepath.Join(dir, "run", "mcode-auth-lease-v1.sock")
	if runtime.GOOS == "windows" {
		sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimRight(dir, `\/`))))
		endpoint = `\\.\pipe\mcode-auth-lease-` + hex.EncodeToString(sum[:])[:16]
	}
	return endpoint, filepath.Join(dir, "run", "mcode-auth-lease-v1.cap"), nil
}

type leaseResult struct {
	Status      any    `json:"status"`
	Generation  any    `json:"generation"`
	ExpiresAtMs any    `json:"expiresAtMs"`
	AccessToken string `json:"accessToken"`
}

func (r leaseResult) expires() time.Time {
	ms, _ := r.ExpiresAtMs.(float64)
	return time.UnixMilli(int64(ms))
}

func leaseRequest(ctx context.Context, dataDir string, request map[string]any, timeout time.Duration) (leaseResult, error) {
	var none leaseResult
	endpoint, capFile, err := leaseEndpoint(dataDir)
	if err != nil {
		return none, err
	}
	raw, err := os.ReadFile(capFile)
	if err != nil {
		return none, leaseErr("BROKER_UNAVAILABLE", fmt.Sprintf("Cannot read capability file %s. "+
			"Is the MiniMax Code desktop app installed and logged in on this machine? (%v)", capFile, errors.Unwrap(err)))
	}
	capability := strings.TrimSpace(string(raw))
	if !leaseCapability.MatchString(capability) {
		return none, leaseErr("BROKER_UNAVAILABLE", "Capability file has unexpected content.")
	}
	request["version"], request["capability"] = 1, capability
	request["requestId"] = fmt.Sprintf("9r-%s-%s", request["method"], strconv.FormatInt(time.Now().UnixMilli(), 36))
	payload, err := json.Marshal(request)
	if err != nil || len(payload) > leaseMaxFrame {
		return none, leaseErr("INVALID_REQUEST", "Frame payload out of bounds.")
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var conn io.ReadWriteCloser
	if runtime.GOOS == "windows" {
		conn, err = os.OpenFile(endpoint, os.O_RDWR, 0)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "unix", endpoint)
	}
	if err != nil {
		return none, leaseErr("BROKER_UNAVAILABLE", fmt.Sprintf("Cannot reach auth broker at %s: %v. Is the MiniMax Code desktop app running?", endpoint, err))
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()

	early := func() error {
		if ctx.Err() != nil {
			return leaseErr("BROKER_UNAVAILABLE", fmt.Sprintf("Broker did not respond within %dms.", timeout.Milliseconds()))
		}
		return leaseErr("BROKER_UNAVAILABLE", "Broker closed the connection early.")
	}
	if _, err := conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(payload))), payload...)); err != nil {
		return none, early()
	}
	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return none, early()
	}
	n := binary.BigEndian.Uint32(head[:])
	if n == 0 || n > leaseMaxFrame {
		return none, leaseErr("PROTOCOL_MISMATCH", "Broker sent an invalid frame length.")
	}
	frame := make([]byte, n)
	if _, err := io.ReadFull(conn, frame); err != nil {
		return none, early()
	}
	if !json.Valid(frame) {
		return none, leaseErr("PROTOCOL_MISMATCH", "Broker sent a non-JSON frame.")
	}
	var resp struct {
		OK     bool        `json:"ok"`
		Result leaseResult `json:"result"`
		Error  struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(frame, &resp)
	if !resp.OK {
		if _, known := leaseMessages[resp.Error.Code]; !known {
			resp.Error.Code = "INTERNAL_ERROR"
		}
		return none, leaseErr(resp.Error.Code, "")
	}
	return resp.Result, nil
}

// MiniMaxLeaseStatus asks the broker for its state without leasing a token.
func MiniMaxLeaseStatus(ctx context.Context, dataDir string) (map[string]any, error) {
	r, err := leaseRequest(ctx, dataDir, map[string]any{"method": "status"}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for k, v := range map[string]any{"status": r.Status, "generation": r.Generation, "expiresAtMs": r.ExpiresAtMs} {
		if v != nil {
			out[k] = v
		}
	}
	return out, nil
}

// CheckMiniMaxLease takes one lease to prove that the broker can serve.
func CheckMiniMaxLease(ctx context.Context, dataDir string) error {
	_, err := takeLease(ctx, dataDir)
	return err
}

func takeLease(ctx context.Context, dataDir string) (leaseResult, error) {
	r, err := leaseRequest(ctx, dataDir, map[string]any{"method": "lease", "minValidityMs": leaseMinValidity.Milliseconds()}, 10*time.Second)
	if err == nil && r.AccessToken == "" {
		err = leaseErr("INTERNAL_ERROR", "")
	}
	return r, err
}

// leaseManager caches the token of one data directory. Its lock makes
// concurrent requests share one lease call.
type leaseManager struct {
	mu     sync.Mutex
	cached leaseResult
}

var leaseManagers sync.Map // data dir → *leaseManager

func leaseManagerOf(call port.UpstreamCall) (*leaseManager, string) {
	dir := MiniMaxDataDir(psdString(call, "mcodeDataDir"))
	m, _ := leaseManagers.LoadOrStore(dir, &leaseManager{})
	return m.(*leaseManager), dir
}

func (m *leaseManager) token(ctx context.Context, dataDir string, now time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cached.AccessToken != "" && m.cached.expires().Sub(now) > leaseMargin {
		return m.cached.AccessToken, nil
	}
	// Other requests wait for this lease: one client leaving must not fail it.
	r, err := takeLease(context.WithoutCancel(ctx), dataDir)
	if err != nil {
		return "", err
	}
	m.cached = r
	return r.AccessToken, nil
}

// invalidate drops the token upstream rejected, unless it was replaced already.
func (m *leaseManager) invalidate(token string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cached.AccessToken == token {
		m.cached = leaseResult{}
	}
}
