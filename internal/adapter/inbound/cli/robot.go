package cli

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// The robot is the logo come alive: the ball is its head. It greets when
// 9flow-go is typed and says goodbye. Two pixels share one character, like in
// the logo.
const (
	robotWidth  = 22
	robotHeight = 24 // pixels
	robotTop    = 7  // of them above the K, for jumps
	robotK      = 17 // the K is this wide and high

	welcomeTime = 2400 * time.Millisecond
	seeYouTime  = 1800 * time.Millisecond
	sleepTime   = 2300 * time.Millisecond
)

// robotBody is the K without its head.
var robotBody = [robotK]string{
	"",
	".###.",
	"#####",
	"#####",
	"#####",
	"#####",
	"#####",
	"#####",
	"#####",
	"#####..####......",
	"#####..######....",
	"#####....#####...",
	"#####......####..",
	"#####.......####.",
	"#####.......####.",
	".###........#####",
	"",
}

type eyes int

const (
	eyesOpen eyes = iota
	eyesClosed
	eyesSmile
	eyesWink
	eyesAsleep
)

// pose is the robot at a moment.
type pose struct {
	lift  int // of the head, in pixels
	look  int // -1 left, 1 right
	eyes  eyes
	bent  bool    // the antenna
	level float64 // of the water, 0 to 1
	wave  float64 // seconds, for the surface of the water
	dream float64 // how far a Z has risen, 0 for none
}

const (
	pixNone = iota
	pixBody // the colour of the text: it can be read on every background
	pixHead
	pixDry
)

type robotPixels [robotHeight][robotWidth]int

func (p *robotPixels) set(x, y, to int) {
	if y += robotTop; x >= 0 && x < robotWidth && y >= 0 && y < robotHeight {
		p[y][x] = to
	}
}

func (r pose) pixels() (p robotPixels) {
	for y, l := range robotBody {
		for x, c := range l {
			if c == '#' {
				p.set(x, y, pixBody)
			}
		}
	}
	top := 2 - r.lift
	for y := range 6 {
		for x := 7; x < 16; x++ {
			p.set(x, top+y, pixHead)
		}
	}
	p.set(11, top-1, pixHead)
	if r.bent {
		p.set(12, top-2, pixHead)
	} else {
		p.set(11, top-2, pixHead)
	}
	hole := func(at ...[2]int) {
		for _, a := range at {
			p.set(a[0]+r.look, top+a[1], pixNone)
		}
	}
	switch r.eyes {
	case eyesOpen:
		hole([2]int{9, 2}, [2]int{9, 3}, [2]int{13, 2}, [2]int{13, 3})
	case eyesClosed:
		hole([2]int{9, 3}, [2]int{13, 3})
	case eyesAsleep:
		hole([2]int{8, 3}, [2]int{9, 3}, [2]int{10, 3}, [2]int{12, 3}, [2]int{13, 3}, [2]int{14, 3})
	case eyesSmile, eyesWink:
		hole([2]int{9, 1}, [2]int{13, 1}, [2]int{9, 3}, [2]int{10, 4}, [2]int{11, 4}, [2]int{12, 4}, [2]int{13, 3})
		if r.eyes == eyesWink {
			hole([2]int{12, 1}, [2]int{14, 1})
		}
	}
	if r.level < 0.97 {
		swell := 1.2 * min(1, 8*r.level)
		for y := range p {
			for x := range p[y] {
				surface := robotK*(1-r.level) + swell*math.Sin(float64(x)*0.7-r.wave*9)
				if p[y][x] != pixNone && float64(y-robotTop)+0.5 <= surface {
					p[y][x] = pixDry
				}
			}
		}
	}
	if r.dream > 0 {
		x, y := 15+int(r.dream*2.9), -2-int(r.dream*4.9)
		for _, d := range [][2]int{{0, 0}, {1, 0}, {2, 0}, {3, 0}, {2, 1}, {1, 2}, {0, 3}, {1, 3}, {2, 3}, {3, 3}} {
			p.set(x+d[0], y+d[1], pixHead)
		}
	}
	return p
}

// draw is the robot in text, one string per line, each robotWidth columns wide.
func (r pose) draw() []string {
	p := r.pixels()
	color := map[int]string{pixHead: waterColor, pixDry: dryColor}
	lines := make([]string, 0, robotHeight/2)
	for y := 0; y < robotHeight; y += 2 {
		var b strings.Builder
		style := ""
		put := func(want, char string) {
			if want != style {
				b.WriteString(reset + want)
				style = want
			}
			b.WriteString(char)
		}
		fg := func(pix int) string {
			if pix == pixBody {
				return ""
			}
			return "\x1b[38;5;" + color[pix] + "m"
		}
		for x := range robotWidth {
			up, low := p[y][x], p[y+1][x]
			switch {
			case up == pixNone && low == pixNone:
				put("", " ")
			case up == low:
				put(fg(up), "█")
			case low == pixNone:
				put(fg(up), "▀")
			case up == pixNone:
				put(fg(low), "▄")
			case low == pixBody: // the colour of the text cannot be a background
				put("\x1b[48;5;"+color[up]+"m", "▄")
			default:
				put(fg(up)+"\x1b[48;5;"+color[low]+"m", "▀")
			}
		}
		b.WriteString(reset)
		lines = append(lines, b.String())
	}
	return lines
}

func ease(x float64) float64 { x = min(1, max(0, x)); return x * x * (3 - 2*x) }

// jump is the height of a jump that begins at from.
func jump(s, from, length, height float64) float64 {
	x := (s - from) / length
	if x <= 0 || x >= 1 {
		return 0
	}
	return height * 4 * x * (1 - x)
}

// waking fills with water, opens its eyes and jumps for joy. When there is
// more to wait for, it looks around.
func waking(t time.Duration) pose {
	s := t.Seconds()
	r := pose{level: ease((s - 0.15) / 1.1), wave: s, lift: int(math.Round(jump(s, 1.3, 0.45, 4) + jump(s, 1.75, 0.3, 2)))}
	switch {
	case r.level < 0.72:
		r.eyes = eyesClosed
	case s < 1.3:
	case t < welcomeTime:
		r.eyes = eyesSmile
	case math.Mod(s, 2.4) > 2.25:
		r.eyes = eyesClosed
	default:
		r.look = []int{-1, 0, 1, 0}[int(s/0.6)%4]
	}
	return r
}

// seeYou jumps and winks: 9FlowGo keeps running.
func seeYou(t time.Duration) pose {
	s := t.Seconds()
	r := pose{level: 1, eyes: eyesSmile, lift: int(math.Round(jump(s, 0.2, 0.45, 4) + jump(s, 0.65, 0.3, 2)))}
	if s > 1.15 && s < 1.5 {
		r.eyes = eyesWink
	}
	return r
}

// fallingAsleep loses its water: 9FlowGo stops.
func fallingAsleep(t time.Duration) pose {
	s := t.Seconds()
	r := pose{level: 1 - ease((s-0.5)/1), wave: s}
	switch {
	case s < 0.5:
		r.eyes = eyesSmile
	case s < 0.9:
	case s < 1.3:
		r.eyes = eyesClosed
	default:
		r.eyes, r.bent, r.lift = eyesAsleep, true, -1
		r.dream = max(0.01, math.Mod(s-1.3, 1.6)/1.6)
	}
	return r
}

// stagePlay shows the robot in the middle of the screen, with the title and a
// line below it.
func (u *UI) stagePlay(title string, act func(time.Duration) pose, below scene) {
	u.Clear()
	fmt.Fprint(u.out, "\x1b[?25l")
	title = clean(title)
	u.play(func(age time.Duration) []string {
		width, height := u.size()
		center := func(text string) string {
			return strings.Repeat(" ", max(0, (width-utf8.RuneCountInString(plain(text)))/2)) + text
		}
		art := act(age).draw()
		lines := make([]string, max(0, (height-len(art)-6)/2), height)
		for _, l := range art {
			lines = append(lines, strings.Repeat(" ", max(0, (width-robotK)/2))+l)
		}
		lines = append(lines, "", center(sheen(title, bold+accent, age-600*time.Millisecond, 3*time.Second)), center(dim+slogan+reset), "")
		for _, l := range below(age) {
			lines = append(lines, center(l))
		}
		return lines
	})
}

// robotFits tells whether there is a screen for the robot, and somebody who
// wants to see it move.
func (u *UI) robotFits() bool {
	width, height := u.size()
	return u.tty && !calm() && width >= 48 && height >= robotHeight/2+7
}

// Welcome lets the robot wake up. The returned function waits for the end of
// it and gives way to the menu. busy says what goes on meanwhile, if anything.
func (u *UI) Welcome(title, busy string) (done func()) {
	if !u.robotFits() {
		if busy == "" {
			return func() {}
		}
		return u.Splash(View{Title: title, Busy: busy})
	}
	since := time.Now()
	u.stagePlay(title, waking, func(age time.Duration) []string {
		if busy == "" {
			return nil
		}
		return []string{spinner(age) + " " + clean(busy)}
	})
	return func() {
		time.Sleep(welcomeTime - time.Since(since))
		u.still()
		// The logo of the menu goes on with the water of the robot.
		u.start()
		u.touch(func() { u.since = time.Now().Add(-logoFull) })
		u.Clear()
		fmt.Fprint(u.out, "\x1b[?25h")
	}
}

// goodbye plays the last scene while work is done.
func (u *UI) goodbye(act func(time.Duration) pose, length time.Duration, below scene, work func()) {
	since := time.Now()
	u.stagePlay(firstNonEmpty(u.home, "9FlowGo"), act, below)
	work()
	time.Sleep(length - time.Since(since))
	u.still()
	u.Clear()
	u.staged = false
	fmt.Fprint(u.out, "\x1b[?25h")
}

// SeeYou is for leaving while 9FlowGo keeps running.
func (u *UI) SeeYou(after string) {
	if u.robotFits() {
		u.goodbye(seeYou, seeYouTime, func(time.Duration) []string { return []string{"See you!"} }, func() {})
	} else {
		u.Clear()
		u.staged = false
	}
	u.OK("%s", after)
}
