package oauth

import (
	"sync"
	"time"
)

// RefreshResultTTL mirrors the JS dedupRefresh cache TTL (10s): a recently
// refreshed token resolves to the cached result instead of a second exchange.
const RefreshResultTTL = 10 * time.Second

// dedupEntry is either an in-flight promise or a settled result.
type dedupEntry struct {
	promise   *dedupFuture
	result    *RefreshResult
	expiresAt time.Time
}

// dedupFuture is a single-flight in-flight refresh.
type dedupFuture struct {
	done chan struct{}
	res  *RefreshResult
}

// dedupCache mirrors dedupRefresh: concurrent callers for the same
// "provider:token" share one in-flight exchange and, within the TTL, reuse the
// settled result. Used where single-use or rotated refresh tokens must never be
// spent twice (MiniMax, Codex, OpenCode Console).
type dedupCache struct {
	mu sync.Mutex
	m  map[string]*dedupEntry
}

func newDedupCache() *dedupCache { return &dedupCache{m: map[string]*dedupEntry{}} }

// Do runs fn exactly once for a key within the TTL; concurrent callers share
// the in-flight result. fn returns the settled *RefreshResult (nil allowed).
func (c *dedupCache) Do(key string, fn func() *RefreshResult, now func() time.Time) *RefreshResult {
	c.mu.Lock()
	if e, ok := c.m[key]; ok {
		// Both fields are read while the lock is held: the goroutine that
		// settles this entry writes them under the same lock.
		if p := e.promise; p != nil {
			c.mu.Unlock()
			return p.wait()
		}
		if !now().After(e.expiresAt) {
			settled := e.result
			c.mu.Unlock()
			return settled
		}
		delete(c.m, key)
	}
	f := &dedupFuture{done: make(chan struct{})}
	c.m[key] = &dedupEntry{promise: f}
	c.mu.Unlock()

	res := fn()

	c.mu.Lock()
	if e, ok := c.m[key]; ok && e.promise == f {
		e.promise = nil
		e.result = res
		e.expiresAt = now().Add(RefreshResultTTL)
	}
	c.mu.Unlock()
	// The result must be in place before the waiters are released, or a
	// caller sharing this in-flight refresh reads a nil result.
	f.res = res
	close(f.done)
	return res
}

func (f *dedupFuture) wait() *RefreshResult {
	<-f.done
	return f.res
}
