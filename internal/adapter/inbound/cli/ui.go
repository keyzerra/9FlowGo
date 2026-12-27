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

	// screen guards the scene on show: see scene.go.
	screen    sync.Mutex
	moving    chan struct{} // closed to stop it
	frame     scene
	began     time.Time // when the scene appeared
	touched   time.Time // when a key changed it
	last      []string  // what is on the screen
	lastWidth int
	frames    int

	staged   bool // the screen is ours, not the shell's
	home     string
	title    string
	path     []string
	messages []message
	seen     string            // the menu shown before
	notes    map[string]string // and its notes
	leaving  func() float64    // how much water is left in the logo

	once  sync.Once
	since time.Time // see start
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

// logoTime is the moment of the animation to draw.
func (u *UI) logoTime() time.Duration {
	if calm() {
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
	u.play(func(age time.Duration) []string { return u.menu(v, nil, 0, "", age, age, nil) })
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
	Busy   string // something that is going on, below the header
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
	u.staged, u.messages = true, nil
	if len(v.Path) == 0 {
		u.home = v.Title
	}
	// The same menu again does not arrive anew: it shows what has changed.
	page := strings.Join(append(append([]string{}, v.Path...), v.Title), "\n")
	again, before, notes := page == u.seen, u.notes, map[string]string{}
	for _, r := range v.Rows {
		notes[r.Label] = r.Note
	}
	u.seen, u.notes = page, notes
	news := map[int]bool{}
	for i, r := range v.Rows {
		if note, ok := before[r.Label]; again && (!ok || note != r.Note) {
			news[i] = true
		}
	}

	u.raw()
	defer u.Restore()
	sel, query, moved, arrived := v.Start, "", time.Now(), again
	shown := match(v.Rows, "")
	sel = max(0, min(sel, len(shown)-1))
	u.play(func(age time.Duration) []string {
		fresh := news
		if age > 1200*time.Millisecond {
			fresh = nil
		}
		here := age
		if arrived {
			here = time.Hour
		}
		return u.menu(v, shown, sel, query, here, time.Since(moved), fresh)
	})
	for {
		k, r, err := u.key()
		if err != nil {
			return -1, errClosed
		}
		choice, done := -1, false
		u.touch(func() {
			was := sel
			choice, done = pressed(v, k, r, shown, &sel, &query)
			shown = match(v.Rows, query)
			if sel = max(0, min(sel, len(shown)-1)); sel != was {
				moved = time.Now()
			}
			arrived = true // nobody waits for rows to come in
		})
		if k == keyInterrupt {
			u.Restore()
			u.Interrupt()
			return -1, errClosed
		}
		if done {
			if choice >= 0 {
				u.title, u.path = strings.TrimPrefix(v.Rows[choice].Label, "+ "), append(append([]string{}, v.Path...), v.Title)
			}
			return choice, nil
		}
	}
}

// pressed is what a key does in a menu. done ends it with choice.
func pressed(v View, k key, r rune, shown []int, at *int, typed *string) (choice int, done bool) {
	sel, query := *at, *typed
	defer func() { *at, *typed = sel, query }()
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
			return shown[sel], true
		}
	case keyEsc:
		if query == "" {
			return -1, true
		}
		query, sel = "", 0
	case keyBackspace:
		if query != "" {
			_, n := utf8.DecodeLastRuneInString(query)
			query, sel = query[:len(query)-n], 0
		}
	case keyRune:
		switch {
		case v.Filter:
			query, sel = query+string(r), 0
		case r == 'k':
			sel = (sel + len(shown) - 1) % max(1, len(shown))
		case r == 'j':
			sel = (sel + 1) % max(1, len(shown))
		case r == 'q':
			return -1, true
		case r >= '1' && r <= '9' && int(r-'1') < len(shown):
			sel = int(r - '1')
		}
	}
	return -1, false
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

// menu is what a menu looks like. age is how long it is there, moved how long
// the choice is where it is; the notes of the rows in fresh have just changed.
func (u *UI) menu(v View, shown []int, sel int, query string, age, moved time.Duration, fresh map[int]bool) []string {
	width, height := u.size()
	extra := v.Header
	if v.Busy != "" {
		extra = append(append([]string{}, extra...), spinner(age)+" "+clean(v.Busy))
	}
	need := len(v.Rows) + 3
	if v.Filter {
		need += 2
	}
	lines := u.head(v.Title, v.Path, extra, need, u.logoTime())
	if v.Filter {
		q := clean(query) + caret(age)
		if query == "" {
			q = caret(age) + dim + "type to search" + reset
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
		// The rows come in from the right, one after the other.
		late := age - time.Duration(i-from)*min(35*time.Millisecond, 400*time.Millisecond/time.Duration(room))
		switch {
		case late < 0:
			lines = append(lines, "")
			continue
		case late < 2*sceneFrame:
			lines = append(lines, strings.Repeat(" ", 7-int(late/sceneFrame))+dim+label+reset)
			continue
		}
		if fresh[shown[i]] && (moved/(150*time.Millisecond))%2 == 0 {
			note = strings.Replace(note, clean(r.Note), bright+bold+clean(r.Note), 1)
		}
		if i == sel {
			lines = append(lines, "  "+marker(moved)+sheen(label, bold+accent, moved-150*time.Millisecond, 4*time.Second)+note)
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

	return lines
}

func (u *UI) size() (width, height int) {
	if u.fd >= 0 {
		if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 && h > 0 {
			return w, h
		}
	}
	return 80, 24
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
			if cols += columns(r); cols >= n {
				return b.String() + "…" + reset
			}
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
	keyLeft
	keyRight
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
		k := map[string]key{"A": keyUp, "B": keyDown, "C": keyRight, "D": keyLeft, "H": keyHome, "F": keyEnd, "1~": keyHome, "4~": keyEnd, "5~": keyPageUp, "6~": keyPageDown}[seq]
		return k, 0, nil
	}
	if unicode.IsPrint(r) {
		return keyRune, r, nil
	}
	return keyNone, 0, nil
}

// Clear begins an empty page.
func (u *UI) Clear() {
	if u.tty {
		u.still()
		u.staged, u.messages = true, nil
		fmt.Fprint(u.out, "\x1b[H\x1b[2J")
	}
}

// ErrBack is the answer of a user who presses Esc instead of giving one.
var ErrBack = errors.New("back")

// Ask reads a line.
func (u *UI) Ask(q string) (string, error) {
	if u.tty {
		return u.line(q, false)
	}
	fmt.Fprint(u.out, q)
	s, err := u.in.ReadString('\n')
	if err != nil && s == "" {
		return "", errClosed
	}
	return strings.TrimSpace(s), nil
}

// Secret reads a line without showing it.
func (u *UI) Secret(q string) (string, error) {
	if u.tty {
		return u.line(q, true)
	}
	return u.Ask(q)
}

// Confirm asks a yes/no question; the answer is no unless yes is chosen.
func (u *UI) Confirm(q string) (bool, error) {
	if u.tty {
		return u.yesNo(q)
	}
	a, err := u.Ask(clean(q) + " [y/N] ")
	a = strings.ToLower(a)
	return a == "y" || a == "yes", err
}

// Pause waits for Enter, so that a message can be read before the next menu.
func (u *UI) Pause() error {
	if !u.tty {
		return nil
	}
	return u.pause()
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
