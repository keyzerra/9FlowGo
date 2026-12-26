package tunnel

import (
	"context"
	"slices"
	"time"
)

// Watchdog timings (from 9router src/lib/tunnel/shared/watchdogConfig.js).
const (
	RestartCooldown      = 2 * time.Minute
	NetworkSettle        = 2500 * time.Millisecond
	WatchdogInterval     = time.Minute
	NetworkCheckInterval = 5 * time.Second
)

// forceReasons bypass the restart cooldown: one-shot transitions.
var forceReasons = map[string]bool{"startup": true, "netchange": true, "sleep": true, "sleep+netchange": true, "online": true, "unexpected-exit": true}

// Recover restarts every enabled tunnel whose process is not running (from
// 9router initializeApp.js safeRestartTunnel/safeRestartTailscale). A live
// process is trusted (it reconnects itself and keeps its URL); periodic
// ticks honour a cooldown; nothing restarts while offline.
func (s *Service) Recover(ctx context.Context, reason string) []string {
	st, err := s.Settings.Get(ctx)
	if err != nil || len(st.TunnelsEnabled) == 0 {
		return nil
	}
	force := forceReasons[reason]
	var restarted []string
	checkedOnline, online := false, true
	for _, d := range s.Drivers {
		name := d.Name()
		if !slices.Contains(st.TunnelsEnabled, name) || d.Running() {
			continue
		}
		if _, auto := s.Installers[name].(Downloader); !auto && !d.Available() {
			continue
		}
		s.mu.Lock()
		if s.lastRestart == nil {
			s.lastRestart = map[string]time.Time{}
		}
		last := s.lastRestart[name]
		s.mu.Unlock()
		if !force && s.Clock.Now().Sub(last) < RestartCooldown {
			continue
		}
		if s.Online != nil && !checkedOnline {
			online, checkedOnline = s.Online(ctx), true
		}
		if !online {
			return restarted
		}
		s.mu.Lock()
		s.lastRestart[name] = s.Clock.Now()
		s.mu.Unlock()
		if _, err := s.enable(ctx, name, false); err != nil {
			if s.Logger != nil {
				s.Logger.Warn("tunnel restart failed", "provider", name, "reason", reason, "err", err)
			}
			continue
		}
		restarted = append(restarted, name)
	}
	return restarted
}

// RunWatchdog restores enabled tunnels at startup, then checks them every
// minute and on network change, wake from sleep, or the offline→online edge.
// It returns when ctx is done.
func (s *Service) RunWatchdog(ctx context.Context) {
	s.Recover(ctx, "startup")
	watch := time.NewTicker(WatchdogInterval)
	defer watch.Stop()
	netTick := time.NewTicker(NetworkCheckInterval)
	defer netTick.Stop()
	fp := ""
	if s.Fingerprint != nil {
		fp = s.Fingerprint()
	}
	lastTick := time.Now()
	var lastOnline *bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-watch.C:
			s.Recover(ctx, "watchdog")
		case now := <-netTick.C:
			elapsed := now.Sub(lastTick)
			lastTick = now
			if st, err := s.Settings.Get(ctx); err != nil || len(st.TunnelsEnabled) == 0 {
				lastOnline = nil // nothing to keep up: no network checks either
				continue
			}
			changed := false
			if s.Fingerprint != nil {
				if cur := s.Fingerprint(); cur != fp {
					fp, changed = cur, true
				}
			}
			wasSleep := elapsed > NetworkCheckInterval*6
			online := true
			if s.Online != nil {
				online = s.Online(ctx)
			}
			edge := lastOnline != nil && !*lastOnline && online
			lastOnline = &online
			if !online || (!changed && !wasSleep && !edge) {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(NetworkSettle):
			}
			reason := "netchange"
			switch {
			case edge:
				reason = "online"
			case wasSleep && changed:
				reason = "sleep+netchange"
			case wasSleep:
				reason = "sleep"
			}
			s.Recover(ctx, reason)
		}
	}
}
