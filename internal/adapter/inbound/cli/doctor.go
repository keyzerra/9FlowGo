package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/keyzerra/9FlowGo/internal/application/doctor"
)

// DoctorHelp is what `9flow-go doctor --help` says.
const DoctorHelp = `usage: 9flow-go doctor [options]

Looks at the program, its data, the gateway, your accounts, combos and coding
tools, and says what to do about each problem. It changes nothing, and shows
neither keys nor whole e-mail addresses.

It ends with 1 when something does not work, for use in scripts.

Options:
  --json      print the findings as JSON
  --offline   do not ask GitHub for a newer version
`

// doctorMarks come before each finding.
var doctorMarks = map[doctor.Level]struct{ mark, word, color string }{
	doctor.OK:      {"✓", "ok", green},
	doctor.Note:    {"·", "note", dim},
	doctor.Warning: {"!", "warning", yellow},
	doctor.Problem: {"✗", "problem", red},
}

// PrintFindings writes all findings. Without a terminal the marks are words.
func PrintFindings(out io.Writer, all []doctor.Finding, colored, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"worst": doctor.Worst(all), "findings": all})
	}
	area := ""
	for _, f := range all {
		if f.Area != area {
			if area != "" {
				fmt.Fprintln(out)
			}
			area = f.Area
			if colored {
				fmt.Fprintln(out, bold+area+reset)
			} else {
				fmt.Fprintln(out, area)
			}
		}
		m := doctorMarks[f.Level]
		if !colored {
			fmt.Fprintf(out, "  %-8s %s\n", m.word, clean(f.Text))
			if f.Fix != "" {
				fmt.Fprintf(out, "  %-8s -> %s\n", "", clean(f.Fix))
			}
			continue
		}
		fmt.Fprintf(out, "  %s %s\n", m.color+m.mark+reset, clean(f.Text))
		if f.Fix != "" {
			fmt.Fprintf(out, "    %s\n", dim+"→ "+clean(f.Fix)+reset)
		}
	}
	fmt.Fprintf(out, "\n%s\n", summary(all))
	return nil
}

// Findings shows in the menu what needs attention, and how much is well.
func Findings(ui *UI, all []doctor.Finding) {
	for _, f := range all {
		switch f.Level {
		case doctor.Problem:
			ui.Fail("%s: %s", f.Area, f.Text)
		case doctor.Warning:
			ui.Warn("%s: %s", f.Area, f.Text)
		default:
			continue
		}
		if f.Fix != "" {
			ui.Print("  %s", f.Fix)
		}
	}
	if worst := doctor.Worst(all); worst == doctor.OK || worst == doctor.Note {
		ui.OK("%s", summary(all))
	} else {
		ui.Print("%s Everything that was looked at: 9flow-go doctor", summary(all))
	}
}

func summary(all []doctor.Finding) string {
	n := map[doctor.Level]int{}
	for _, f := range all {
		n[f.Level]++
	}
	number := func(n int, what string) string {
		if n != 1 {
			what += "s"
		}
		return fmt.Sprintf("%d %s", n, what)
	}
	if n[doctor.Problem]+n[doctor.Warning] == 0 {
		return "No problems found."
	}
	return number(n[doctor.Problem], "problem") + " and " + number(n[doctor.Warning], "warning") + "."
}
