package cli

import (
	"bufio"
	"bytes"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

// keys gives a UI in arrow-key mode that reads the given presses. Each press
// is one read, as from a terminal: that is how Esc is told from an arrow.
func keys(press ...string) (*UI, *bytes.Buffer) {
	out := &bytes.Buffer{}
	return &UI{in: bufio.NewReader(&presses{press}), out: out, fd: -1, tty: true, Interrupt: func() {}}, out
}

type presses struct{ left []string }

func (p *presses) Read(b []byte) (int, error) {
	if len(p.left) == 0 {
		return 0, errors.New("no more keys")
	}
	n := copy(b, p.left[0])
	p.left = p.left[1:]
	return n, nil
}

func TestChooseWithKeys(t *testing.T) {
	const up, down, enter, esc = "\x1b[A", "\x1b[B", "\r", "\x1b"
	rows := []Row{{"one", ""}, {"two", "second"}, {"three", ""}}
	for name, tc := range map[string]struct {
		press  []string
		filter bool
		want   int
	}{
		"first":              {[]string{enter}, false, 0},
		"down":               {[]string{down, enter}, false, 1},
		"application arrows": {[]string{"\x1bOB", enter}, false, 1},
		"up wraps":           {[]string{up, enter}, false, 2},
		"down wraps":         {[]string{down, down, down, enter}, false, 0},
		"end":                {[]string{"\x1b[F", enter}, false, 2},
		"number":             {[]string{"3", enter}, false, 2},
		"esc":                {[]string{down, esc}, false, -1},
		"q":                  {[]string{"q"}, false, -1},
		"other keys":         {[]string{"\x1b[15~", "\t", "x", enter}, false, 0},
		"search":             {[]string{"t", "h", enter}, true, 2},
		"search in the note": {[]string{"second", enter}, true, 1},
		"search corrected":   {[]string{"x", "\x7f", "two", enter}, true, 1},
		"search, nothing":    {[]string{"zzz", enter, esc, enter}, true, 0},
	} {
		ui, _ := keys(tc.press...)
		if got, err := ui.Choose(View{Title: "T", Rows: rows, Filter: tc.filter}); err != nil || got != tc.want {
			t.Errorf("%s = %d, %v; want %d", name, got, err, tc.want)
		}
	}
	interrupted := false
	ui, _ := keys("\x03")
	ui.Interrupt = func() { interrupted = true }
	if _, err := ui.Choose(View{Rows: rows}); !errors.Is(err, errClosed) || !interrupted {
		t.Errorf("Ctrl+C: %v, interrupted %v", err, interrupted)
	}
	ui, _ = keys()
	if _, err := ui.Choose(View{Rows: rows}); !errors.Is(err, errClosed) {
		t.Errorf("end of input: %v", err)
	}
}

// Names come from providers and other people: they must not steer the
// terminal, and a long list stays on the screen.
func TestDrawIsSafeAndFits(t *testing.T) {
	ui, out := keys("\x1b[F", "\r")
	rows := []Row{{Label: "bad\x1b[2Jname\nnext", Note: strings.Repeat("long ", 60)}}
	for range 100 {
		rows = append(rows, Row{Label: "row"})
	}
	if n, _ := ui.Choose(View{Title: "T", Rows: rows}); n != 100 {
		t.Fatalf("chose %d", n)
	}
	if strings.Contains(out.String(), "\x1b[2J") {
		t.Error("a name cleared the screen")
	}
	for i, screen := range strings.Split(out.String(), "\x1b[H")[1:] {
		lines := strings.Split(screen, "\r\n")
		if len(lines) > 24 {
			t.Errorf("screen %d has %d lines", i, len(lines))
		}
		for _, l := range lines {
			if n := utf8.RuneCountInString(plain(strings.NewReplacer("\x1b[K", "", "\x1b[J", "").Replace(l))); n > 80 {
				t.Errorf("line of %d columns: %q", n, l)
			}
		}
	}
}

func TestPlainChoice(t *testing.T) {
	out := &bytes.Buffer{}
	ui := NewPlainUI(strings.NewReader("9\nabc\n2\n0\n"), out)
	v := View{Title: "T", Rows: []Row{{"one", ""}, {"two", ""}}}
	for _, want := range []int{1, -1} {
		if n, err := ui.Choose(v); err != nil || n != want {
			t.Errorf("chose %d, %v; want %d", n, err, want)
		}
	}
	if _, err := ui.Choose(v); !errors.Is(err, errClosed) {
		t.Errorf("end of input: %v", err)
	}
	if n := strings.Count(out.String(), "unknown choice"); n != 2 {
		t.Errorf("%d answers refused", n)
	}
}

func TestNotesAlignAndShowState(t *testing.T) {
	ui, out := keys("\r")
	rows := []Row{{"short", "active"}, {strings.Repeat("a long name ", 8), "error"}, {"off", "off"}}
	if _, err := ui.Choose(View{Title: "T", Rows: rows, Tone: stateTone}); err != nil {
		t.Fatal(err)
	}
	at := map[int]bool{}
	for note, color := range map[string]string{"active": green, "error": red, "off": dim} {
		for _, l := range strings.Split(out.String(), "\r\n") {
			if before, _, ok := strings.Cut(l, color+note+reset); ok {
				at[utf8.RuneCountInString(plain(before))] = true
				note = ""
				break
			}
		}
		if note != "" {
			t.Errorf("%s not shown in its colour", note)
		}
	}
	if len(at) != 1 {
		t.Errorf("notes start in columns %v", at)
	}
}
