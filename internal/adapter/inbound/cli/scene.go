package cli

import (
	"fmt"
	"math"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Everything the menus show moves: the water in the logo, or a line of it
// where the logo has no room, rows that arrive one after the other, a caret, a
// spinner. A scene says what the screen looks like at a moment; it is asked
// again every sceneFrame, and only the characters that changed are written.
type scene func(age time.Duration) []string

const (
	sceneFrame = 50 * time.Millisecond
	logoFrame  = 90 * time.Millisecond  // of an update, which has work to do
	logoRest   = 2 * time.Minute        // nobody is looking any more
	reveal     = 260 * time.Millisecond // how long a message takes to appear
	bright     = "\x1b[38;5;194m"
)

// calm is for those who do not want anything to move.
func calm() bool { return os.Getenv("FLOWGO_NO_ANIMATION") != "" }

// play shows s until still, or until something else is played.
func (u *UI) play(s scene) {
	u.screen.Lock()
	defer u.screen.Unlock()
	u.frame, u.began, u.touched, u.last = s, time.Now(), time.Now(), nil
	u.render()
	u.run()
}

// touch changes what the scene shows, and shows it at once.
func (u *UI) touch(change func()) {
	u.screen.Lock()
	defer u.screen.Unlock()
	change()
	u.touched = time.Now()
	if u.frame != nil {
		u.render()
		u.run()
	}
}

// still ends the scene and leaves it on the screen.
func (u *UI) still() {
	u.screen.Lock()
	defer u.screen.Unlock()
	if u.moving != nil {
		close(u.moving)
		u.moving = nil
	}
	u.frame, u.last = nil, nil
}

func (u *UI) run() {
	if u.moving != nil || calm() {
		return
	}
	stop := make(chan struct{})
	u.moving = stop
	go func() {
		tick := time.NewTicker(sceneFrame)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			u.screen.Lock()
			if u.moving != stop {
				u.screen.Unlock()
				return
			}
			u.render()
			if time.Since(u.touched) > logoRest {
				u.moving = nil // the next key starts it again
			}
			u.screen.Unlock()
		}
	}()
}

func (u *UI) render() {
	age := time.Hour
	if !calm() {
		age = time.Since(u.began)
	}
	width, _ := u.size()
	u.write(u.frame(age), width)
}

// ---------------- writing ----------------

type cell struct {
	r     rune
	style string
}

// cells takes a line apart. ok is false when a character is not one column wide.
func cells(line string) (out []cell, ok bool) {
	style, seq, esc := "", "", false
	for _, r := range line {
		switch {
		case r == '\x1b':
			esc, seq = true, "\x1b"
		case esc:
			seq += string(r)
			if r == 'm' {
				if esc = false; seq == reset {
					style = ""
				} else {
					style += seq
				}
			}
		default:
			if columns(r) != 1 {
				return nil, false
			}
			out = append(out, cell{r, style})
		}
	}
	return out, true
}

// columns is the width of a character: names can be in any language.
func columns(r rune) int {
	switch {
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe6f, r >= 0xff00 && r <= 0xff60, r >= 0x1f300 && r <= 0x1faff, r >= 0x20000:
		return 2
	}
	return 1
}

// paint shows lines, which replace what was painted before.
func (u *UI) paint(lines []string, width int) {
	u.screen.Lock()
	defer u.screen.Unlock()
	u.write(lines, width)
}

func (u *UI) write(lines []string, width int) {
	now := make([]string, len(lines))
	for i, l := range lines {
		now[i] = cut(l, width-1)
	}
	u.mu.Lock()
	raw := u.saved != nil
	u.mu.Unlock()
	u.frames++
	var b strings.Builder
	// What is typed while no question is open lands on the screen: such a screen
	// is written afresh now and then.
	if u.last == nil || u.lastWidth != width || !raw && u.frames%20 == 0 {
		b.WriteString("\x1b[H")
		for i, l := range now {
			if i > 0 {
				b.WriteString("\r\n")
			}
			b.WriteString(l + "\x1b[K")
		}
		b.WriteString("\x1b[J")
	} else {
		for i := range max(len(now), len(u.last)) {
			was, is := "", ""
			if i < len(u.last) {
				was = u.last[i]
			}
			if i < len(now) {
				is = now[i]
			}
			if was != is {
				changed(&b, i+1, was, is)
			}
		}
	}
	u.last, u.lastWidth = now, width
	if b.Len() > 0 {
		fmt.Fprintf(&b, "\x1b[%d;1H", len(now)+1) // whatever ends the program is written below
		fmt.Fprint(u.out, b.String())
	}
}

// changed writes the parts of a line that differ.
func changed(b *strings.Builder, row int, was, is string) {
	old, ok1 := cells(was)
	line, ok2 := cells(is)
	if !ok1 || !ok2 {
		fmt.Fprintf(b, "\x1b[%d;1H%s\x1b[K", row, is)
		return
	}
	blank := cell{r: ' '}
	at := func(c []cell, i int) cell {
		if i < len(c) {
			return c[i]
		}
		return blank
	}
	n := max(len(old), len(line))
	for i := 0; i < n; i++ {
		if at(old, i) == at(line, i) {
			continue
		}
		end := i + 1
		for j := end; j < n && j <= end+3; j++ { // a short gap costs less than a jump
			if at(old, j) != at(line, j) {
				end = j + 1
			}
		}
		fmt.Fprintf(b, "\x1b[%d;%dH", row, i+1)
		style := ""
		for ; i < end; i++ {
			c := at(line, i)
			if c.style != style {
				b.WriteString(reset + c.style)
				style = c.style
			}
			b.WriteRune(c.r)
		}
		if style != "" {
			b.WriteString(reset)
		}
	}
}

// ---------------- things that move ----------------

// ripple is a line of water, n columns long.
func ripple(t time.Duration, n int) string {
	s := t.Seconds()
	var b strings.Builder
	b.WriteString(accent)
	for x := range n {
		h := 1 + 0.65*math.Sin(float64(x)*0.42-s*3.1) + 0.45*math.Sin(float64(x)*0.23+s*2.2)
		b.WriteRune([]rune("▁▂▃")[max(0, min(2, int(math.Round(h))))])
	}
	return b.String() + reset
}

// sheen lets a light run over text, once per period and starting at once.
func sheen(text, style string, t, every time.Duration) string {
	const step = 35 * time.Millisecond
	if calm() {
		return style + text + reset
	}
	at := int(t%every/step) - 1
	var b strings.Builder
	b.WriteString(style)
	i, lit := 0, false
	for _, r := range text {
		if on := i >= at-1 && i <= at+1 && t >= 0; on != lit {
			if lit = on; on {
				b.WriteString(bright)
			} else {
				b.WriteString(reset + style)
			}
		}
		b.WriteRune(r)
		i++
	}
	return b.String() + reset
}

// pulse makes something quiet breathe.
func pulse(text string, t time.Duration) string {
	if !calm() && t%(1600*time.Millisecond) >= 800*time.Millisecond {
		return accent + text + reset
	}
	return dim + text + reset
}

func spinner(t time.Duration) string {
	if calm() {
		return accent + "›" + reset
	}
	wheel := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	return accent + string(wheel[int(t/(80*time.Millisecond))%len(wheel)]) + reset
}

func caret(t time.Duration) string {
	if !calm() && t%(1060*time.Millisecond) >= 530*time.Millisecond {
		return " "
	}
	return accent + "▏" + reset
}

// ---------------- the top of every screen ----------------

// head is the title with the logo, or with a line of water. room is how many
// lines the rest of the screen needs, below the lines of extra.
func (u *UI) head(title string, path, extra []string, room int, age time.Duration) []string {
	width, height := u.size()
	name := sheen(clean(title), bold+accent, age, 6*time.Second)
	if len(path) > 0 {
		name = dim + clean(strings.Join(path, " › ")) + " › " + reset + name
	}
	t := u.logoTime()
	if width >= 64 && height >= logoTop+max(logoHeight/2, len(extra)+3)+1+room {
		text := []string{name, dim + slogan + reset}
		if len(extra) > 0 {
			text = append(append(text, ""), extra...)
		}
		art := logo(t)
		if u.leaving != nil {
			art = logoAt(t, u.leaving(), 0)
		}
		return append(append([]string{""}, beside(art, text)...), "")
	}
	lines := []string{"", "  " + name, "  " + ripple(t, max(8, min(48, width-5))), ""}
	for _, l := range extra {
		lines = append(lines, "  "+l)
	}
	if len(extra) > 0 {
		lines = append(lines, "")
	}
	return lines
}

// ---------------- pages: messages and questions ----------------

// message is a line on a page. One with a mark appears letter by letter.
type message struct {
	mark, color, text string
	born              time.Time
}

func (m message) lines(width int) []string {
	parts := wrap(m.text, width)
	if m.mark == "" {
		return parts
	}
	share := 1.0
	if !calm() {
		share = min(1, float64(time.Since(m.born))/float64(reveal))
	}
	left := int(share * float64(utf8.RuneCountInString(m.text)))
	mark := m.mark
	if share < 0.4 {
		mark = "·"
	}
	out := make([]string, 0, len(parts))
	for i, p := range parts {
		r := []rune(p)
		p = string(r[:max(0, min(left, len(r)))])
		left -= len(r)
		if i == 0 {
			p = m.color + bold + mark + reset + " " + p
		} else {
			p = "  " + p
		}
		out = append(out, p)
	}
	return out
}

// wrap breaks text into lines of at most n columns; an indent is kept.
func wrap(text string, n int) []string {
	n = max(8, n-2)
	body := strings.TrimLeft(text, " ")
	indent := strings.Repeat(" ", min(n/2, len(text)-len(body)))
	n -= len(indent)
	var out []string
	line, cols := "", 0
	flush := func() { out, line, cols = append(out, indent+line), "", 0 }
	for _, w := range strings.Split(body, " ") {
		size := 0
		for _, r := range w {
			size += columns(r)
		}
		if cols > 0 && cols+1+size > n {
			flush()
		}
		if cols > 0 {
			line, cols = line+" ", cols+1
		}
		for _, r := range w { // a key or an address can be longer than a line
			if cols+columns(r) > n {
				flush()
			}
			line, cols = line+string(r), cols+columns(r)
		}
	}
	flush()
	return out
}

// Page begins an empty page with a title. Messages and questions collect on it.
func (u *UI) Page(title string, path ...string) {
	u.touch(func() { u.title, u.path = title, path })
	u.Clear()
}

// page is the scene of the messages so far, with something below them.
func (u *UI) page(below scene) scene {
	return func(age time.Duration) []string {
		width, height := u.size()
		var body []string
		for _, m := range u.messages {
			for _, l := range m.lines(width - 5) {
				body = append(body, "  "+l)
			}
		}
		if below != nil {
			for len(body) > 0 && strings.TrimSpace(body[len(body)-1]) == "" {
				body = body[:len(body)-1]
			}
			if len(body) > 0 {
				body = append(body, "")
			}
			for _, l := range below(age) {
				body = append(body, "  "+l)
			}
		}
		lines := u.head(firstNonEmpty(u.title, "9FlowGo"), u.path, nil, len(body)+1, age)
		if over := len(lines) + len(body) - (height - 1); over > 0 {
			body = body[min(over, len(body)):] // the newest matters most
		}
		return append(lines, body...)
	}
}

// Print puts text on the page, or simply writes it where there is no page.
func (u *UI) Print(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	if !u.staged {
		fmt.Fprintln(u.out, text)
		return
	}
	u.touch(func() {
		for _, l := range strings.Split(text, "\n") {
			u.messages = append(u.messages, message{text: clean(l)})
		}
	})
	u.play(u.page(nil))
	u.still()
}

func (u *UI) say(color, mark, format string, args ...any) {
	text := clean(fmt.Sprintf(format, args...))
	switch {
	case !u.tty:
		fmt.Fprintln(u.out, text)
		return
	case !u.staged:
		fmt.Fprintln(u.out, color+mark+reset+" "+text)
		return
	}
	u.touch(func() { u.messages = append(u.messages, message{mark, color, text, time.Now()}) })
	u.play(u.page(nil))
	if !calm() {
		time.Sleep(reveal + sceneFrame)
	}
	u.touch(func() {})
	u.still()
}

// Busy shows that something takes a moment, until the returned function is
// called. It stays long enough to be read.
func (u *UI) Busy(format string, args ...any) (done func()) {
	text := fmt.Sprintf(format, args...)
	return u.BusyWith(func() string { return text })
}

// BusyWith is Busy with a text that changes. Without a terminal only the first
// one is written.
func (u *UI) BusyWith(now func() string) (done func()) {
	if !u.tty {
		fmt.Fprintln(u.out, clean(now()))
		return func() {}
	}
	text, read := "", time.Time{}
	u.stage()
	fmt.Fprint(u.out, "\x1b[?25l")
	since := time.Now()
	u.play(u.page(func(age time.Duration) []string {
		if time.Since(read) > 200*time.Millisecond {
			text, read = clean(now()), time.Now()
			if width, _ := u.size(); width > 24 {
				text = cut(text, width-14)
			}
		}
		l := spinner(age) + " " + sheen(text, "", age, 1800*time.Millisecond)
		if s := int(time.Since(since).Seconds()); s >= 3 && !calm() {
			l += dim + fmt.Sprintf("  %d s", s) + reset
		}
		return []string{l}
	}))
	return func() {
		if left := 400*time.Millisecond - time.Since(since); left > 0 && !calm() {
			time.Sleep(left)
		}
		u.still()
		fmt.Fprint(u.out, "\x1b[?25h")
	}
}

// Farewell lets the robot fall asleep while work is done, or the water run out
// of the logo where the robot has no room.
func (u *UI) Farewell(text, after string, work func()) {
	if !u.tty {
		fmt.Fprintln(u.out, text)
		work()
		return
	}
	if u.robotFits() {
		u.goodbye(fallingAsleep, sleepTime, func(age time.Duration) []string {
			return []string{spinner(age) + " " + clean(text)}
		}, work)
		u.OK("%s", after)
		return
	}
	u.Page(u.home)
	since, drain := time.Now(), 700*time.Millisecond
	if calm() {
		drain = 0
	}
	u.touch(func() {
		u.leaving = func() float64 {
			return idleLevel * max(0, 1-float64(time.Since(since))/float64(700*time.Millisecond))
		}
	})
	done := u.Busy("%s", text)
	work()
	if left := drain - time.Since(since); left > 0 {
		time.Sleep(left)
	}
	done()
	u.Clear()
	u.staged, u.leaving = false, nil
	u.OK("%s", after)
}

// stage makes sure there is a page.
func (u *UI) stage() {
	if !u.staged {
		u.Clear()
	}
}

// line lets the user type an answer. Esc is errBack.
func (u *UI) line(q string, secret bool) (string, error) {
	u.stage()
	u.raw()
	defer u.Restore()
	q = strings.TrimSuffix(strings.TrimSpace(clean(q)), ":")
	var text []rune
	u.play(u.page(func(age time.Duration) []string {
		width, _ := u.size()
		show := string(text)
		if secret {
			show = strings.Repeat("•", len(text))
		}
		for r := []rune(show); len(r) > 0 && len(r) > width-12; { // the end is what is being typed
			r = r[len(r)-(width-12):]
			show = string(r)
			break
		}
		blink := age
		if since := time.Since(u.touched); since < 500*time.Millisecond {
			blink = 0 // steady while typing
		}
		out := make([]string, 0, 5)
		for _, l := range wrap(q, width-5) {
			out = append(out, sheen(l, bold, age, 6*time.Second))
		}
		return append(out, "", accent+bold+"› "+reset+show+caret(blink), "", dim+"Enter continue   Esc back"+reset)
	}))
	for {
		k, r, err := u.key()
		if err != nil {
			return "", errClosed
		}
		switch k {
		case keyEnter:
			answer := strings.TrimSpace(string(text))
			show := answer
			if secret {
				show = strings.Repeat("•", len(text))
			}
			u.touch(func() { u.messages = append(u.messages, message{text: strings.TrimSpace(q + "  " + show)}) })
			return answer, nil
		case keyEsc:
			return "", errBack
		case keyInterrupt:
			u.Restore()
			u.Interrupt()
			return "", errClosed
		case keyBackspace:
			u.touch(func() { text = text[:max(0, len(text)-1)] })
		case keyRune:
			u.touch(func() { text = append(text, r) })
		}
	}
}

// yesNo is a question with two answers side by side; it starts at no.
func (u *UI) yesNo(q string) (bool, error) {
	u.stage()
	u.raw()
	defer u.Restore()
	yes, moved := false, time.Now()
	u.play(u.page(func(age time.Duration) []string {
		width, _ := u.size()
		var out []string
		for _, l := range wrap(clean(q), width-5) {
			out = append(out, sheen(l, bold, age, 6*time.Second))
		}
		option := func(name string, on bool) string {
			if on {
				return marker(time.Since(moved)) + sheen(name, bold+accent, time.Since(moved), 4*time.Second)
			}
			return "  " + name
		}
		return append(out, "", option("No", !yes)+"     "+option("Yes", yes), "", dim+"←→ move   Enter choose   Esc no"+reset)
	}))
	for {
		k, r, err := u.key()
		if err != nil {
			return false, errClosed
		}
		set := func(to bool) { u.touch(func() { yes, moved = to, time.Now() }) }
		switch k {
		case keyEnter:
			answer := map[bool]string{true: "Yes", false: "No"}[yes]
			u.touch(func() { u.messages = append(u.messages, message{text: clean(q) + "  " + answer}) })
			return yes, nil
		case keyEsc:
			return false, nil
		case keyInterrupt:
			u.Restore()
			u.Interrupt()
			return false, errClosed
		case keyLeft, keyUp:
			set(false)
		case keyRight, keyDown:
			set(true)
		case keyRune:
			switch unicode.ToLower(r) {
			case 'y':
				set(true)
			case 'n':
				set(false)
			}
		}
	}
}

// pause waits until the page has been read.
func (u *UI) pause() error {
	u.stage()
	u.raw()
	defer u.Restore()
	u.play(u.page(func(age time.Duration) []string { return []string{pulse("Press Enter to go back", age)} }))
	for {
		switch k, r, err := u.key(); {
		case err != nil:
			return errClosed
		case k == keyInterrupt:
			u.Restore()
			u.Interrupt()
			return errClosed
		case k == keyEnter, k == keyEsc, k == keyRune && (r == ' ' || r == 'q'):
			return nil
		}
	}
}

// marker points at the chosen row, two columns wide, and nudges it.
func marker(since time.Duration) string {
	if !calm() && since%(1200*time.Millisecond) >= 900*time.Millisecond {
		return accent + bold + "»" + reset + " "
	}
	return accent + bold + "›" + reset + " "
}
