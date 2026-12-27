// Package version reports the running version, whether a newer release
// exists and, when the operator configured an update manifest, installs it.
// Updates are only applied to a strictly newer version whose SHA-256 (and,
// when UPDATE_PUBLIC_KEY is set, ed25519 signature) verifies.
package version

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
)

// LatestSource returns the latest released version ("" when unknown).
type LatestSource interface {
	Latest(ctx context.Context) (string, error)
}

// Updater downloads, verifies and installs a newer binary in place.
type Updater interface {
	// Apply installs the newest release if it is newer than current and
	// returns the installed version ("" when already up to date).
	Apply(ctx context.Context, current string, progress func(string)) (string, error)
	// Signed reports whether releases must carry a valid signature.
	Signed() bool
}

// Info is returned by GET /api/version.
type Info struct {
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion"`
	HasUpdate      bool   `json:"hasUpdate"`
	CanSelfUpdate  bool   `json:"canSelfUpdate"`
	SignedUpdates  bool   `json:"signedUpdates,omitempty"`
	ReleasePage    string `json:"releasePage,omitempty"`
}

// SeenStore keeps the last version whose news the user has seen.
type SeenStore interface {
	Load() string // "" when none was kept, as before 0.1.4
	Save(version string) error
}

// JustUpdated reports whether this version is newer than the last one seen. A
// new installation starts with its own version as seen.
func (s *Service) JustUpdated() bool {
	if s.Seen == nil || parts(s.Current) == [3]int{} || s.greeted.Load() { // the latter in case Save fails
		return false
	}
	seen := s.Seen.Load()
	return seen == "" || Compare(s.Current, seen) > 0
}

// MarkSeen ends JustUpdated for this version.
func (s *Service) MarkSeen() error {
	if !s.JustUpdated() {
		return nil
	}
	s.greeted.Store(true)
	return s.Seen.Save(s.Current)
}

// Service caches the latest-version lookup for TTL.
type Service struct {
	Current string
	Source  LatestSource // optional
	Updater Updater      // optional: self-update
	Restart func()       // re-executes the process after an update
	Page    string       // where a newer release can be downloaded by hand
	Clock   port.Clock
	TTL     time.Duration
	Seen    SeenStore // optional

	updating  atomic.Bool
	greeted   atomic.Bool
	mu        sync.Mutex
	latest    string
	checked   bool
	fetchedAt time.Time
}

func (s *Service) Info(ctx context.Context) Info {
	info := Info{CurrentVersion: s.Current, CanSelfUpdate: s.Updater != nil, ReleasePage: s.Page}
	if s.Updater != nil {
		info.SignedUpdates = s.Updater.Signed()
		if r, ok := s.Updater.(interface{ Ready() bool }); ok && !r.Ready() {
			info.CanSelfUpdate = false // e.g. installed for all users: the file cannot be replaced
		}
	}
	if s.Source == nil {
		return info
	}
	ttl := s.TTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	// Offline must not mean a wait on every call: a failure counts as a check.
	s.mu.Lock()
	if !s.checked || s.Clock.Now().Sub(s.fetchedAt) > ttl {
		if v, err := s.Source.Latest(context.WithoutCancel(ctx)); err == nil && v != "" {
			s.latest = v
		}
		s.checked, s.fetchedAt = true, s.Clock.Now()
	}
	cached := s.latest
	s.mu.Unlock()
	info.LatestVersion = cached
	info.HasUpdate = cached != "" && Compare(cached, s.Current) > 0
	return info
}

// ErrNoUpdater is returned when self-update is not configured.
var ErrNoUpdater = errors.New("self-update is not configured (set UPDATE_MANIFEST_URL)")

// Update installs the newest release and, with restart, schedules a restart.
// Only one update runs at a time.
func (s *Service) Update(ctx context.Context, restart bool, progress func(string)) (string, error) {
	if s.Updater == nil {
		return "", ErrNoUpdater
	}
	if !s.updating.CompareAndSwap(false, true) {
		return "", errors.New("an update is already running")
	}
	defer s.updating.Store(false)
	v, err := s.Updater.Apply(ctx, s.Current, progress)
	if err != nil || v == "" {
		return v, err
	}
	if restart && s.Restart != nil {
		progress("Restarting…")
		go func() { time.Sleep(500 * time.Millisecond); s.Restart() }()
	}
	return v, nil
}

// Compare compares dotted numeric versions ("v1.2.3", "1.10.0-rc1"); a
// missing or non-numeric part counts as 0. A pre-release comes before the
// release it leads to; two of the same release count as equal.
func Compare(a, b string) int {
	pa, pb := parts(a), parts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] > pb[i] {
				return 1
			}
			return -1
		}
	}
	switch trialA, trialB := strings.Contains(a, "-"), strings.Contains(b, "-"); {
	case trialA && !trialB:
		return -1
	case trialB && !trialA:
		return 1
	}
	return 0
}

func parts(v string) [3]int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+ "); i >= 0 {
		v = v[:i]
	}
	var out [3]int
	for i, p := range strings.SplitN(v, ".", 3) {
		n, _ := strconv.Atoi(p)
		out[i] = n
	}
	return out
}
