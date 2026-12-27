package cli

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRobotFramesKeepTheirSize(t *testing.T) {
	for name, act := range map[string]func(time.Duration) pose{"waking": waking, "seeYou": seeYou, "asleep": fallingAsleep} {
		seen := map[string]bool{}
		for at := time.Duration(0); at < 8*time.Second; at += sceneFrame {
			lines := act(at).draw()
			if len(lines) != robotHeight/2 {
				t.Fatalf("%s %v: %d lines", name, at, len(lines))
			}
			for i, l := range lines {
				if n := utf8.RuneCountInString(plain(l)); n != robotWidth {
					t.Fatalf("%s %v: line %d has %d columns", name, at, i, n)
				}
			}
			seen[strings.Join(lines, "\n")] = true
		}
		if len(seen) < 6 {
			t.Errorf("%s: only %d different frames", name, len(seen))
		}
	}
	// It wakes up from dry to full, and goes to sleep the other way round.
	dry := "\x1b[38;5;" + dryColor + "m"
	for _, c := range []struct {
		r    pose
		want bool
	}{{waking(0), true}, {waking(welcomeTime), false}, {seeYou(0), false}, {fallingAsleep(0), false}, {fallingAsleep(sleepTime), true}} {
		if got := strings.Contains(strings.Join(c.r.draw(), ""), dry); got != c.want {
			t.Errorf("%+v: dry %v", c.r, got)
		}
	}
}

func TestRobotGreetsAndLeaves(t *testing.T) {
	ui, _ := keys()
	out := &lockedBuffer{}
	ui.out = out
	ui.Welcome("9FlowGo 1", "Starting…")()
	if s := beforeClear(t, out.b.String()); !strings.Contains(s, "9FlowGo 1") || !strings.Contains(s, "Starting…") || !strings.ContainsAny(s, "█") {
		t.Errorf("welcome:\n%s", s)
	}
	if level := waterLevel(ui.logoTime()); level < 0.9 {
		t.Errorf("the logo starts again at %v", level)
	}
	ui.SeeYou("Still running")
	if s := beforeClear(t, out.b.String()); !strings.Contains(s, "See you!") {
		t.Errorf("goodbye:\n%s", s)
	}
	worked := false
	ui.Farewell("Stopping…", "Stopped", func() { worked = true })
	if s := beforeClear(t, out.b.String()); !worked || !strings.Contains(s, "Stopping…") {
		t.Errorf("worked %v, farewell:\n%s", worked, s)
	}
	for _, want := range []string{"Still running", "Stopped"} {
		if !out.has(want) {
			t.Errorf("no %q", want)
		}
	}
	size := out.len()
	time.Sleep(3 * sceneFrame)
	if out.len() != size {
		t.Error("still drawing")
	}
}

func TestRobotCanStayAway(t *testing.T) {
	t.Setenv("FLOWGO_NO_ANIMATION", "1")
	ui, out := keys()
	since := time.Now()
	ui.Welcome("9FlowGo", "")()
	ui.SeeYou("Still running")
	if took := time.Since(since); took > time.Second {
		t.Errorf("took %v", took)
	}
	if s := out.String(); strings.ContainsAny(s, "█▀▄") || !strings.Contains(s, "Still running") {
		t.Errorf("%q", s)
	}
}
