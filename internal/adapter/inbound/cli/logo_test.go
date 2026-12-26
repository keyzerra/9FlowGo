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
		n, _ := ui.Choose(View{Title: "T", Logo: true, Rows: []Row{{"one", ""}, {"two", ""}}})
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
	for name, v := range map[string]View{
		"too many rows": {Title: "T", Logo: true, Rows: make([]Row, 20)},
		"not asked for": {Title: "T", Rows: []Row{{"one", ""}}},
	} {
		ui, out := keys("\r")
		if _, err := ui.Choose(v); err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(out.String(), "█▀▄") {
			t.Errorf("%s: logo shown", name)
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
		if out.has(" 45%") {
			break
		}
		time.Sleep(logoFrame)
	}
	time.Sleep(2 * logoFrame)
	p.Close()
	size := out.len()
	screens := strings.Split(out.b.String(), "\x1b[H")
	last := plain(strings.NewReplacer("\x1b[K", "", "\x1b[J", "").Replace(screens[len(screens)-2]))
	for _, want := range []string{"0.1.0 → 0.2.0", " 45%", "› Download", "  Check"} {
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
	screens := strings.Split(out.b.String(), "\x1b[H")
	show := func(s string) string { return plain(strings.NewReplacer("\x1b[K", "", "\x1b[J", "").Replace(s)) }
	wet := "\x1b[38;5;" + waterColor + "m█"
	first, last := screens[2], screens[len(screens)-2]
	if !strings.Contains(first, wet) || !strings.Contains(show(first), "› One") {
		t.Errorf("first screen:\n%s", show(first))
	}
	if strings.Contains(last, wet) || !strings.Contains(show(last), "✓ Two") || !strings.Contains(show(last), "100%") {
		t.Errorf("last screen:\n%s", show(last))
	}
}
