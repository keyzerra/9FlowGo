// Port of 9router open-sse/lib/deepseek-pow.js, deepseek-pow-hash.js and
// executors/deepseek-web/pow.js — DeepSeekHashV1 proof of work (SHA3-256 with
// round 0 skipped) and challenge fetching.
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

const (
	dsPowAlgorithm     = "DeepSeekHashV1"
	dsPowMaxDifficulty = 250000
	dsPowMaxSaltLen    = 1024
	dsPowMaxWorkers    = 2
	dsPowDefaultTOMS   = 10000
	dsPowMaxTOMS       = 30000
	dsPowBlock         = 136
	dsPowRounds        = 23
)

var (
	dsPowChallengeRe = regexp.MustCompile(`(?i)^[a-f0-9]{64}$`)
	dsPowAbortedErr  = errors.New("DeepSeek PoW computation aborted")

	dsPowMu     sync.Mutex
	dsPowActive int
)

type dsPowValidated struct {
	challenge  string
	prefix     string
	difficulty int64
}

func dsUtf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

func dsSafeInt(v any, min, max int64) (int64, bool) {
	f, ok := v.(float64)
	if !ok {
		switch x := v.(type) {
		case int:
			f, ok = float64(x), true
		case int64:
			f, ok = float64(x), true
		default:
			return 0, false
		}
	}
	if f != float64(int64(f)) || f <= -9007199254740992 || f >= 9007199254740992 {
		return 0, false
	}
	n := int64(f)
	if n < min || n > max {
		return 0, false
	}
	return n, true
}

func dsValidatePowChallenge(algorithm, challenge, salt string, difficulty, expireAt int64) (dsPowValidated, error) {
	if algorithm != dsPowAlgorithm {
		return dsPowValidated{}, fmt.Errorf("Unsupported DeepSeek PoW algorithm: %s", algorithm)
	}
	if !dsPowChallengeRe.MatchString(challenge) {
		return dsPowValidated{}, errors.New("DeepSeek PoW challenge must be a 64-character SHA3-256 hex digest")
	}
	if sl := dsUtf16Len(salt); sl < 1 || sl > dsPowMaxSaltLen {
		return dsPowValidated{}, fmt.Errorf("DeepSeek PoW salt must contain 1-%d characters", dsPowMaxSaltLen)
	}
	if difficulty < 1 || difficulty > dsPowMaxDifficulty {
		return dsPowValidated{}, fmt.Errorf("DeepSeek PoW difficulty must be an integer from 1 to %d", dsPowMaxDifficulty)
	}
	if expireAt < 0 {
		return dsPowValidated{}, errors.New("DeepSeek PoW expiry must be a non-negative safe integer")
	}
	return dsPowValidated{
		challenge:  strings.ToLower(challenge),
		prefix:     fmt.Sprintf("%s_%d_", salt, expireAt),
		difficulty: difficulty,
	}, nil
}

// ── Keccak-f[1600] (23 rounds, round 0 skipped) ─────────────────────────────

var (
	dsPi    [24]int
	dsRotl  [24]int
	dsIotaH [24]uint32
	dsIotaL [24]uint32
)

func init() {
	r := uint64(1)
	x, y := 1, 0
	for round := 0; round < 24; round++ {
		nx := y
		ny := (2*x + 3*y) % 5
		x, y = nx, ny
		dsPi[round] = 2 * (5*y + x)
		dsRotl[round] = (((round + 1) * (round + 2)) / 2) % 64
		var t uint64
		for j := 0; j < 7; j++ {
			r = ((r << 1) ^ ((r >> 7) * 0x71)) % 256
			if r&2 != 0 {
				t ^= 1 << ((1 << j) - 1)
			}
		}
		dsIotaH[round] = uint32(t & 0xFFFFFFFF)
		dsIotaL[round] = uint32((t >> 32) & 0xFFFFFFFF)
	}
}

func dsShl32(a uint32, s int) uint32 { return a << (uint(s) & 31) }
func dsShr32(a uint32, s int) uint32 { return a >> (uint(s) & 31) }

func dsRotlSH(h, l uint32, s int) uint32 { return dsShl32(h, s) | dsShr32(l, 32-s) }
func dsRotlSL(h, l uint32, s int) uint32 { return dsShl32(l, s) | dsShr32(h, 32-s) }
func dsRotlBH(h, l uint32, s int) uint32 { return dsShl32(l, s-32) | dsShr32(h, 64-s) }
func dsRotlBL(h, l uint32, s int) uint32 { return dsShl32(h, s-32) | dsShr32(l, 64-s) }

func dsRotlH(h, l uint32, s int) uint32 {
	if s > 32 {
		return dsRotlBH(h, l, s)
	}
	return dsRotlSH(h, l, s)
}

func dsRotlL(h, l uint32, s int) uint32 {
	if s > 32 {
		return dsRotlBL(h, l, s)
	}
	return dsRotlSL(h, l, s)
}

func dsKeccakP(s *[50]uint32, rounds int) {
	var b [10]uint32
	for round := 24 - rounds; round < 24; round++ {
		for x := 0; x < 10; x++ {
			b[x] = s[x] ^ s[x+10] ^ s[x+20] ^ s[x+30] ^ s[x+40]
		}
		for x := 0; x < 10; x += 2 {
			idx1 := (x + 8) % 10
			idx0 := (x + 2) % 10
			b0 := b[idx0]
			b1 := b[idx0+1]
			th := dsRotlH(b0, b1, 1) ^ b[idx1]
			tl := dsRotlL(b0, b1, 1) ^ b[idx1+1]
			for y := 0; y < 50; y += 10 {
				s[x+y] ^= th
				s[x+y+1] ^= tl
			}
		}
		curH := s[2]
		curL := s[3]
		for t := 0; t < 24; t++ {
			shift := dsRotl[t]
			th := dsRotlH(curH, curL, shift)
			tl := dsRotlL(curH, curL, shift)
			pi := dsPi[t]
			curH = s[pi]
			curL = s[pi+1]
			s[pi] = th
			s[pi+1] = tl
		}
		for y := 0; y < 50; y += 10 {
			b0 := s[y]
			b1 := s[y+1]
			b2 := s[y+2]
			b3 := s[y+3]
			s[y] ^= (^s[y+2]) & s[y+4]
			s[y+1] ^= (^s[y+3]) & s[y+5]
			s[y+2] ^= (^s[y+4]) & s[y+6]
			s[y+3] ^= (^s[y+5]) & s[y+7]
			s[y+4] ^= (^s[y+6]) & s[y+8]
			s[y+5] ^= (^s[y+7]) & s[y+9]
			s[y+6] ^= (^s[y+8]) & b0
			s[y+7] ^= (^s[y+9]) & b1
			s[y+8] ^= (^b0) & b2
			s[y+9] ^= (^b1) & b3
		}
		s[0] ^= dsIotaH[round]
		s[1] ^= dsIotaL[round]
	}
}

func dsXorByte(s *[50]uint32, pos int, v byte) {
	s[pos>>2] ^= uint32(v) << (8 * (uint(pos) & 3))
}

func dsStateByte(s *[50]uint32, pos int) byte {
	return byte(s[pos>>2] >> (8 * (uint(pos) & 3)))
}

func dsParseChallengeTarget(challenge string) ([32]byte, bool) {
	var target [32]byte
	if len(challenge) != 64 {
		return target, false
	}
	for i := 0; i < 32; i++ {
		n, err := strconv.ParseUint(challenge[i*2:i*2+2], 16, 8)
		if err != nil {
			return target, false
		}
		target[i] = byte(n)
	}
	return target, true
}

// dsDigestNonce computes the DeepSeekHashV1 digest for prefix + nonce. Used by
// tests to build target challenges.
func dsDigestNonce(prefix string, nonce int64) [32]byte {
	var state [50]uint32
	pos := 0
	for _, ch := range []byte(prefix) {
		dsXorByte(&state, pos, ch)
		pos++
		if pos == dsPowBlock {
			dsKeccakP(&state, dsPowRounds)
			pos = 0
		}
	}
	for _, ch := range []byte(strconv.FormatInt(nonce, 10)) {
		dsXorByte(&state, pos, ch)
		pos++
		if pos == dsPowBlock {
			dsKeccakP(&state, dsPowRounds)
			pos = 0
		}
	}
	dsXorByte(&state, pos, 0x06)
	dsXorByte(&state, dsPowBlock-1, 0x80)
	dsKeccakP(&state, dsPowRounds)
	var out [32]byte
	for i := range out {
		out[i] = dsStateByte(&state, i)
	}
	return out
}

func dsFindPowNonceCtx(ctx context.Context, prefix, challenge string, difficulty int64) (int64, bool) {
	target, ok := dsParseChallengeTarget(challenge)
	if !ok {
		return -1, true
	}
	var state [50]uint32
	pos := 0
	for _, ch := range []byte(prefix) {
		dsXorByte(&state, pos, ch)
		pos++
		if pos == dsPowBlock {
			dsKeccakP(&state, dsPowRounds)
			pos = 0
		}
	}
	snapState := state
	snapPos := pos
	for nonce := int64(0); nonce < difficulty; nonce++ {
		if nonce&1023 == 0 && ctx != nil && ctx.Err() != nil {
			return -1, false
		}
		st := snapState
		p := snapPos
		for _, ch := range []byte(strconv.FormatInt(nonce, 10)) {
			dsXorByte(&st, p, ch)
			p++
			if p == dsPowBlock {
				dsKeccakP(&st, dsPowRounds)
				p = 0
			}
		}
		dsXorByte(&st, p, 0x06)
		dsXorByte(&st, dsPowBlock-1, 0x80)
		dsKeccakP(&st, dsPowRounds)
		match := true
		for i := 0; i < 32; i++ {
			if dsStateByte(&st, i) != target[i] {
				match = false
				break
			}
		}
		if match {
			return nonce, true
		}
	}
	return -1, true
}

func dsFindDeepSeekPowNonce(prefix, challenge string, difficulty int64) int64 {
	nonce, _ := dsFindPowNonceCtx(nil, prefix, challenge, difficulty)
	return nonce
}

// solveDeepSeekPowAsync mirrors solveDeepSeekPowAsync (worker capacity,
// abortable, timeout). timeoutMs <= 0 uses the 10s default.
func solveDeepSeekPowAsync(ctx context.Context, algorithm, challenge, salt string, difficulty, expireAt int64, timeoutMs int) (int64, error) {
	validated, err := dsValidatePowChallenge(algorithm, challenge, salt, difficulty, expireAt)
	if err != nil {
		return -1, err
	}
	if ctx != nil && ctx.Err() != nil {
		return -1, dsPowAbortedErr
	}
	if timeoutMs == 0 {
		timeoutMs = dsPowDefaultTOMS
	}
	dsPowMu.Lock()
	if dsPowActive >= dsPowMaxWorkers {
		dsPowMu.Unlock()
		return -1, fmt.Errorf("DeepSeek PoW worker capacity reached (%d)", dsPowMaxWorkers)
	}
	if timeoutMs < 1 || timeoutMs > dsPowMaxTOMS {
		dsPowMu.Unlock()
		return -1, fmt.Errorf("DeepSeek PoW timeout must be an integer from 1 to %dms", dsPowMaxTOMS)
	}
	dsPowActive++
	dsPowMu.Unlock()
	defer func() {
		dsPowMu.Lock()
		if dsPowActive > 0 {
			dsPowActive--
		}
		dsPowMu.Unlock()
	}()

	workCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				cancel()
			case <-workCtx.Done():
			}
		}()
	}
	type answer struct {
		nonce int64
		ok    bool
	}
	resCh := make(chan answer, 1)
	go func() {
		n, ok := dsFindPowNonceCtx(workCtx, validated.prefix, validated.challenge, validated.difficulty)
		resCh <- answer{n, ok}
	}()

	timer := time.NewTimer(time.Duration(timeoutMs) * time.Millisecond)
	defer timer.Stop()
	select {
	case res := <-resCh:
		if !res.ok {
			return -1, dsPowAbortedErr
		}
		return res.nonce, nil
	case <-timer.C:
		cancel()
		return -1, fmt.Errorf("DeepSeek PoW computation exceeded %dms", timeoutMs)
	case <-ctxDone(ctx):
		cancel()
		return -1, dsPowAbortedErr
	}
}

func ctxDone(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	return ctx.Done()
}

// ── Challenge request ───────────────────────────────────────────────────────

type dsPowChallenge struct {
	Algorithm  string
	Challenge  string
	Salt       string
	Signature  string
	Difficulty int64
	ExpireAt   int64
	TargetPath string
}

func (e *HTTPExecutor) dsRequestPowChallenge(ctx context.Context, call port.UpstreamCall, accessToken, targetPath string) (*dsPowChallenge, error) {
	payload, _ := json.Marshal(map[string]any{"target_path": targetPath})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dsPowChallengeURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	for k, v := range dsFakeHeaders {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := e.send(ctx, call, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("create_pow_challenge HTTP %d", resp.StatusCode)
	}
	raw, err := dsReadAllDecoded(resp)
	if err != nil {
		return nil, err
	}
	var j map[string]any
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, errors.New("Invalid DeepSeek PoW challenge")
	}
	var chosen any
	if data := obj(j["data"]); data != nil {
		if biz := obj(data["biz_data"]); biz != nil {
			if v, ok := biz["challenge"]; ok && v != nil {
				chosen = v
			}
		}
	}
	if chosen == nil {
		if biz := obj(j["biz_data"]); biz != nil {
			if v, ok := biz["challenge"]; ok && v != nil {
				chosen = v
			}
		}
	}
	candidate := map[string]any{}
	if cm := obj(chosen); cm != nil {
		for k, v := range cm {
			candidate[k] = v
		}
	}
	candidate["target_path"] = targetPath

	algorithm, okA := candidate["algorithm"].(string)
	challenge, okC := candidate["challenge"].(string)
	salt, okS := candidate["salt"].(string)
	signature, okSig := candidate["signature"].(string)
	difficulty, okD := dsSafeInt(candidate["difficulty"], 1, 9007199254740991)
	expireAt, okE := dsSafeInt(candidate["expire_at"], 0, 9007199254740991)
	path, okP := candidate["target_path"].(string)
	if !okA || !okC || !okS || !okSig || !okD || !okE || !okP {
		return nil, errors.New("Invalid DeepSeek PoW challenge")
	}
	return &dsPowChallenge{
		Algorithm: algorithm, Challenge: challenge, Salt: salt, Signature: signature,
		Difficulty: difficulty, ExpireAt: expireAt, TargetPath: path,
	}, nil
}
