// Port of 9router open-sse/executors/chatgpt-web/sentinel.js — pure-Node
// Sentinel client for chatgpt.com. Three layers gate a /backend-api call:
//  1. `chat-requirements/prepare` wants an `OpenAI-Sentinel-Chat-Requirements-
//     Prepare-Token` (`gAAAAAC` + base64 of a 24-slot browser fingerprint).
//  2. `chat-requirements` may demand proof-of-work: brute-force a counter until
//     the FNV-1a hash of `seed + base64(fingerprint)` sorts below `difficulty`.
//  3. It may also demand a Turnstile VM challenge — NOT solved here; callers
//     fall back to the browser path when it is enforced.
package upstream

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"time"
)

const (
	sentinelPreparePrefix = "gAAAAAC"
	sentinelProofPrefix   = "gAAAAAB"
	sentinelProofSuffix   = "~S"
	sentinelMaxPowIter    = 500000
)

// sentinelHeaders names the sentinel header keys.
var sentinelHeaders = map[string]string{
	"prepare":      "OpenAI-Sentinel-Chat-Requirements-Prepare-Token",
	"requirements": "OpenAI-Sentinel-Chat-Requirements-Token",
	"proof":        "OpenAI-Sentinel-Proof-Token",
	"turnstile":    "OpenAI-Sentinel-Turnstile-Token",
}

var sentinelScriptCandidates = []string{
	"https://chatgpt.com/cdn/assets/685809.dec86dcdc1.js",
	"https://chatgpt.com/cdn/assets/399565.a1117ca8b4.js",
}

var sentinelDocumentKeys = []string{"cookie", "domain", "readyState", "title", "URL", "charset", "location"}
var sentinelWindowKeys = []string{"caches", "crypto", "fetch", "indexedDB", "localStorage", "origin"}
var sentinelNavPrototypes = []string{"userAgent", "language", "hardwareConcurrency"}

// sentinelHash is Sentinel's 32-bit hash: FNV-1a with three avalanche rounds,
// 8 hex chars.
func sentinelHash(input string) string {
	var h uint32 = 0x811c9dc5
	for i := 0; i < len(input); i++ {
		h ^= uint32(input[i])
		h = h * 0x01000193
	}
	h ^= h >> 16
	h *= 0x85ebca6b
	h ^= h >> 13
	h *= 0xc2b2ae35
	h ^= h >> 16
	return fmt.Sprintf("%08x", h)
}

func sentinelRandPick(list []string) string {
	return list[rand.Intn(len(list))]
}

// buildSentinelFingerprint mirrors buildFingerprint: the 24-slot fingerprint
// array the bundle hashes.
func buildSentinelFingerprint(userAgent string) []any {
	navKey := sentinelRandPick(sentinelNavPrototypes)
	return []any{
		1280 + 800, // screen width + height
		time.Now().Format("Mon Jan 02 2006 15:04:05 GMT-0700 (MST)"), // new Date().toString()
		nil, // performance.memory.jsHeapSizeLimit
		0,   // PoW counter (overwritten)
		userAgent,
		sentinelRandPick(sentinelScriptCandidates),
		nil, // document build id
		"en-US",
		"en-US,en",
		0,                             // elapsed ms (overwritten)
		navKey + "\u2212" + userAgent, // U+2212 MINUS SIGN
		sentinelRandPick(sentinelDocumentKeys),
		sentinelRandPick(sentinelWindowKeys),
		0, // performance.now()
		randomUUID(),
		"",                  // search-param keys
		8,                   // hardwareConcurrency
		0,                   // performance.timeOrigin
		0, 0, 0, 0, 0, 0, 0, // feature probes
	}
}

// encodeSentinelFingerprint base64-encodes the JSON of the 24-slot array.
func encodeSentinelFingerprint(slots []any) string {
	b, _ := json.Marshal(slots)
	return base64.StdEncoding.EncodeToString(b)
}

// buildSentinelPrepareToken mirrors buildPrepareToken: `gAAAAAC…`.
func buildSentinelPrepareToken(userAgent string) string {
	slots := buildSentinelFingerprint(userAgent)
	slots[3] = 1
	slots[9] = 0
	return sentinelPreparePrefix + encodeSentinelFingerprint(slots)
}

// solveSentinelProofOfWork mirrors solveProofOfWork: `gAAAAAB<base64>~S`.
func solveSentinelProofOfWork(seed, difficulty, userAgent string) (string, error) {
	if seed == "" || difficulty == "" {
		return "", fmt.Errorf("ChatGPT sentinel asked for proof of work without seed/difficulty")
	}
	slots := buildSentinelFingerprint(userAgent)
	for counter := 0; counter < sentinelMaxPowIter; counter++ {
		slots[3] = counter
		encoded := encodeSentinelFingerprint(slots)
		hash := sentinelHash(seed + encoded)
		if strings.Compare(hash[:len(difficulty)], difficulty) <= 0 {
			return sentinelProofPrefix + encoded + sentinelProofSuffix, nil
		}
	}
	return "", fmt.Errorf("ChatGPT sentinel proof of work exhausted its iteration budget")
}

// turnstileRequiredError is thrown when the server demands the Turnstile VM
// challenge (browser-only).
type turnstileRequiredError struct{}

func (turnstileRequiredError) Error() string {
	return "ChatGPT requires the Turnstile challenge — falling back to the browser path"
}
func (turnstileRequiredError) code() string { return "TURNSTILE_REQUIRED" }
