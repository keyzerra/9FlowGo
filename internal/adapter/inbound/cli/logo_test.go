package cli

import (
	"io"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestLogoFramesKeepTheirSize(t *testing.T) {
	seen := map[string]bool{}
	for at := time.Duration(0); at < 25*time.Second; at += logoFrame {
		lines := logo(at)
		if len(lines) != logoHeight/2 {
			t.Fatalf("%v: %d lines", at, len(lines))
		}
		for i, l := range lines {
			if n := utf8.RuneCountInString(plain(l)); n != logoWidth {
				t.Fatalf("%v: line %d has %d columns", at, i, n)
			}
		}
		seen[strings.Join(lines, "\n")] = true
	}
	if len(seen) < 100 {
		t.Errorf("only %d different frames", len(seen))
	}
	for i, l := range logoShape {
		if len(l) != logoWidth {
			t.Errorf("shape line %d has %d columns", i, len(l))
		}
	}
	for at, want := range map[time.Duration]float64{0: 0, 1700 * time.Millisecond: 1, time.Hour: idleLevel} {
		if got := waterLevel(at); got < want-0.01 || got > want+0.01 {
			t.Errorf("level at %v = %v, want %v", at, got, want)
		}
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) has(text string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Contains(l.b.String(), text)
}

func (l *lockedBuffer) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Len()
}

// The logo moves while the menu waits for a key, and never after it: what is
// asked next must not be written over.
func TestLogoStopsWithTheMenu(t *testing.T) {
	in, keyboard := io.Pipe()
	out := &lockedBuffer{}
	ui, _ := keys()
	ui.in.Reset(in)
	ui.out = out
	chosen := make(chan int)
	go func() {
		n, _ := ui.Choose(View{Title: "T", Rows: []Row{{"one", ""}, {"two", ""}}})
		chosen <- n
	}()
	time.Sleep(100 * time.Millisecond)
	first := out.len()
	for i := 0; i < 50 && out.len() == first; i++ {
		time.Sleep(logoFrame)
	}
	if out.len() == first {
		t.Error("the logo does not move")
	}
	_, _ = keyboard.Write([]byte("j"))
	_, _ = keyboard.Write([]byte("\r"))
	if n := <-chosen; n != 1 {
		t.Errorf("chose %d", n)
	}
	last := out.len()
	time.Sleep(3 * logoFrame)
	if out.len() != last {
		t.Error("the logo moves after the menu")
	}
}

func TestLogoGivesWay(t *testing.T) {
	for rows, want := range map[int]bool{5: true, 20: false} {
		ui, out := keys("\r")
		if _, err := ui.Choose(View{Title: "T", Rows: make([]Row, rows)}); err != nil {
			t.Fatal(err)
		}
		if got := strings.ContainsAny(out.String(), "█▀▄"); got != want {
			t.Errorf("%d rows: logo %v", rows, got)
		}
		if water := strings.ContainsAny(out.String(), "▁▂▃"); water == want {
			t.Errorf("%d rows: line of water %v", rows, water)
		}
	}
}

func TestUpdateScreen(t *testing.T) {
	ui, _ := keys()
	out := &lockedBuffer{}
	ui.out = out
	p := ui.UpdateScreen("0.1.0", "v0.2.0")
	p.Say("Fetching the release manifest…")
	p.Say("Downloading 0.2.0… 45%")
	for range 100 { // the water takes a moment to get there
		if p.percentShown() == 45 {
			break
		}
		time.Sleep(logoFrame)
	}
	time.Sleep(2 * logoFrame)
	p.Close()
	size := out.len()
	last := beforeClear(t, out.b.String())
	for _, want := range []string{"0.1.0 → 0.2.0", " 45%", " Download", "  Check"} {
		if !strings.Contains(last, want) {
			t.Errorf("no %q in\n%s", want, last)
		}
	}
	time.Sleep(3 * logoFrame)
	if out.len() != size {
		t.Error("still drawing after Close")
	}
	p.Close() // twice is fine

	for message, want := range map[string]int{"Downloading 1… 100%": 1, "Verified (SHA-256).": 2, "Installed 1.": 3, "Restarting…": 3} {
		q := &Progress{ui: NewPlainUI(strings.NewReader(""), io.Discard)}
		if q.Say(message); q.step != want || q.percent != 100 {
			t.Errorf("%s = step %d, %d%%", message, q.step, q.percent)
		}
	}
}

func TestUninstallScreenDrains(t *testing.T) {
	ui, _ := keys()
	out := &lockedBuffer{}
	ui.out = out
	p := ui.UninstallScreen([]string{"One", "Two"}, "Note.")
	p.Step(0)
	p.Step(1)
	p.Finish()
	all := out.b.String()
	wet := "\x1b[38;5;" + waterColor + "m█"
	if _, first, _ := strings.Cut(all, "\x1b[2J"); !strings.Contains(first, wet) || !strings.Contains(first, "One") {
		t.Error("no water at first")
	}
	if last := beforeClear(t, all); !strings.Contains(last, "✓ Two") || !strings.Contains(last, "100%") {
		t.Errorf("last screen:\n%s", last)
	}
	if ui.leaving == nil || ui.leaving() != 0 {
		t.Error("the logo fills again")
	}
}

// beforeClear is what was on the screen when it was given back.
func beforeClear(t *testing.T, written string) string {
	return screenOf(t, written[:strings.LastIndex(written, "\x1b[H\x1b[2J")])
}

func (p *Progress) percentShown() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return int(p.shown*100 + 0.5)
}
