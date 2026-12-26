package cli

import (
	"math"
	"strings"
	"time"
)

// The K of the dashboard's login page: water rises to fill it and drains to an
// idle level, where it keeps moving, and now and then the ball hops. Two
// pixels share one character, the upper and the lower half.
const (
	logoWidth  = 18
	logoHeight = 22 // pixels
)

// logoShape is the logo at that size: # the bars, o the ball.
var logoShape = [logoHeight]string{
	".###..............",
	"#####.............",
	"#####..oooo.......",
	"#####.oooooo......",
	"#####.oooooo......",
	"#####.oooooo......",
	"#####.oooooo......",
	"#####..oooo.......",
	"#####.............",
	"#####.............",
	"#####..####.......",
	"#####.#######.....",
	"#####.########....",
	"#####..########...",
	"#####....######...",
	"#####.....######..",
	"#####......#####..",
	"#####.......#####.",
	"#####.......#####.",
	"#####........#####",
	"#####........#####",
	".###..........###.",
}

const (
	waterColor = "79"
	dryColor   = "66"
	idleLevel  = 0.4
)

// waterLevel is how full the logo is t after it appeared, 0 to 1.
func waterLevel(t time.Duration) float64 {
	ease := func(x float64) float64 { x = min(1, max(0, x)); return x * x * (3 - 2*x) }
	s := t.Seconds()
	return ease((s-0.2)/1.4) - (1-idleLevel)*ease((s-2.1)/1.6)
}

// ballLift is how many pixels the ball is off its place: two hops, the second
// lower, when the water has settled and then every nine seconds.
func ballLift(t time.Duration) int {
	s := t.Seconds() - 4
	if s < 0 {
		return 0
	}
	s = math.Mod(s, 9)
	hop := func(x, length, height float64) float64 {
		x /= length
		if x < 0 || x > 1 {
			return 0
		}
		return height * 4 * x * (1 - x)
	}
	return int(math.Round(hop(s, 0.55, 2.4) + hop(s-0.55, 0.35, 1.1)))
}

// logoFull is when the water has reached the top.
const logoFull = 1700 * time.Millisecond

const (
	none = iota
	dry
	wet
)

func logoPixel(x, y int, t time.Duration, level float64, lift int) int {
	if y < 0 || y >= logoHeight {
		return none
	}
	solid := logoShape[y][x] == '#'
	if from := y + lift; !solid && from < logoHeight {
		solid = logoShape[from][x] == 'o'
	}
	if !solid {
		return none
	}
	s := t.Seconds()
	// Two waves of unequal length run against each other. They are flat when
	// the logo is empty or full.
	swell := 1.3 * min(1, 8*level, 8*(1-level))
	wave := swell * (0.65*math.Sin(float64(x)*0.7-s*3.1) + 0.35*math.Sin(float64(x)*0.45+s*2.2))
	if float64(y)+0.5 > float64(logoHeight)*(1-level)+wave {
		return wet
	}
	return dry
}

// logo draws the logo as it looks t after it appeared, one string per line,
// each logoWidth columns wide.
func logo(t time.Duration) []string { return logoAt(t, waterLevel(t), ballLift(t)) }

// logoAt draws it with the water at a level of its own.
func logoAt(t time.Duration, level float64, lift int) []string {
	color := map[int]string{dry: dryColor, wet: waterColor}
	lines := make([]string, 0, logoHeight/2)
	for y := 0; y < logoHeight; y += 2 {
		var b strings.Builder
		style := ""
		set := func(want string) {
			if want != style {
				b.WriteString(reset + want)
				style = want
			}
		}
		for x := range logoWidth {
			up, low := logoPixel(x, y, t, level, lift), logoPixel(x, y+1, t, level, lift)
			switch {
			case up == none && low == none:
				set("")
				b.WriteByte(' ')
			case low == none:
				set("\x1b[38;5;" + color[up] + "m")
				b.WriteString("▀")
			case up == none:
				set("\x1b[38;5;" + color[low] + "m")
				b.WriteString("▄")
			case up == low:
				set("\x1b[38;5;" + color[up] + "m")
				b.WriteString("█")
			default:
				set("\x1b[38;5;" + color[up] + ";48;5;" + color[low] + "m")
				b.WriteString("▀")
			}
		}
		b.WriteString(reset)
		lines = append(lines, b.String())
	}
	return lines
}
