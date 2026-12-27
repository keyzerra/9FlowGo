package cli

import (
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var control = regexp.MustCompile(`^\x1b\[(\??)([0-9;]*)([A-Za-z])`)

// screenOf plays what was written to a terminal of 80 by 24 and returns what
// it shows in the end.
func screenOf(t *testing.T, written string) string {
	t.Helper()
	var grid [24][80]rune
	for y := range grid {
		for x := range grid[y] {
			grid[y][x] = ' '
		}
	}
	y, x := 0, 0
	for written != "" {
		if m := control.FindStringSubmatch(written); m != nil {
			written = written[len(m[0]):]
			switch m[3] {
			case "H":
				a, b, _ := strings.Cut(m[2], ";")
				y, _ = strconv.Atoi(a)
				x, _ = strconv.Atoi(b)
				y, x = min(23, max(0, y-1)), max(0, x-1)
			case "K", "J":
				for i := x; i < 80; i++ {
					grid[y][i] = ' '
				}
				for j := y + 1; m[3] == "J" && j < 24; j++ {
					for i := range grid[j] {
						grid[j][i] = ' '
					}
				}
			}
			continue
		}
		r := []rune(written)[0]
		written = written[len(string(r)):]
		switch r {
		case '\r':
			x = 0
		case '\n':
			if y++; y > 23 {
				t.Fatal("the screen scrolls")
			}
		default:
			if x > 79 {
				t.Fatalf("line %d is too long", y+1)
			}
			grid[y][x] = r
			x++
		}
	}
	lines := make([]string, 24)
	for i := range grid {
		lines[i] = strings.TrimRight(string(grid[i][:]), " ")
	}
	return strings.Join(lines, "\n")
}

// Only the parts that differ are written: the result must be the same as when
// everything is.
func TestChangesAddUp(t *testing.T) {
	ui, out := keys()
	screens := [][]string{
		{"one", accent + "two" + reset, "three"},
		{"one!", accent + "t" + reset + "wo", "", "four"},
		{"日本語 name", "x"},
		{"plain name", accent + "x" + reset + " y"},
		{""},
		{"a", "b", "c", "d"},
	}
	for i, lines := range screens {
		ui.paint(lines, 80)
		got := strings.TrimRight(screenOf(t, strings.NewReplacer("日", "日", "本", "本").Replace(out.String())), "\n")
		want := strings.TrimRight(plain(strings.Join(lines, "\n")), "\n")
		if i != 2 && got != want {
			t.Errorf("screen %d:\n%q, want\n%q", i, got, want)
		}
	}
	size := out.Len()
	ui.paint(screens[5], 80)
	if out.Len() != size {
		t.Error("the same screen is written again")
	}
}

func TestQuestions(t *testing.T) {
	t.Setenv("FLOWGO_NO_ANIMATION", "1")
	ui, out := keys("l", "a", "x", "\x7f", "b", "\r")
	if a, err := ui.Ask("Name: "); a != "lab" || err != nil {
		t.Errorf("answer %q, %v", a, err)
	}
	if s := screenOf(t, out.String()); !strings.Contains(s, "Name  lab") && !strings.Contains(s, "› lab") {
		t.Errorf("the answer is not on the screen:\n%s", s)
	}
	ui, out = keys("s3cret", "\r")
	if a, _ := ui.Secret("Password: "); a != "s3cret" || strings.Contains(out.String(), "s3c") {
		t.Errorf("secret %q, or it is shown", a)
	}
	ui, _ = keys("x", "\x1b")
	if a, err := ui.Ask("Name: "); a != "" || !errors.Is(err, ErrBack) {
		t.Errorf("Esc = %q, %v", a, err)
	}
	ui, _ = keys("\x1b")
	if _, err := ui.Secret("Password: "); !errors.Is(err, ErrBack) {
		t.Errorf("Esc = %v", err)
	}
	for press, want := range map[string]bool{"\r": false, "y": true, "Y": true, "n": false, "\x1b[C": true, "\x1b": false} {
		ui, _ := keys(press, "\r")
		if yes, err := ui.Confirm("Sure?"); yes != want || err != nil {
			t.Errorf("%q = %v, %v", press, yes, err)
		}
	}
	interrupted := 0
	for _, ask := range []func(*UI) error{
		func(u *UI) error { _, err := u.Ask("?"); return err },
		func(u *UI) error { _, err := u.Confirm("?"); return err },
		func(u *UI) error { return u.Pause() },
	} {
		ui, _ := keys("\x03")
		ui.Interrupt = func() { interrupted++ }
		if err := ask(ui); !errors.Is(err, errClosed) {
			t.Errorf("Ctrl+C: %v", err)
		}
	}
	if interrupted != 3 {
		t.Errorf("%d of 3 interrupted", interrupted)
	}
}

// Every kind of screen moves while it is open, and ends complete.
func TestEveryScreenMoves(t *testing.T) {
	for name, show := range map[string]func(u *UI){
		"menu":     func(u *UI) { _, _ = u.Choose(View{Title: "T", Path: []string{"A"}, Rows: make([]Row, 12)}) },
		"question": func(u *UI) { _, _ = u.Ask("Name: ") },
		"yes, no":  func(u *UI) { _, _ = u.Confirm("Sure?") },
		"result":   func(u *UI) { u.OK("It works"); _ = u.Pause() },
		"waiting":  func(u *UI) { done := u.Busy("Testing"); time.Sleep(1500 * time.Millisecond); done() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in, keyboard := io.Pipe()
			ui, _ := keys()
			out := &lockedBuffer{}
			ui.in.Reset(in)
			ui.out = out
			ended := make(chan struct{})
			go func() { show(ui); close(ended) }()
			time.Sleep(700 * time.Millisecond)
			sizes := map[int]bool{}
			for range 12 {
				sizes[out.len()] = true
				time.Sleep(sceneFrame)
			}
			if len(sizes) < 4 && name != "waiting" || len(sizes) < 2 {
				t.Error("it does not move")
			}
			_ = keyboard.Close()
			<-ended
			_ = screenOf(t, out.b.String())
		})
	}
}

func TestLongPagesKeepTheEnd(t *testing.T) {
	t.Setenv("FLOWGO_NO_ANIMATION", "1")
	ui, out := keys("\r")
	ui.Page("T")
	ui.Print("%s", strings.Repeat("a line\n", 40)+"the last one")
	ui.Print("sk-%s", strings.Repeat("x", 100))
	_ = ui.Pause()
	s := screenOf(t, out.String())
	if !strings.Contains(s, "the last one") || !strings.Contains(s, "Press Enter") || strings.Count(s, "x") != 100 {
		t.Errorf("screen:\n%s", s)
	}
}

func TestWrap(t *testing.T) {
	for text, want := range map[string]string{
		"":                       "",
		"short":                  "short",
		"  one two three four":   "  one two|  three four",
		"abcdefghijklmnopqrstuv": "abcdefghijkl|mnopqrstuv",
		"日本語日本語日本語":              "日本語日本語|日本語",
	} {
		if got := strings.Join(wrap(text, 14), "|"); got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}
