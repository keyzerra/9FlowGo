package pxrender

import (
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/tokensaver"
)

func TestMonitor(t *testing.T) {
	m := NewMonitor(t.TempDir())
	if h := m.Health(); h["healthy"] != true {
		t.Fatalf("health = %v", h)
	}
	m.Record(tokensaver.PxpipeEvent{Applied: true, Reason: "applied", ImageCount: 2, TokensBeforeEst: 1000, TokensAfterEst: 400, TokensSavedEst: 600, DurationMs: 10})
	m.Record(tokensaver.PxpipeEvent{Reason: "below_threshold"})
	m.Record(tokensaver.PxpipeEvent{Reason: "timeout"})
	st := m.Stats(10)
	all := st["windows"].(map[string]*totals)["today"]
	if all.Requests != 3 || all.Compressed != 1 || all.Errors != 1 || all.Bypassed != 1 || all.SavedPct != 60 {
		t.Fatalf("totals = %+v", all)
	}
	if evs := m.Events(2); len(evs) != 2 || evs[0].Reason != "timeout" {
		t.Fatalf("events = %+v", evs)
	}
	if !m.Stop() || !m.Paused() || m.Status()["running"] != false {
		t.Fatal("stop")
	}
	if m.Start()["running"] != true || m.Paused() {
		t.Fatal("start")
	}
}
