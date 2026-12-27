package dashauth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Sign-in with an API key (9FlowGo only). It opens the portal, which shows the
// holder their own key and nothing else. Such a session is not a dashboard
// session: Verify refuses its method, so every route of the dashboard, also
// one added later, stays closed to it.

const keyMethod = "apikey"

// keyGen ties a session to the key's value without carrying it.
func keyGen(k *access.APIKey) string {
	sum := sha256.Sum256([]byte("portal\x00" + k.Key))
	return b64.EncodeToString(sum[:12])
}

func (s *Service) keyLoginOn(ctx context.Context) (bool, error) {
	if s.Keys == nil {
		return false, nil
	}
	cfg, err := s.Repo.Get(ctx)
	return cfg.KeyLogin, err
}

// KeyLogin signs the holder of an API key in to the portal.
func (s *Service) KeyLogin(ctx context.Context, ip, raw string) (string, error) {
	on, err := s.keyLoginOn(ctx)
	if err != nil {
		return "", err
	}
	if !on {
		return "", &LoginError{Err: shared.ErrForbidden, Message: "Sign-in with an API key is turned off."}
	}
	// Counted apart from the password: a key that works must not clear the
	// failed password attempts, and wrong keys must not lock the owner out.
	now, who := s.Clock.Now(), "key:"+ip
	locked := func() error {
		wait := s.Limiter.Locked(who, now)
		if wait <= 0 {
			return nil
		}
		return &LoginError{Err: shared.ErrTooManyRequests, RetryAfter: wait,
			Message: fmt.Sprintf("Too many failed attempts. Try again in %ds.", int(wait.Seconds()+0.999))}
	}
	if err := locked(); err != nil {
		return "", err
	}
	k, err := s.Keys.GetByKey(ctx, raw)
	if err != nil && !errors.Is(err, shared.ErrNotFound) {
		return "", err
	}
	if err != nil || raw == "" {
		left := s.Limiter.Fail(who, now)
		if err := locked(); err != nil {
			return "", err
		}
		return "", &LoginError{Err: shared.ErrUnauthorized, Remaining: left,
			Message: fmt.Sprintf("Invalid API key. %d attempt(s) left before lockout.", left)}
	}
	s.Limiter.Success(who)
	switch {
	case !k.Active:
		return "", &LoginError{Err: shared.ErrForbidden, Message: "This API key is paused."}
	case k.Usable(now) != nil:
		return "", &LoginError{Err: shared.ErrForbidden, Message: "This API key has expired."}
	case !k.Dashboard:
		return "", &LoginError{Err: shared.ErrForbidden, Message: "This API key may not sign in. Ask its owner to allow it."}
	}
	return s.issue(Claims{Method: keyMethod, Sub: k.ID, Gen: keyGen(k)})
}

// VerifyKey returns the key of a portal session. The key is read every time,
// so pausing, deleting or expiring it, or taking the permission away, ends
// the session at once.
func (s *Service) VerifyKey(ctx context.Context, token string) (*access.APIKey, bool) {
	c, ok := s.parse(token)
	if !ok || c.Method != keyMethod || c.Sub == "" {
		return nil, false
	}
	if on, err := s.keyLoginOn(ctx); err != nil || !on {
		return nil, false
	}
	k, err := s.Keys.Get(ctx, c.Sub)
	if err != nil || !k.Dashboard || k.Usable(s.Clock.Now()) != nil || c.Gen != keyGen(k) {
		return nil, false
	}
	return k, true
}
