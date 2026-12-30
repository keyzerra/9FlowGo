// Package doctor judges an installation: what is wrong with it, and what to do
// about it. It looks at Facts gathered elsewhere and changes nothing.
package doctor

import (
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/clitools"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
)

// Level says how bad a finding is.
type Level string

const (
	OK      Level = "ok"
	Note    Level = "note"    // good to know, nothing to do
	Warning Level = "warning" // works, but not as it should
	Problem Level = "problem" // something does not work
)

// Finding is one thing that was looked at. Fix is what the user can do.
type Finding struct {
	Area  string `json:"area"`
	Level Level  `json:"level"`
	Text  string `json:"text"`
	Fix   string `json:"fix,omitempty"`
}

// Facts is what is known about the installation.
type Facts struct {
	Now time.Time

	// The program. Latest is empty when nobody asked.
	Version, Latest string
	LatestErr       error
	OtherProgram    string // another 9flow-go comes first on the PATH

	// The data folder and the database in it.
	DataDir     string
	DataMissing bool  // nothing was ever started here
	DataErr     error // cannot be written to
	DataOpen    bool  // other users of the computer can read the database
	DBErr       error
	DBOld       error // made by another version, which lacks something we read

	// The gateway. Base is where it is, or would be.
	Base            string
	Running         bool
	RunningVersion  string // empty when unknown
	PortTaken       bool   // by another program
	Public          bool   // other computers can reach it
	DefaultPassword bool

	Connections []*connection.Connection
	Combos      []*combo.Combo
	Keys        []*access.APIKey
	NeedKey     bool // requests without an API key are refused
	// Serves reports whether an account can serve the model, and the name of
	// its provider. known is false when that cannot be told.
	Serves func(model string) (provider string, ok, known bool)

	Tools   []clitools.Status
	Answers map[string]bool // whether 9FlowGo answers at the other addresses tools use

	Redirected   []string // tools sent to the MITM proxy
	ProxyAnswers bool
}

// Examine looks at everything. The findings come in the order to read them.
func Examine(f Facts) []Finding {
	var r report
	r.program(f)
	r.data(f)
	r.gateway(f)
	if f.readable() {
		r.accounts(f)
		r.combos(f)
	}
	r.tools(f)
	r.proxy(f)
	return r.found
}

// readable reports whether the accounts, combos and keys are known.
func (f Facts) readable() bool { return !f.DataMissing && f.DBErr == nil && f.DBOld == nil }

// Worst is the worst level among the findings.
func Worst(all []Finding) Level {
	order := []Level{OK, Note, Warning, Problem}
	worst := 0
	for _, f := range all {
		worst = max(worst, slices.Index(order, f.Level))
	}
	return order[worst]
}

type report struct{ found []Finding }

func (r *report) add(area string, l Level, fix, format string, args ...any) {
	r.found = append(r.found, Finding{Area: area, Level: l, Fix: fix, Text: fmt.Sprintf(format, args...)})
}

func (r *report) program(f Facts) {
	const area = "Program"
	switch {
	case f.LatestErr != nil:
		r.add(area, Warning, "Check the internet connection, a firewall or HTTPS_PROXY. Providers on the internet may be out of reach too.",
			"Version %s. GitHub could not be asked for a newer one: %v", f.Version, f.LatestErr)
	case f.Latest != "":
		r.add(area, Note, "Start 9flow-go and choose Update.", "Version %s. Version %s is available", f.Version, f.Latest)
	default:
		r.add(area, OK, "", "Version %s", f.Version)
	}
	if f.OtherProgram != "" {
		r.add(area, Warning, "Remove the one you do not need, so that an update changes the one you start.",
			"Typing 9flow-go starts another copy: %s", f.OtherProgram)
	}
}

func (r *report) data(f Facts) {
	const area = "Data"
	if f.DataMissing {
		r.add(area, Note, "Start it with: 9flow-go", "No data in %s yet: 9FlowGo has not been started here", f.DataDir)
		return
	}
	if f.DataErr != nil {
		r.add(area, Problem, "Give your user the right to write there, or choose another folder with DATA_DIR.", "%s cannot be written to: %v", f.DataDir, f.DataErr)
	}
	if f.DBErr != nil {
		r.add(area, Problem, "Stop 9FlowGo, move router.db elsewhere, start again and restore a backup under Settings.", "The database cannot be read: %v", f.DBErr)
	} else if f.DBOld != nil {
		r.add(area, Note, "Start it once with: 9flow-go", "The database comes from another version, so accounts and combos were not looked at: %v", f.DBOld)
	} else if f.DataErr == nil {
		r.add(area, OK, "", "The database in %s is sound", f.DataDir)
	}
	if f.DataOpen {
		r.add(area, Warning, "Close the folder: chmod 700 "+quote(f.DataDir), "Other users of this computer can read your API keys")
	}
}

func (r *report) gateway(f Facts) {
	const area = "Gateway"
	switch {
	case f.Running && f.RunningVersion != "" && !sameVersion(f.RunningVersion, f.Version):
		r.add(area, Warning, "Restart it to use the version you have.", "It runs at %s, but as version %s", f.Base, f.RunningVersion)
	case f.Running:
		r.add(area, OK, "", "It runs at %s", f.Base)
	case f.PortTaken:
		r.add(area, Problem, "Close that program, or use another port: 9flow-go --port 20129", "Another program uses the address %s", f.Base)
	default:
		r.add(area, Note, "Start it with: 9flow-go", "It is not running")
	}
	if f.DefaultPassword {
		if f.Public {
			r.add(area, Problem, "Change it in the dashboard, under Settings.", "Other computers can reach the dashboard, and it still has its first password")
		} else {
			r.add(area, Note, "Change it in the dashboard, under Settings.", "The dashboard still has its first password")
		}
	}
}

func (r *report) accounts(f Facts) {
	const area = "Accounts"
	ready, providers, active := 0, map[string]bool{}, 0
	for _, c := range f.Connections {
		if !c.Active {
			continue
		}
		active++
		name := c.Provider + " (" + hideEmail(c.DisplayName()) + ")"
		until, waiting := c.EarliestLockUntil("", f.Now)
		switch {
		case c.AuthType == connection.AuthOAuth && c.RefreshToken == "" && c.ExpiresAt != nil && c.ExpiresAt.Before(f.Now):
			r.add(area, Problem, "Sign in again under Providers.", "%s: the sign-in has expired", name)
		case c.Status != connection.StatusActive && (c.LastErrorStatus == 401 || c.LastErrorStatus == 403):
			r.add(area, Problem, "Sign in again or enter a new key under Providers.", "%s was refused by its provider (HTTP %d)", name, c.LastErrorStatus)
		case waiting:
			r.add(area, Note, "", "%s has reached a limit and is used again at %s", name, clock(until, f.Now))
		case c.Status == connection.StatusError:
			r.add(area, Warning, "Open it under Providers and press Test to see the reason.", "%s failed its last test", name)
		default:
			ready++
			providers[c.Provider] = true
		}
	}
	switch {
	case active == 0:
		r.add(area, Warning, "Add an account or an API key under Providers.", "No provider is connected; only the free ones without an account work")
	case ready == 0:
		r.add(area, Problem, "Repair one of them, or add another account under Providers.", "None of your %s is ready", count(active, "account"))
	default:
		r.add(area, OK, "", "%s of %s ready", count(ready, "account"), count(len(providers), "provider"))
	}
}

func (r *report) combos(f Facts) {
	const area = "Combos"
	good := 0
	for _, c := range f.Combos {
		var without []string
		serving := 0
		for _, m := range c.Models {
			if _, ok, known := f.Serves(m); ok || !known {
				serving++
			} else {
				without = append(without, m)
			}
		}
		switch {
		case serving == 0 && len(c.Models) > 0:
			r.add(area, Problem, "Connect one of its providers, or choose other models under Combos.", "%s cannot answer: no account for %s", c.Name, strings.Join(without, ", "))
		case len(without) > 0:
			r.add(area, Warning, "Connect the provider, or take the model out under Combos.", "%s skips %s: no account for it", c.Name, strings.Join(without, ", "))
		default:
			good++
		}
	}
	if good > 0 {
		r.add(area, OK, "", "%s ready", count(good, "combo"))
	}
}

func (r *report) tools(f Facts) {
	const area = "Coding tools"
	good := 0
	for _, t := range f.Tools {
		if t.Error != "" {
			r.add(area, Problem, "Repair or remove the file, then press Apply under CLI Tools.", "%s: %s (%s)", t.Name, t.Error, t.ConfigPath)
			continue
		}
		if !t.Configured {
			continue
		}
		apply := "Open " + t.Name + " under CLI Tools and press Apply."
		base, local := Origin(t.BaseURL)
		if base == "" {
			r.add(area, Problem, apply, "%s has no usable address of 9FlowGo", t.Name)
			continue
		}
		here, _ := Origin(f.Base)
		if ours := local && port(base) == port(here); !ours {
			switch answers, asked := f.Answers[base]; {
			case asked && answers:
				good++ // a 9FlowGo elsewhere, with keys and accounts of its own
			case local && f.Running:
				r.add(area, Problem, apply, "%s looks for 9FlowGo at %s, but it runs at %s", t.Name, base, f.Base)
			case local:
				r.add(area, Warning, "Start 9FlowGo on that port, or press Apply under CLI Tools.", "%s looks for 9FlowGo at %s, not at %s", t.Name, base, f.Base)
			default:
				r.add(area, Problem, "Start 9FlowGo there, or its tunnel, or press Apply under CLI Tools.", "%s uses %s, where 9FlowGo does not answer", t.Name, base)
			}
			continue
		}
		if f.readable() && f.NeedKey && t.KeyHint != "" && !keyWorks(f, t.KeyHint) {
			r.add(area, Problem, apply, "%s uses an API key that is unknown, switched off or expired", t.Name)
			continue
		}
		if m, p := withoutAccount(f, t); m != "" {
			r.add(area, Warning, "Connect "+p+", or choose another model under CLI Tools.", "%s uses %s, for which there is no account", t.Name, m)
			continue
		}
		good++
	}
	if good > 0 {
		r.add(area, OK, "", "%s set up well", count(good, "tool"))
	}
}

// withoutAccount finds a model of the tool that nothing can serve. Names
// without a provider are left alone: they are resolved in more than one way.
func withoutAccount(f Facts, t clitools.Status) (model, provider string) {
	if !f.readable() {
		return "", ""
	}
	for _, m := range append([]string{t.Model}, t.Models...) {
		if !strings.Contains(m, "/") {
			continue
		}
		if p, ok, known := f.Serves(m); known && !ok {
			return m, p
		}
	}
	return "", ""
}

func (r *report) proxy(f Facts) {
	if len(f.Redirected) > 0 && !f.ProxyAnswers {
		r.add("MITM", Problem, "Start the MITM server in the dashboard, or switch the tool off there.",
			"%s cannot reach its servers: they are redirected to this computer, but the MITM server does not run", strings.Join(f.Redirected, ", "))
	}
}

func keyWorks(f Facts, hint string) bool {
	return slices.ContainsFunc(f.Keys, func(k *access.APIKey) bool {
		return clitools.KeyHint(k.Key) == hint && k.Active && (k.ExpiresAt == nil || k.ExpiresAt.After(f.Now))
	})
}

// Origin is the scheme, host and port of an address, and whether that is this
// computer. It is empty for what is not an address.
func Origin(raw string) (origin string, local bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme + "://" + u.Host, u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
}

func port(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	if p := u.Port(); p != "" {
		return p
	}
	return map[string]string{"http": "80", "https": "443"}[u.Scheme]
}

// hideEmail keeps an account recognizable in a report that is shown to others.
func hideEmail(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		if name, host, ok := strings.Cut(w, "@"); ok && name != "" && strings.Contains(host, ".") {
			first := []rune(name)[:1]
			words[i] = string(first) + "***@" + host
		}
	}
	return strings.Join(words, " ")
}

func clock(t, now time.Time) string {
	t = t.In(now.Location())
	if t.Sub(now) > 20*time.Hour {
		return t.Format("Jan 2, 15:04")
	}
	return t.Format("15:04")
}

func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

func sameVersion(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

func quote(path string) string { return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'" }
