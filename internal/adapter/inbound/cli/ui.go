package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
)

// The colours come from the fixed palette: themes change the basic ones, and
// green may then be anything.
const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	red    = "\x1b[38;5;203m"
	green  = "\x1b[38;5;78m"
	yellow = "\x1b[38;5;221m"
	accent = "\x1b[38;5;79m"
)

const slogan = "High Performance AI Routing Infrastructure"

// errClosed ends every menu: the input is gone.
var errClosed = errors.New("input closed")

// UI draws menus chosen with the arrow keys and asks questions. Without a
// terminal it lists numbered choices and reads a number per line.
type UI struct {
	in  *bufio.Reader
	out io.Writer
	fd  int // -1: not a real terminal, no mode to switch
	tty bool

	// Interrupt runs on Ctrl+C in a menu, after the terminal is restored.
	Interrupt func()

	mu    sync.Mutex
	saved *term.State

	// screen orders what the menu and the moving logo write.
	screen sync.Mutex
	moving chan struct{} // closed to stop the logo
	once   sync.Once
	since  time.Time // see start
}

// NewUI uses the terminal of the process.
func NewUI() *UI {
	u := &UI{in: bufio.NewReader(os.Stdin), out: os.Stdout, fd: int(os.Stdin.Fd())}
	u.tty = Interactive()
	if u.tty {
		enableVT()
	}
	u.Interrupt = func() { os.Exit(130) }
	return u
}

// NewPlainUI lists numbered choices on out and reads the answers from in.
func NewPlainUI(in io.Reader, out io.Writer) *UI {
	return &UI{in: bufio.NewReader(in), out: out, fd: -1, Interrupt: func() {}}
}

// Interactive reports whether a person sits at the terminal.
func Interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("TERM") != "dumb"
}

// Restore gives the terminal back as it was. It is safe to call at any time.
func (u *UI) Restore() {
	u.still()
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.saved != nil {
		_ = term.Restore(u.fd, u.saved)
		u.saved = nil
	}
	if u.tty {
		fmt.Fprint(u.out, "\x1b[?25h")
	}
}

func (u *UI) raw() {
	if u.fd < 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if st, err := term.MakeRaw(u.fd); err == nil {
		u.saved = st
		fmt.Fprint(u.out, "\x1b[?25l")
	}
}

// still stops the logo where it is.
func (u *UI) still() {
	u.screen.Lock()
	defer u.screen.Unlock()
	if u.moving != nil {
		close(u.moving)
		u.moving = nil
	}
}

const (
	logoFrame = 90 * time.Millisecond
	logoRest  = 2 * time.Minute // nobody is looking any more
)

// move keeps the logo in motion until still. Only its own cells are written.
func (u *UI) move() {
	u.screen.Lock()
	defer u.screen.Unlock()
	if u.moving != nil || os.Getenv("FLOWGO_NO_ANIMATION") != "" {
		return
	}
	stop := make(chan struct{})
	u.moving = stop
	go func() {
		tick, rest := time.NewTicker(logoFrame), time.After(logoRest)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-rest:
				return
			case <-tick.C:
			}
			u.screen.Lock()
			if u.moving == stop {
				var b strings.Builder
				for i, l := range logo(time.Since(u.start())) {
					fmt.Fprintf(&b, "\x1b[%d;%dH%s", logoTop+i+1, logoLeft+1, l)
				}
				fmt.Fprint(u.out, b.String())
			}
			u.screen.Unlock()
		}
	}()
}

// logoTime is the moment of the animation to draw.
func (u *UI) logoTime() time.Duration {
	if os.Getenv("FLOWGO_NO_ANIMATION") != "" {
		return time.Hour
	}
	return time.Since(u.start())
}

// start is when the logo appeared first. After an update it goes on with the
// full logo the old version left behind.
func (u *UI) start() time.Time {
	u.once.Do(func() {
		u.since = time.Now()
		if os.Getenv(UpdatedFrom) != "" {
			u.since = u.since.Add(-logoFull)
		}
	})
	return u.since
}

// Begin starts the clock of the logo.
func (u *UI) Begin() { u.start() }

// UpdatedFrom names the variable that tells a new version which one it
// replaced a moment ago.
const UpdatedFrom = "FLOWGO_UPDATED_FROM"

// Splash shows a screen that needs no answer, until the returned function is
// called.
func (u *UI) Splash(v View) (stop func()) {
	if !u.tty {
		return func() {}
	}
	u.Clear()
	fmt.Fprint(u.out, "\x1b[?25l")
	if u.draw(v, nil, 0, "") {
		u.move()
	}
	return func() {
		u.still()
		u.Clear()
		fmt.Fprint(u.out, "\x1b[?25h")
	}
}

// Row is one choice. Note is shown dimmed behind the label.
type Row struct{ Label, Note string }

// View is one menu screen.
type View struct {
	Title  string
	Path   []string // menus above this one
	Header []string
	Logo   bool // the moving logo beside title and header, where there is room
	Rows   []Row
	Start  int
	Filter bool // typing narrows the list
	Back   string
	Tone   func(note string) string // colour of a note, "" for dimmed
}

// Choose shows v and returns the chosen row, or -1 for back.
func (u *UI) Choose(v View) (int, error) {
	if v.Back == "" {
		v.Back = "back"
	}
	if !u.tty {
		return u.chooseNumber(v)
	}
	u.raw()
	defer u.Restore()
	sel, query := v.Start, ""
	for {
		shown := match(v.Rows, query)
		sel = max(0, min(sel, len(shown)-1))
		if u.draw(v, shown, sel, query) {
			u.move()
		} else {
			u.still()
		}
		k, r, err := u.key()
		if err != nil {
			return -1, errClosed
		}
		switch k {
		case keyUp:
			if sel--; sel < 0 {
				sel = len(shown) - 1
			}
		case keyDown:
			if sel++; sel >= len(shown) {
				sel = 0
			}
		case keyPageUp:
			sel -= 10
		case keyPageDown:
			sel += 10
		case keyHome:
			sel = 0
		case keyEnd:
			sel = len(shown) - 1
		case keyEnter:
			if len(shown) > 0 {
				return shown[sel], nil
			}
		case keyEsc:
			if query != "" {
				query, sel = "", 0
				continue
			}
			return -1, nil
		case keyInterrupt:
			u.Restore()
			u.Interrupt()
			return -1, errClosed
		case keyBackspace:
			if query != "" {
				_, n := utf8.DecodeLastRuneInString(query)
				query, sel = query[:len(query)-n], 0
			}
		case keyRune:
			if v.Filter {
				query, sel = query+string(r), 0
				continue
			}
			switch {
			case r == 'k':
				sel = (sel + len(shown) - 1) % max(1, len(shown))
			case r == 'j':
				sel = (sel + 1) % max(1, len(shown))
			case r == 'q':
				return -1, nil
			case r >= '1' && r <= '9' && int(r-'1') < len(shown):
				sel = int(r - '1')
			}
		}
	}
}

func match(rows []Row, query string) []int {
	words := strings.Fields(strings.ToLower(query))
	out := make([]int, 0, len(rows))
next:
	for i, r := range rows {
		text := strings.ToLower(r.Label + " " + r.Note)
		for _, w := range words {
			if !strings.Contains(text, w) {
				continue next
			}
		}
		out = append(out, i)
	}
	return out
}

// Where the logo stands on the screen, counted from 0.
const (
	logoTop  = 1
	logoLeft = 2
	logoGap  = 4
)

// beside puts text to the right of the logo, in the middle of its height.
func beside(art, text []string) []string {
	first := max(0, (len(art)-len(text))/2)
	out := make([]string, 0, max(len(art), first+len(text)))
	for i := range max(len(art), first+len(text)) {
		l := strings.Repeat(" ", logoWidth)
		if i < len(art) {
			l = art[i]
		}
		if at := i - first; at >= 0 && at < len(text) {
			l += strings.Repeat(" ", logoGap) + text[at]
		}
		out = append(out, strings.Repeat(" ", logoLeft)+l)
	}
	return out
}

// draw paints the screen and reports whether the logo is on it.
func (u *UI) draw(v View, shown []int, sel int, query string) bool {
	width, height := u.size()
	lines := []string{""}
	title := bold + accent + clean(v.Title) + reset
	if len(v.Path) > 0 {
		title = dim + clean(strings.Join(v.Path, " › ")) + " › " + reset + title
	}
	withLogo := v.Logo && width >= 64 && height >= logoTop+logoHeight/2+len(v.Rows)+5
	if withLogo {
		text := []string{title, dim + slogan + reset}
		if len(v.Header) > 0 {
			text = append(append(text, ""), v.Header...)
		}
		lines = append(append(lines, beside(logo(u.logoTime()), text)...), "")
	} else {
		lines = append(lines, "  "+title, "")
		for _, h := range v.Header {
			lines = append(lines, "  "+h)
		}
		if len(v.Header) > 0 {
			lines = append(lines, "")
		}
	}
	if v.Filter {
		q := clean(query) + "▏"
		if query == "" {
			q = "▏" + dim + "type to search" + reset
		}
		lines = append(lines, "  Search: "+q, "")
	}
	room := max(3, height-len(lines)-3)
	from := 0
	if len(shown) > room {
		from = max(0, min(sel-room/2, len(shown)-room))
	}
	col := 0 // the notes start in one column
	for _, i := range shown {
		if n := utf8.RuneCountInString(clean(v.Rows[i].Label)); v.Rows[i].Note != "" {
			col = max(col, min(n, max(20, width*3/5)))
		}
	}
	for i := from; i < min(len(shown), from+room); i++ {
		r := v.Rows[shown[i]]
		label, note := clean(r.Label), clean(r.Note)
		if note != "" {
			tone := dim
			if v.Tone != nil {
				tone = firstNonEmpty(v.Tone(note), dim)
			}
			if r := []rune(label); len(r) > col {
				label = string(r[:col-1]) + "…"
			}
			note = strings.Repeat(" ", col-utf8.RuneCountInString(label)+3) + tone + note + reset
		}
		if i == sel {
			lines = append(lines, accent+bold+"  › "+label+reset+note)
		} else {
			lines = append(lines, "    "+label+note)
		}
	}
	if len(shown) == 0 && len(v.Rows) > 0 {
		lines = append(lines, "    "+dim+"nothing found"+reset)
	}
	help := "↑↓ move   Enter choose   Esc " + v.Back
	if len(shown) > room {
		help += fmt.Sprintf("   %d of %d", sel+1, len(shown))
	}
	if len(v.Rows) > 0 {
		lines = append(lines, "", "  "+dim+help+reset)
	}

	u.paint(lines, width)
	return withLogo
}

func (u *UI) size() (width, height int) {
	if u.fd >= 0 {
		if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 && h > 0 {
			return w, h
		}
	}
	return 80, 24
}

// paint replaces the whole screen, line by line so that it does not flicker.
func (u *UI) paint(lines []string, width int) {
	var b strings.Builder
	b.WriteString("\x1b[H")
	for i, l := range lines {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(cut(l, width-1) + "\x1b[K")
	}
	b.WriteString("\x1b[J")
	u.screen.Lock()
	defer u.screen.Unlock()
	fmt.Fprint(u.out, b.String())
}

// cut shortens a line to n columns; colour codes take no room.
func cut(s string, n int) string {
	var b strings.Builder
	cols, esc := 0, false
	for _, r := range s {
		switch {
		case r == '\x1b':
			esc = true
		case esc:
			esc = r != 'm'
		default:
			if cols == n-1 {
				return b.String() + "…" + reset
			}
			cols++
		}
		b.WriteRune(r)
	}
	return b.String()
}

// clean drops control characters: names come from the server.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func (u *UI) chooseNumber(v View) (int, error) {
	fmt.Fprintf(u.out, "\n== %s ==\n", clean(strings.Join(append(append([]string{}, v.Path...), v.Title), " › ")))
	for _, h := range v.Header {
		fmt.Fprintln(u.out, plain(h))
	}
	for i, r := range v.Rows {
		fmt.Fprintf(u.out, "  %d) %s\n", i+1, strings.TrimSpace(clean(r.Label)+"  "+clean(r.Note)))
	}
	fmt.Fprintf(u.out, "  0) %s\n", v.Back)
	for {
		a, err := u.Ask("> ")
		if err != nil {
			return -1, err
		}
		n, err := strconv.Atoi(a)
		switch {
		case a == "q" || err == nil && n == 0:
			return -1, nil
		case err == nil && n >= 1 && n <= len(v.Rows):
			return n - 1, nil
		case a != "":
			fmt.Fprintln(u.out, "unknown choice")
		}
	}
}

func plain(s string) string {
	var b strings.Builder
	esc := false
	for _, r := range s {
		switch {
		case r == '\x1b':
			esc = true
		case esc:
			esc = r != 'm'
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

type key int

const (
	keyNone key = iota
	keyRune
	keyUp
	keyDown
	keyPageUp
	keyPageDown
	keyHome
	keyEnd
	keyEnter
	keyEsc
	keyBackspace
	keyInterrupt
)

// key reads one key press.
func (u *UI) key() (key, rune, error) {
	r, _, err := u.in.ReadRune()
	if err != nil {
		return keyNone, 0, err
	}
	switch r {
	case '\r', '\n':
		return keyEnter, 0, nil
	case 3:
		return keyInterrupt, 0, nil
	case 8, 127:
		return keyBackspace, 0, nil
	case 0x1b:
		if u.in.Buffered() == 0 {
			return keyEsc, 0, nil
		}
		b, _ := u.in.ReadByte()
		if b != '[' && b != 'O' {
			return keyNone, 0, nil
		}
		seq := ""
		for u.in.Buffered() > 0 && len(seq) < 16 {
			c, _ := u.in.ReadByte()
			seq += string(rune(c))
			if c >= 0x40 && c <= 0x7e {
				break
			}
		}
		k := map[string]key{"A": keyUp, "B": keyDown, "H": keyHome, "F": keyEnd, "1~": keyHome, "4~": keyEnd, "5~": keyPageUp, "6~": keyPageDown}[seq]
		return k, 0, nil
	}
	if unicode.IsPrint(r) {
		return keyRune, r, nil
	}
	return keyNone, 0, nil
}

// Clear empties the screen.
func (u *UI) Clear() {
	if u.tty {
		fmt.Fprint(u.out, "\x1b[H\x1b[2J")
	}
}

// Ask reads a line.
func (u *UI) Ask(q string) (string, error) {
	fmt.Fprint(u.out, q)
	s, err := u.in.ReadString('\n')
	if err != nil && s == "" {
		return "", errClosed
	}
	return strings.TrimSpace(s), nil
}

// Secret reads a line without showing it.
func (u *UI) Secret(q string) (string, error) {
	if !u.tty || u.fd < 0 {
		return u.Ask(q)
	}
	fmt.Fprint(u.out, q)
	u.mu.Lock()
	u.saved, _ = term.GetState(u.fd) // a signal while typing turns the echo on again
	u.mu.Unlock()
	b, err := term.ReadPassword(u.fd)
	u.Restore()
	fmt.Fprintln(u.out)
	if err != nil {
		return "", errClosed
	}
	return strings.TrimSpace(string(b)), nil
}

// Confirm asks a yes/no question; the answer is no unless yes is typed.
func (u *UI) Confirm(q string) (bool, error) {
	a, err := u.Ask(clean(q) + " [y/N] ")
	a = strings.ToLower(a)
	return a == "y" || a == "yes", err
}

// Pause waits for Enter, so that a message can be read before the next menu.
func (u *UI) Pause() error {
	if !u.tty {
		return nil
	}
	_, err := u.Ask("\n" + dim + "Press Enter to go back" + reset)
	return err
}

func (u *UI) say(color, mark, format string, args ...any) {
	text := clean(fmt.Sprintf(format, args...))
	if !u.tty {
		fmt.Fprintln(u.out, text)
		return
	}
	fmt.Fprintln(u.out, color+mark+reset+" "+text)
}

// OK, Warn and Fail print one message.
func (u *UI) OK(format string, args ...any)   { u.say(green, "✓", format, args...) }
func (u *UI) Warn(format string, args ...any) { u.say(yellow, "!", format, args...) }
func (u *UI) Fail(format string, args ...any) { u.say(red, "✗", format, args...) }

// copyText puts text on the clipboard with the tool the desktop has.
func copyText(text string) bool {
	tools := [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}}
	switch runtime.GOOS {
	case "darwin":
		tools = [][]string{{"pbcopy"}}
	case "windows":
		tools = [][]string{{"clip"}}
	}
	for _, t := range tools {
		if t[0] == "wl-copy" && os.Getenv("WAYLAND_DISPLAY") == "" {
			continue
		}
		c := exec.Command(t[0], t[1:]...)
		c.Stdin = strings.NewReader(text)
		if c.Run() == nil {
			return true
		}
	}
	return false
}
