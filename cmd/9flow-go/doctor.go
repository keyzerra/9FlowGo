package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/inbound/cli"
	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/mitm"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/release"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/sqlite"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
	"github.com/keyzerra/9FlowGo/internal/application/doctor"
	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	appversion "github.com/keyzerra/9FlowGo/internal/application/version"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// runDoctor is `9flow-go doctor`. It only reads.
func runDoctor(cfg config, svc *clitools.Service, args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	asJSON, offline := fs.Bool("json", false, ""), fs.Bool("offline", false, "")
	switch err := fs.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		fmt.Print(cli.DoctorHelp)
		return nil
	case err != nil:
		return fmt.Errorf("%w (try: 9flow-go doctor --help)", err)
	case fs.NArg() > 0:
		return fmt.Errorf("doctor does not know %q (try: 9flow-go doctor --help)", fs.Arg(0))
	}
	colored := cli.Interactive() && !*asJSON
	if colored {
		cli.NewUI() // makes older Windows terminals show colors
	}
	found := doctor.Examine(gatherFacts(cfg, svc, !*offline))
	if err := cli.PrintFindings(os.Stdout, found, colored, *asJSON); err != nil {
		return err
	}
	if doctor.Worst(found) == doctor.Problem {
		os.Exit(1)
	}
	return nil
}

// gatherFacts looks at the installation. Nothing is created or changed, so
// that it can also run beside a gateway that works.
func gatherFacts(cfg config, svc *clitools.Service, online bool) doctor.Facts {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	f := doctor.Facts{Now: time.Now(), Version: version, DataDir: cfg.DataDir, OtherProgram: otherProgram(), Answers: map[string]bool{}}

	f.Base = localURL(cfg.Addr)
	addr := cfg.Addr
	if r, ok := readRunFile(cfg.DataDir); ok && isOurs(localURL(r.Addr)) { // on another port than ours, perhaps
		addr, f.Base, f.Running, f.RunningVersion = r.Addr, localURL(r.Addr), true, r.Version
	} else {
		f.Running, f.PortTaken = probe(cfg.Addr, f.Base)
	}
	if host, _, err := net.SplitHostPort(addr); err == nil {
		ip := net.ParseIP(host)
		f.Public = host != "localhost" && (ip == nil || !ip.IsLoopback())
	}
	var st struct{ UsingDefaultPassword bool }
	f.DefaultPassword = f.Running && getJSON(f.Base+"/api/auth/status", &st) == nil && st.UsingDefaultPassword

	f.Tools = svc.All()
	readData(ctx, cfg.DataDir, &f)
	f.Redirected = mitm.Redirected()
	if len(f.Redirected) > 0 {
		if c, err := net.DialTimeout("tcp", "127.0.0.1:443", 2*time.Second); err == nil {
			_ = c.Close()
			f.ProxyAnswers = true
		}
	}

	// What takes a while, all at once.
	var wg sync.WaitGroup
	var mu sync.Mutex
	if check, _ := updateURLs(version, os.Getenv); online && check != "" {
		wg.Go(func() {
			latest, err := release.Checker{URL: check}.Latest(ctx)
			f.LatestErr = brief(err)
			if err == nil && appversion.Compare(latest, version) > 0 {
				f.Latest = strings.TrimPrefix(latest, "v")
			}
		})
	}
	asked := map[string]bool{f.Base: true}
	for _, t := range f.Tools {
		base, local := doctor.Origin(t.BaseURL)
		if !t.Configured || base == "" || asked[base] {
			continue
		}
		asked[base] = true
		wg.Go(func() {
			ok := answers(ctx, base, local)
			mu.Lock()
			defer mu.Unlock()
			f.Answers[base] = ok
		})
	}
	wg.Wait()
	return f
}

// readData fills in what the data folder tells.
func readData(ctx context.Context, dir string, f *doctor.Facts) {
	path := filepath.Join(dir, "router.db")
	file, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		f.DataMissing = true
		return
	}
	if err != nil {
		f.DBErr = err
		return
	}
	if w, err := os.OpenFile(path, os.O_RDWR, 0); err != nil {
		f.DataErr = err
	} else {
		_ = w.Close()
	}
	if folder, err := os.Stat(dir); err == nil && runtime.GOOS != "windows" {
		for _, who := range []os.FileMode{0o010, 0o001} { // the group, everybody
			f.DataOpen = f.DataOpen || folder.Mode()&who != 0 && file.Mode()&(who<<2) != 0
		}
	}
	db, err := sqlite.OpenReadOnly(path)
	if err != nil {
		f.DBErr = err
		return
	}
	defer db.Close()
	if f.DBErr = db.Check(ctx); f.DBErr != nil {
		return
	}
	conns, combos, keys := &sqlite.ConnectionRepo{DB: db}, &sqlite.ComboRepo{DB: db}, &sqlite.APIKeyRepo{DB: db}
	var errs [4]error
	f.Connections, errs[0] = conns.List(ctx)
	f.Combos, errs[1] = combos.List(ctx)
	f.Keys, errs[2] = keys.List(ctx)
	settings, err := (&sqlite.SettingsRepo{DB: db}).Get(ctx)
	errs[3], f.NeedKey = err, settings.RequireAPIKey
	if f.DBOld = errors.Join(errs[:]...); f.DBOld != nil {
		return
	}
	cat, err := catalogadapter.WithOAuthFile(filepath.Join(dir, "oauth-providers.json"))
	if err != nil {
		f.DBOld = err
		return
	}
	f.Serves = serves(ctx, &gateway.Resolver{Connections: conns, Catalog: cat, Nodes: &sqlite.NodeRepo{DB: db}, Aliases: &sqlite.AliasRepo{DB: db},
		Combos: combos, Injections: &sqlite.InjectionRepo{DB: db}}, f)
}

// serves looks up now, while the database is open, which models have an account.
func serves(ctx context.Context, r *gateway.Resolver, f *doctor.Facts) func(string) (string, bool, bool) {
	type answer struct {
		provider  string
		ok, known bool
	}
	look := func(model string) answer {
		if c, err := r.Combo(ctx, model); err != nil || c != nil {
			return answer{model, err == nil, err == nil}
		}
		ref, p, err := r.ModelRef(ctx, model)
		if errors.Is(err, shared.ErrNotFound) { // its provider is gone
			name, _, _ := strings.Cut(model, "/")
			return answer{name, false, true}
		}
		if err != nil {
			return answer{}
		}
		for _, c := range f.Connections {
			if c.Active && (c.Provider == ref.Provider || p.CredentialFallback != "" && c.Provider == p.CredentialFallback) {
				return answer{p.Name, true, true}
			}
		}
		return answer{p.Name, p.NoAuth, true}
	}
	all := map[string]answer{}
	add := func(models ...string) {
		for _, m := range models {
			if _, have := all[m]; !have && m != "" {
				all[m] = look(m)
			}
		}
	}
	for _, c := range f.Combos {
		add(c.Models...)
	}
	for _, t := range f.Tools {
		if t.Configured {
			add(append([]string{t.Model}, t.Models...)...)
		}
	}
	return func(model string) (string, bool, bool) {
		a := all[model]
		return a.provider, a.ok, a.known
	}
}

// answers reports whether 9FlowGo is at base. A proxy of the system is for
// other computers only.
func answers(ctx context.Context, base string, local bool) bool {
	if local {
		return isOurs(base)
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var h struct{ App string }
	return json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&h) == nil && h.App == "9flow-go"
}

// otherProgram is the 9flow-go a terminal starts, if that is not this one.
func otherProgram() string {
	path, err := exec.LookPath("9flow-go")
	if err != nil {
		return ""
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	a, errA := os.Stat(path)
	b, errB := os.Stat(exe)
	if errA != nil || errB != nil || os.SameFile(a, b) {
		return ""
	}
	return path
}

// brief leaves out the address, which the reader has not asked for.
func brief(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}
