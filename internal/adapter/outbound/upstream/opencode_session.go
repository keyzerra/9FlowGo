package upstream

import (
	"crypto/rand"
	"regexp"
	"time"
)

// OpenCode session ids — port of generateSessionId in
// open-sse/executors/opencode-zen.js. The System One handler stamps every
// OpenCode request with one (systemoneCore.js), and upstream decodes the
// prefix: it is the bitwise complement of time_ms*0x1000 + counter, low 48
// bits, hex, like the official CLI. A counter that is not small answers 403
// FreeTierError, so it stays pinned to 1, as in the original.

const openCodeBase62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

const openCodeSessionPrefixMask = uint64(1)<<48 - 1

// OpenCodeSessionRE matches a well-formed session id (OPENCODE_SESSION_RE).
var OpenCodeSessionRE = regexp.MustCompile(`^ses_[0-9a-f]{12}[0-9A-Za-z]{14}$`)

const openCodeHex = "0123456789abcdef"

// openCodeDescendingTimeHex renders the 12-hex session prefix for a time in
// milliseconds and a counter (descendingTimeHex).
func openCodeDescendingTimeHex(timeMS int64, counter uint64) string {
	v := ^(uint64(timeMS)*0x1000 + counter) & openCodeSessionPrefixMask
	out := make([]byte, 12)
	for i := 11; i >= 0; i-- {
		out[i] = openCodeHex[v&0xf]
		v >>= 4
	}
	return string(out)
}

// openCodeUnstableRandom is the 14-character base62 suffix (unstableRandom).
func openCodeUnstableRandom() string {
	b := make([]byte, 14)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand does not fail in practice; a zeroed suffix is still a
		// syntactically valid id, which beats dropping the header.
		for i := range b {
			b[i] = 0
		}
	}
	out := make([]byte, 14)
	for i, c := range b {
		out[i] = openCodeBase62[int(c)%62]
	}
	return string(out)
}

// GenerateOpenCodeSessionID returns a fresh x-opencode-session value.
func GenerateOpenCodeSessionID(t time.Time) string {
	return "ses_" + openCodeDescendingTimeHex(t.UnixMilli(), 1) + openCodeUnstableRandom()
}

// isOpenCodeProvider reports whether a provider's System One lane is one of
// OpenCode's (OPENCODE_PROVIDERS in systemoneCore.js).
func isOpenCodeProvider(id string) bool {
	return id == "opencode" || id == "opencode-zen"
}
