package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"math/rand/v2"
	"os"
	"strings"
	"sync"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
)

// proxyRoute resolves the outbound proxy for one call. Priority (as the
// original): the connection's proxy pool (or, for no-auth providers, the
// provider's pool), a proxy URL saved on the connection itself, then the
// global outbound proxy setting, then nil (transport default: HTTP(S)_PROXY /
// NO_PROXY). "No pool" on a connection only skips the pool.
func (s *ChatService) proxyRoute(ctx context.Context, st settings.Settings, p catalog.Provider,
	conn *connection.Connection) *port.ProxyRoute {

	var global *port.ProxyRoute
	if st.OutboundProxyEnabled && st.OutboundProxyURL != "" {
		if u, err := proxypool.NormalizeURL(st.OutboundProxyURL); err == nil {
			global = &port.ProxyRoute{URL: u, NoProxy: cmp.Or(strings.TrimSpace(st.OutboundNoProxy), os.Getenv("NO_PROXY"), os.Getenv("no_proxy"))}
		}
	}
	poolID := ""
	if conn != nil {
		poolID = strings.TrimSpace(conn.Option(proxypool.OptionKey, ""))
	} else if ps, ok := st.ProviderStrategies[p.ID]; ok {
		poolID = strings.TrimSpace(ps.ProxyPoolID)
		if ps.RotateStrategy != "" && ps.RotateStrategy != "none" {
			if id := s.rotatePool(ctx, p.ID, ps.RotateStrategy); id != "" {
				poolID = id
			}
		}
	}
	strict := false
	if poolID != "" && poolID != proxypool.None && s.d.ProxyPools != nil {
		pool, err := s.d.ProxyPools.Get(ctx, poolID)
		if err != nil {
			s.d.Logger.Warn("proxy pool lookup failed; using default route", "pool", poolID, "err", err)
		} else {
			// A strict pool keeps its guarantee even when unusable.
			strict = pool.Strict
			if pool.Usable() {
				u, err := pool.Endpoint()
				if err != nil { // the executor refuses it, or goes direct if the pool allows that
					s.d.Logger.Warn("proxy pool has an unusable URL", "pool", pool.Name, "err", err)
					u = pool.ProxyURL
				}
				return &port.ProxyRoute{URL: u, NoProxy: pool.NoProxy, Strict: strict, Relay: pool.IsRelay(), RelaySecret: pool.RelaySecret, Next: global}
			}
		}
	}
	if u, noProxy := ownProxy(conn); u != "" {
		if n, err := proxypool.NormalizeURL(u); err == nil {
			return &port.ProxyRoute{URL: n, NoProxy: noProxy, Strict: strict, Next: global}
		}
	}
	if strict {
		return (&port.ProxyRoute{Strict: true, Next: global}).Bypassed()
	}
	return global
}

// ownProxy is a proxy URL saved on the connection itself, the way older
// 9router versions did before there were pools.
func ownProxy(conn *connection.Connection) (url, noProxy string) {
	if conn == nil {
		return "", ""
	}
	var psd struct {
		Enabled bool   `json:"connectionProxyEnabled"`
		URL     string `json:"connectionProxyUrl"`
		NoProxy string `json:"connectionNoProxy"`
	}
	if raw := conn.Options[connection.OAuthPSDOptionsKey]; raw == "" || json.Unmarshal([]byte(raw), &psd) != nil || !psd.Enabled {
		return "", ""
	}
	return strings.TrimSpace(psd.URL), psd.NoProxy
}

// poolRotation keeps the round-robin position per provider (in memory, like
// 9router's rotateState: it resets on restart).
type poolRotation struct {
	mu  sync.Mutex
	idx map[string]int
}

// rotatePool picks one active proxy pool for a no-auth provider
// (9router connectionProxy.js pickProxyPoolId).
func (s *ChatService) rotatePool(ctx context.Context, provider, strategy string) string {
	if s.d.ProxyPools == nil {
		return ""
	}
	pools, err := s.d.ProxyPools.List(ctx)
	if err != nil {
		s.d.Logger.Warn("proxy pool list failed; rotation skipped", "err", err)
		return ""
	}
	var ids []string
	for _, pl := range pools {
		if pl.Usable() {
			ids = append(ids, pl.ID)
		}
	}
	switch {
	case len(ids) == 0:
		return ""
	case len(ids) == 1:
		return ids[0]
	case strategy == "round-robin":
		s.rotation.mu.Lock()
		defer s.rotation.mu.Unlock()
		if s.rotation.idx == nil {
			s.rotation.idx = map[string]int{}
		}
		i, seen := s.rotation.idx[provider]
		if !seen {
			i = -1
		}
		i = (i + 1) % len(ids)
		s.rotation.idx[provider] = i
		return ids[i]
	case strategy == "random":
		return ids[rand.IntN(len(ids))]
	}
	return ids[0]
}
