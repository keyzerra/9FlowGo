package cli

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

var updateSteps = [...]string{"Download", "Check", "Install", "Restart"}

// Progress is the screen of work in several steps, which are ticked off beside
// the logo. An update fills the logo with water, taking 9FlowGo away drains it.
type Progress struct {
	ui                    *UI
	title, subtitle, note string
	steps                 []string
	drain                 bool

	mu      sync.Mutex
	step    int
	percent int
	shown   float64 // the share on screen, on its way to percent
	stop    chan struct{}
	stopped sync.WaitGroup
}

// UpdateScreen shows the update from one version to another until Close.
func (u *UI) UpdateScreen(from, to string) *Progress {
	return u.progress(&Progress{title: "Updating 9FlowGo", steps: updateSteps[:], note: "Your data and settings stay.",
		subtitle: dim + clean(strings.TrimPrefix(from, "v")) + " → " + reset + clean(strings.TrimPrefix(to, "v"))})
}

// UninstallScreen shows the steps of taking 9FlowGo away until Close.
func (u *UI) UninstallScreen(steps []string, note string) *Progress {
	return u.progress(&Progress{title: "Uninstalling 9FlowGo", subtitle: dim + "Thank you for using it" + reset, steps: steps, note: note, drain: true})
}

func (u *UI) progress(p *Progress) *Progress {
	p.ui, p.stop = u, make(chan struct{})
	if !u.tty {
		return p
	}
	u.Clear()
	fmt.Fprint(u.out, "\x1b[?25l")
	p.draw()
	p.stopped.Add(1)
	go func() {
		defer p.stopped.Done()
		tick := time.NewTicker(logoFrame)
		defer tick.Stop()
		for {
			select {
			case <-p.stop:
				return
			case <-tick.C:
				p.draw()
			}
		}
	}()
	return p
}

// Say takes a progress message of the server (selfupdate.go).
func (p *Progress) Say(message string) {
	step, percent := 0, 0
	switch {
	case strings.HasPrefix(message, "Installed"), strings.HasPrefix(message, "Restarting"):
		step = 3
	case strings.HasPrefix(message, "Verified"):
		step = 2
	default:
		if at := strings.LastIndexByte(message, ' '); strings.HasSuffix(message, "%") && at >= 0 {
			percent, _ = strconv.Atoi(strings.TrimSuffix(message[at+1:], "%"))
		}
		if percent == 100 {
			step = 1
		}
	}
	if step > 0 {
		percent = 100
	}
	p.mu.Lock()
	news := step > p.step || percent/25 > p.percent/25
	p.step, p.percent = max(p.step, step), max(p.percent, percent)
	p.mu.Unlock()
	if !p.ui.tty && news {
		fmt.Fprintln(p.ui.out, message)
	}
}

// stepTime is how long a step stays on screen at least: most take no time at
// all, and would be over before anybody has read them.
const stepTime = 550 * time.Millisecond

// Step begins step i, counted from 0. The steps before it are done.
func (p *Progress) Step(i int) {
	if p.ui.tty && i > 0 {
		time.Sleep(stepTime)
	}
	p.mu.Lock()
	p.step, p.percent = i, i*100/len(p.steps)
	p.mu.Unlock()
}

// Finish ticks every step and lets the water reach its end.
func (p *Progress) Finish() {
	if p.ui.tty && p.drain {
		time.Sleep(stepTime)
		p.ui.touch(func() { p.ui.leaving = func() float64 { return 0 } }) // it stays empty
	}
	p.mu.Lock()
	p.step, p.percent = len(p.steps), 100
	p.mu.Unlock()
	if p.ui.tty {
		for range 45 { // until the water is there, a second or so
			time.Sleep(logoFrame)
			p.mu.Lock()
			there := p.shown == 1
			p.mu.Unlock()
			if there {
				break
			}
		}
		time.Sleep(600 * time.Millisecond)
	}
	p.Close()
}

// Close gives the screen back.
func (p *Progress) Close() {
	select {
	case <-p.stop:
		return
	default:
		close(p.stop)
	}
	p.stopped.Wait()
	if p.ui.tty {
		p.ui.Clear()
		fmt.Fprint(p.ui.out, "\x1b[?25h")
	}
}

func (p *Progress) draw() {
	p.mu.Lock()
	step, percent := p.step, p.percent
	if left := float64(percent)/100 - p.shown; math.Abs(left) < 0.01 {
		p.shown = float64(percent) / 100
	} else {
		p.shown += left * 0.3
	}
	share := p.shown
	p.mu.Unlock()
	level := share
	if p.drain {
		level = 1 - share
	}

	const cells = 30
	full := int(math.Round(share * cells))
	bar := accent + strings.Repeat("━", full) + reset + dim + strings.Repeat("─", cells-full) + reset
	text := []string{
		bold + accent + p.title + reset,
		p.subtitle,
		"",
		bar + fmt.Sprintf(" %3d%%", int(math.Round(share*100))),
		"",
	}
	for i, name := range p.steps {
		switch {
		case i < step:
			text = append(text, green+"✓ "+reset+name)
		case i == step:
			text = append(text, spinner(time.Since(p.ui.start()))+" "+sheen(name, accent+bold, time.Since(p.ui.start()), 1800*time.Millisecond))
		default:
			text = append(text, dim+"  "+name+reset)
		}
	}
	width, height := p.ui.size()
	lines := []string{""}
	if width >= 64 && height >= logoTop+logoHeight/2+3 {
		t := 3 * time.Second // moving water, a resting ball
		if !calm() {
			t = time.Since(p.ui.start())
		}
		lines = append(lines, beside(logoAt(t, level, 0), text)...)
	} else {
		text[2] = ripple(p.ui.logoTime(), 35)
		for _, l := range text {
			lines = append(lines, "  "+l)
		}
	}
	lines = append(lines, "", "  "+dim+p.note+reset)
	p.ui.paint(lines, width)
}
