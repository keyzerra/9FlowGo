// Command router is the composition root: it reads configuration, builds the
// adapters, injects them into the use cases and serves HTTP.
package main

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	_ "time/tzdata" // auto-ping schedules name a time zone

	"github.com/keyzerra/9FlowGo/internal/adapter/inbound/cli"
	httpadapter "github.com/keyzerra/9FlowGo/internal/adapter/inbound/http"
	catalogadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/clock"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/configfs"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/headroom"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/legacy9router"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/logbuffer"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/mcpbridge"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/mitm"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/modelcatalog"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/oauth"
	odysseusadapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/odysseus"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/oidc"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/pxrender"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/quota"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/realdns"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/relaydeploy"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/release"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/requestlog"
	samlsp "github.com/keyzerra/9FlowGo/internal/adapter/outbound/saml"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/selfupdate"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/sqlite"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/terminal"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/toolbox"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/translator"
	tunneladapter "github.com/keyzerra/9FlowGo/internal/adapter/outbound/tunnel"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/upstream"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/useragent"
	"github.com/keyzerra/9FlowGo/internal/application/arena"
	"github.com/keyzerra/9FlowGo/internal/application/autoping"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
	"github.com/keyzerra/9FlowGo/internal/application/dashauth"
	"github.com/keyzerra/9FlowGo/internal/application/gateway"
	"github.com/keyzerra/9FlowGo/internal/application/injection"
	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/application/migration"
	"github.com/keyzerra/9FlowGo/internal/application/oauthflow"
	"github.com/keyzerra/9FlowGo/internal/application/odysseus"
	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/application/tokensaver"
	"github.com/keyzerra/9FlowGo/internal/application/tunnel"
	appversion "github.com/keyzerra/9FlowGo/internal/application/version"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/auth"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
)

type config struct {
	Addr          string
	DataDir       string
	AdminToken    string
	APIKeySecret  string
	MachineID     string
	LogLevel      slog.Level
	HeaderTimeout time.Duration
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// hostChosen holds the HOSTNAME that came from --host, for the gateway started
// next. It says nothing about another value a shell sets later.
const hostChosen = "FLOWGO_HOST_CHOSEN"

// listenHost is the address to listen on. Shells such as Git Bash, and
// containers, set HOSTNAME to the name of the computer: nobody chose that, and
// it would open 9FlowGo to the network. --host takes the name all the same.
func listenHost() string {
	h := env("HOSTNAME", "127.0.0.1")
	if os.Getenv(hostChosen) == h {
		return h
	}
	name, _ := os.Hostname()
	if isComputerName(h, name) || isComputerName(h, os.Getenv("COMPUTERNAME")) {
		return "127.0.0.1"
	}
	return h
}

// isComputerName compares names with or without their domain.
func isComputerName(host, name string) bool {
	if name == "" || net.ParseIP(host) != nil {
		return false
	}
	host, _, _ = strings.Cut(host, ".")
	name, _, _ = strings.Cut(name, ".")
	return strings.EqualFold(host, name)
}

func loadConfig() config {
	home, _ := os.UserHomeDir()
	c := config{
		Addr:          listenHost() + ":" + env("PORT", "20128"),
		DataDir:       env("DATA_DIR", filepath.Join(home, ".9flow-go")),
		AdminToken:    os.Getenv("ADMIN_TOKEN"),
		APIKeySecret:  os.Getenv("API_KEY_SECRET"),
		MachineID:     os.Getenv("MACHINE_ID"),
		HeaderTimeout: 120 * time.Second,
	}
	if d, err := time.ParseDuration(os.Getenv("UPSTREAM_HEADER_TIMEOUT")); err == nil {
		c.HeaderTimeout = d
	}
	if os.Getenv("LOG_LEVEL") == "debug" {
		c.LogLevel = slog.LevelDebug
	}
	return c
}

// mcpToken derives the bridge token Cowork sends to /api/mcp/* (stable
// across restarts, valid for nothing else).
func mcpToken(secret string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("router-go mcp bridge")) // the old name stays: saved configurations hold this token
	return hex.EncodeToString(m.Sum(nil))
}

func machineID(cfg config) string {
	if cfg.MachineID != "" {
		return cfg.MachineID
	}
	return upstream.ConsistentMachineID(cfg.DataDir, "")
}

// Each release carries a manifest with its version, files and checksums
// (.github/scripts/release-manifest.sh).
const (
	releasePage    = "https://github.com/keyzerra/9FlowGo/releases/latest"
	updateManifest = releasePage + "/download/update.json"
)

// updateURLs tells where to look for a newer version and where to install it
// from. UPDATE_CHECK_URL=off turns both off. A build without a version number
// does not look by itself: every release would be newer.
func updateURLs(version string, getenv func(string) string) (check, manifest string) {
	check, manifest = getenv("UPDATE_CHECK_URL"), getenv("UPDATE_MANIFEST_URL")
	switch {
	case check == "off":
		return "", ""
	case check == "" && manifest == "" && version != "dev":
		return updateManifest, updateManifest
	case check == "":
		check = manifest
	}
	return check, manifest
}

// app holds the wired adapters shared by the server and the CLI subcommands.
type app struct {
	db       *sqlite.DB
	cat      *catalogadapter.Static
	conns    *sqlite.ConnectionRepo
	combos   *sqlite.ComboRepo
	aliases  *sqlite.AliasRepo
	keys     *sqlite.APIKeyRepo
	nodes    *sqlite.NodeRepo
	settings *sqlite.SettingsRepo
	usage    *sqlite.UsageRepo
	pricing  *sqlite.PricingRepo
	pools    *sqlite.ProxyPoolRepo
}

func openApp(ctx context.Context, cfg config) (*app, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	path := filepath.Join(cfg.DataDir, "router.db")
	_, err := os.Stat(path)
	fresh := errors.Is(err, fs.ErrNotExist)
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if fresh { // nothing is new to a new user
		_ = seenFile(cfg.DataDir).Save(version)
	}
	cat, err := catalogadapter.WithOAuthFile(filepath.Join(cfg.DataDir, "oauth-providers.json"))
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("load catalog: %w", err)
	}
	return &app{
		db: db, cat: cat,
		conns: &sqlite.ConnectionRepo{DB: db}, combos: &sqlite.ComboRepo{DB: db}, aliases: &sqlite.AliasRepo{DB: db},
		keys: &sqlite.APIKeyRepo{DB: db}, nodes: &sqlite.NodeRepo{DB: db}, settings: &sqlite.SettingsRepo{DB: db},
		usage: &sqlite.UsageRepo{DB: db}, pricing: &sqlite.PricingRepo{DB: db}, pools: &sqlite.ProxyPoolRepo{DB: db},
	}, nil
}

// seenFile keeps the last version whose news was seen. It is not in the
// database: a backup of another day must not bring the news back.
type seenFile string // the data folder

func (d seenFile) path() string { return filepath.Join(string(d), "seen-version") }

func (d seenFile) Load() string {
	b, _ := os.ReadFile(d.path())
	return strings.TrimSpace(string(b))
}

func (d seenFile) Save(v string) error { return os.WriteFile(d.path(), []byte(v+"\n"), 0o600) }

// importer reads a 9router database file.
func (a *app) importer(from string, log *slog.Logger) *migration.Importer {
	return &migration.Importer{
		Source: &legacy9router.Reader{Path: from, KnownProvider: func(id string) bool {
			_, ok := a.cat.Lookup(id)
			return ok
		}, Options: func(provider string, custom bool, data map[string]any) (map[string]string, []string) {
			p, ok := a.cat.Lookup(provider)
			if !ok || custom {
				p = catalog.Provider{ID: provider, Custom: custom}
			}
			return httpadapter.LegacyOptions(p, data)
		}},
		Models:   &sqlite.ModelPrefsRepo{DB: a.db},
		Settings: a.settings, Auth: &sqlite.AuthConfigRepo{DB: a.db}, Nodes: a.nodes, ProxyPools: a.pools, Connections: a.conns, Combos: a.combos,
		Aliases: a.aliases, Keys: a.keys, Pricing: a.pricing, Logger: log,
		MITMAliases: &sqlite.MITMAliasRepo{DB: a.db}, Usage: a.usage,
	}
}

// restore9router replaces the configuration with a backup file made by 9router,
// or leaves everything as it was.
func (a *app) restore9router(dir string, log *slog.Logger) func(context.Context, map[string]any) (any, error) {
	return func(ctx context.Context, payload map[string]any) (any, error) {
		path, remove, err := legacy9router.OpenExport(ctx, dir, payload)
		if err != nil {
			return nil, err
		}
		defer remove()
		backup := &sqlite.Backup{DB: a.db}
		before, err := backup.Export(ctx)
		if err != nil {
			return nil, err
		}
		im := a.importer(path, log)
		im.ReplaceAuth, im.Usage = true, nil
		rep := &migration.Report{}
		if err = backup.Clear(ctx); err == nil {
			rep, err = im.Run(ctx)
		}
		if err != nil {
			raw, _ := json.Marshal(before) // rows as JSON values, the way Import takes them
			var old map[string]any
			_ = json.Unmarshal(raw, &old)
			if _, rerr := backup.Import(context.WithoutCancel(ctx), old); rerr != nil {
				err = errors.Join(err, rerr)
			}
			return nil, err
		}
		return rep, nil
	}
}

func fail(log *slog.Logger, msg string, err error) {
	log.Error(msg, "err", err)
	os.Exit(1)
}

// version is set at build time: go build -ldflags "-X main.version=1.2.3".
var version = "dev"

// consoleLogs keeps the last log lines for the dashboard console.
var consoleLogs = logbuffer.New(logbuffer.MaxLines)

const helpText = "9FlowGo - High Performance AI Routing Infrastructure\n\n" +
	"usage: 9flow-go                              start the gateway and choose what to open\n" +
	"       9flow-go serve                        run the gateway only, with its log (the default without a terminal)\n" +
	"       9flow-go import-9router [--from PATH]   import data from a 9router database (default ~/.9router/db/data.sqlite)\n" +
	"       9flow-go reset-password                 clear the dashboard password (login falls back to INITIAL_PASSWORD / default, sessions revoked)\n" +
	"       9flow-go connect <server-url> [...]     point local CLI tools at a 9FlowGo server (--help for options)\n" +
	"       9flow-go show [tool...] [--json]        show the router settings in local CLI tool configs\n" +
	"       9flow-go tools [install|update|remove TOOL]  install, update or remove coding tools (--help for more)\n" +
	"       9flow-go doctor                         look for problems and say what to do about them (--help for options)\n" +
	"       9flow-go menu [--server URL]            the terminal menus of a running 9FlowGo\n" +
	"       9flow-go xai video --prompt \"...\"       generate a video through the local gateway\n" +
	"       9flow-go tray                           run the gateway with a system tray icon\n" +
	"       9flow-go autostart enable|disable|status  start the tray at login\n" +
	"       9flow-go uninstall                      take 9FlowGo off this computer; asks before it does anything\n" +
	"       9flow-go --version                      print the version\n\n" +
	"options:\n" +
	"       -p, --port PORT                       port to listen on (default 20128, or $PORT)\n" +
	"       -H, --host HOST                       address to listen on (default 127.0.0.1, or $HOSTNAME)"

func main() {
	if len(os.Args) == 2 && os.Args[1] == upstream.DevinToolsCommand { // started by Devin CLI
		if err := upstream.ServeDevinTools(os.Stdin, os.Stdout, os.Stderr); err != nil {
			os.Exit(1)
		}
		return
	}
	args, err := listenOptions(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}
	if args, err = commandOptions(args); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}
	cfg := loadConfig()
	log := slog.New(consoleLogs.Handler(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel})))
	slog.SetDefault(log)

	if len(args) > 0 {
		switch args[0] {
		case "import-9router":
			runImport(cfg, log, args[1:])
			return
		case "reset-password":
			runResetPassword(cfg, log)
			return
		case mitm.ServerCommand: // started elevated by the MITM manager
			os.Exit(mitm.RunServer(cfg.DataDir))
		case "serve":
		case "connect", "show", "menu", "xai", "tray", "autostart", "tools", "uninstall", "doctor":
			if err := runCLI(cfg, log, args[0], args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
				fmt.Fprintln(os.Stderr, "error:", err)
				os.Exit(1)
			}
			return
		case "-v", "--version", "version":
			fmt.Println(version)
			return
		case "-h", "--help", "help":
			fmt.Println(helpText)
			return
		default:
			fmt.Fprintf(os.Stderr, "unknown command %q (try --help)\n", args[0])
			os.Exit(2)
		}
	} else if cli.Interactive() {
		if err := runCLI(cfg, log, "", nil); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
	serve(cfg, log)
}

// listenOptions takes --port and --host off the front of the command line.
// They are set as PORT and HOSTNAME, which a gateway started later inherits.
func listenOptions(args []string) ([]string, error) {
	for len(args) > 0 {
		name, value, joined := strings.Cut(args[0], "=")
		key := map[string]string{"-p": "PORT", "--port": "PORT", "-H": "HOSTNAME", "--host": "HOSTNAME"}[name]
		if key == "" {
			break
		}
		if !joined {
			if len(args) < 2 {
				return nil, fmt.Errorf("%s needs a value", name)
			}
			value, args = args[1], args[1:]
		}
		if n, err := strconv.Atoi(value); key == "PORT" && (err != nil || n < 1 || n > 65535) {
			return nil, fmt.Errorf("%q is not a port", value)
		}
		if value == "" {
			return nil, fmt.Errorf("%s needs a value", name)
		}
		_ = os.Setenv(key, value)
		if key == "HOSTNAME" {
			_ = os.Setenv(hostChosen, value)
		}
		args = args[1:]
	}
	return args, nil
}

// commandOptions looks at what follows a command that has no options of its own.
// Asking for help must not run it, least of all reset-password, and a word it
// does not know is not passed over in silence. serve and tray also take --port
// and --host here.
func commandOptions(args []string) ([]string, error) {
	if len(args) < 2 {
		return args, nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "serve", "tray", "reset-password", "autostart", "xai":
	default:
		return args, nil
	}
	if slices.Contains([]string{"-h", "--help", "help"}, rest[0]) {
		return []string{"help"}, nil
	}
	switch cmd {
	case "autostart", "xai":
		return args, nil
	case "serve", "tray":
		var err error
		if rest, err = listenOptions(rest); err != nil {
			return nil, err
		}
	}
	if len(rest) > 0 {
		return nil, fmt.Errorf("%s does not know %q (try --help)", cmd, rest[0])
	}
	return []string{cmd}, nil
}

// runResetPassword clears the dashboard password from the machine running
// 9FlowGo (lockout recovery; needs access to DATA_DIR).
func runResetPassword(cfg config, log *slog.Logger) {
	ctx := context.Background()
	a, err := openApp(ctx, cfg)
	if err != nil {
		fail(log, "open", err)
	}
	defer a.db.Close()
	svc := &dashauth.Service{Repo: &sqlite.AuthConfigRepo{DB: a.db}}
	if err := svc.ResetPassword(ctx); err != nil {
		fail(log, "reset-password", err)
	}
	fmt.Println("dashboard password cleared: log in from this machine with INITIAL_PASSWORD (or the default) and set a new one")
}

// runImport copies settings, providers, proxy pools, connections, combos, aliases, keys,
// pricing and usage history from a 9router SQLite database. Re-running it is
// safe: records are updated in place and known usage is not added twice.
func runImport(cfg config, log *slog.Logger, args []string) {
	fs := flag.NewFlagSet("import-9router", flag.ExitOnError)
	home, _ := os.UserHomeDir()
	from := fs.String("from", filepath.Join(home, ".9router", "db", "data.sqlite"), "path to the 9router data.sqlite")
	_ = fs.Parse(args)
	if _, err := os.Stat(*from); err != nil {
		fmt.Fprintf(os.Stderr, "error: there is no 9Router database at %s. Name the file: 9flow-go import-9router --from PATH\n", *from)
		os.Exit(1)
	}

	ctx := context.Background()
	a, err := openApp(ctx, cfg)
	if err != nil {
		fail(log, "open", err)
	}
	defer a.db.Close()
	im := a.importer(*from, log)
	rep, err := im.Run(ctx)
	if err != nil {
		fail(log, "import", err)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}

func serve(cfg config, log *slog.Logger) { serveCtx(context.Background(), cfg, log) }

// serveCtx runs the gateway until parent is cancelled or a signal arrives.
func serveCtx(parent context.Context, cfg config, log *slog.Logger) {
	if cfg.AdminToken == "" {
		log.Info("ADMIN_TOKEN not set: the management API accepts dashboard sessions only")
	}
	if cfg.APIKeySecret == "" {
		secret, err := savedSecret(cfg.DataDir, "api-key-secret")
		if err != nil {
			fail(log, "API key secret", err)
		}
		cfg.APIKeySecret = secret
	}

	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()

	a, err := openApp(ctx, cfg)
	if err != nil {
		fail(log, "startup", err)
	}
	defer a.db.Close()

	clk := clock.System{}
	keyFormat := access.KeyFormat{Secret: []byte(cfg.APIKeySecret)}
	planner := routing.NewComboPlanner()
	oauthClient := oauth.New()

	// Upstream calls must not follow the hosts entries of the MITM proxy.
	realdns.Install()
	mitmMgr := mitm.NewManager(cfg.DataDir, upstream.RawMachineID(cfg.DataDir), a.settings, &sqlite.MITMAliasRepo{DB: a.db}, log)
	mitmMgr.LocalBase = "http://localhost:" + strconv.Itoa(portOf(cfg.Addr))

	// Use cases
	prefs := &sqlite.ModelPrefsRepo{DB: a.db}
	pxMonitor := pxrender.NewMonitor(filepath.Join(cfg.DataDir, "pxpipe"))
	modelCat := &modelcatalog.Store{Path: filepath.Join(cfg.DataDir, "model-catalog.json"), Client: &http.Client{Timeout: 90 * time.Second}}
	modelCat.Load()
	tr := translator.New()
	exec := upstream.NewHTTPExecutor(cfg.HeaderTimeout)
	exec.Translator = tr
	exec.DataDir = cfg.DataDir
	resolver := &gateway.Resolver{Connections: a.conns, Catalog: a.cat, Nodes: a.nodes, Aliases: a.aliases, Combos: a.combos, Prefs: prefs, Injections: &sqlite.InjectionRepo{DB: a.db}}
	injections := &injection.Service{Repo: resolver.Injections, Combos: a.combos, Aliases: a.aliases, ModelRef: resolver.ModelRef, Clock: clk, NewID: management.NewID}
	quotas := &quota.Fetcher{Client: &http.Client{Timeout: 20 * time.Second, Transport: useragent.Wrap(nil)},
		MimoUsage: func(ctx context.Context, psd map[string]any) map[string]any {
			call := port.UpstreamCall{}
			if b, err := json.Marshal(psd); err == nil {
				call.Options = map[string]string{"oauth_psd": string(b)}
			}
			return exec.MimoAccountUsage(ctx, call)
		}}
	chat := gateway.NewChatService(gateway.Deps{
		Quota:    quotas,
		Resolver: resolver, Connections: a.conns, Keys: a.keys, Settings: a.settings, Usage: a.usage,
		Pricing: modelcatalog.Pricing{PricingRepository: a.pricing, Store: modelCat}, Translator: tr, Executor: exec,
		Refresher: oauthClient, ProxyPools: a.pools, Caps: catalogadapter.CodeBuddyCaps{Next: modelCat}, Levels: modelcatalog.ThinkingLevels, ThinkingFormat: modelcatalog.ThinkingFormat, Saver: &tokensaver.Saver{Headroom: headroom.Client{}, Imager: pxrender.Renderer{}, Pxpipe: pxMonitor, Logger: log,
			PxpipeModels: tokensaver.ParsePxpipeModels(os.Getenv("PXPIPE_MODELS"))}, Clock: clk, KeyFormat: keyFormat, Logger: log,
	}, planner)
	if os.Getenv("ENABLE_REQUEST_LOGS") == "true" {
		dir := filepath.Join(cfg.DataDir, "logs")
		chat.SetRequestLog(&requestlog.Logger{Dir: dir})
		log.Warn("request logging enabled: request and response bodies are written to disk", "dir", dir)
	}

	cfInstaller := &tunneladapter.CloudflaredInstaller{Dir: filepath.Join(cfg.DataDir, "bin")}
	cloudflared := &tunneladapter.Cloudflared{Token: os.Getenv("CLOUDFLARE_TUNNEL_TOKEN"), PublicURL: os.Getenv("CLOUDFLARE_TUNNEL_URL"),
		Fallback: cfInstaller.Path(), PIDFile: filepath.Join(cfg.DataDir, "tunnel", "cloudflared.pid")}
	tailscale := &tunneladapter.Tailscale{Dir: filepath.Join(cfg.DataDir, "tailscale"), BinDir: filepath.Join(cfg.DataDir, "bin"),
		Password: mitmMgr.SudoPassword}
	tunnels := &tunnel.Service{
		Drivers:    []tunnel.Driver{cloudflared, tailscale},
		Installers: map[string]tunnel.Installer{"cloudflare": cfInstaller, "tailscale": &tunneladapter.TailscaleInstaller{Driver: tailscale}},
		Healthy:    tunneladapter.Healthy, WarmUp: 8 * time.Second,
		Logger:   log,
		Settings: a.settings, LocalPort: portOf(cfg.Addr), Clock: clk,
		Online: tunneladapter.Online, Fingerprint: tunneladapter.Fingerprint,
	}
	cloudflared.OnURL = func(u string) { tunnels.URLChanged("cloudflare", u) }
	cloudflared.OnExit = func() { tunnels.Recover(ctx, "unexpected-exit") }
	if w := os.Getenv("TUNNEL_WORKER_URL"); w != "" {
		if strings.HasPrefix(w, "https://") {
			tunnels.Registry = &tunneladapter.RegistryClient{BaseURL: w}
			log.Info("tunnel registry enabled: quick-tunnel URLs are sent to it", "registry", w)
		} else {
			log.Warn("TUNNEL_WORKER_URL ignored: it must be an https URL")
		}
	}

	run, err := newRunFile(cfg.Addr)
	if err != nil {
		fail(log, "startup", err)
	}
	versions := &appversion.Service{Current: version, Clock: clk, Page: releasePage, Seen: seenFile(cfg.DataDir)}
	var restart atomic.Bool
	checkURL, manifestURL := updateURLs(version, os.Getenv)
	if checkURL != "" {
		if strings.HasPrefix(checkURL, "https://") {
			versions.Source = release.Checker{URL: checkURL}
		} else {
			log.Warn("UPDATE_CHECK_URL ignored: must be https")
		}
	}
	if manifestURL != "" {
		up := &selfupdate.Updater{ManifestURL: manifestURL}
		switch k := os.Getenv("UPDATE_PUBLIC_KEY"); {
		case !strings.HasPrefix(manifestURL, "https://"):
			log.Warn("UPDATE_MANIFEST_URL ignored: must be https")
			up = nil
		case k != "":
			pub, err := selfupdate.ParsePublicKey(k)
			if err != nil {
				fail(log, "update public key", err)
			}
			up.PublicKey = pub
		case manifestURL != updateManifest:
			log.Warn("self-update enabled without UPDATE_PUBLIC_KEY: only the SHA-256 from the manifest protects updates")
		}
		if up != nil {
			versions.Updater = up
			versions.Restart = func() { mitmMgr.KillByPIDFile(); restart.Store(true); stop() }
		}
	}

	jwtSecret, err := loadJWTSecret(cfg.DataDir)
	if err != nil {
		fail(log, "jwt secret", err)
	}
	dashAuth := &dashauth.Service{Repo: &sqlite.AuthConfigRepo{DB: a.db}, Secret: jwtSecret,
		InitialPassword: os.Getenv("INITIAL_PASSWORD"), Clock: clk, Limiter: auth.NewLimiter(), OIDC: &oidc.Client{}, SAML: &samlsp.SP{}, Keys: a.keys}

	mcpBridge := &mcpbridge.Bridge{Plugins: mcpbridge.DefaultPlugins, Logger: log}
	defer mcpBridge.Close()

	terminals := &terminal.Manager{}
	tools := localTools(cfg.DataDir)
	srv := &httpadapter.Server{
		Shutdown:     stop,
		Chat:         chat,
		Auth:         dashAuth,
		CookieSecure: os.Getenv("AUTH_COOKIE_SECURE") == "true",
		Version:      versions,
		Tunnel:       tunnels,
		Models: &gateway.ModelsService{Resolver: resolver, Connections: a.conns, Live: chat.LiveModelIDs,
			LiveCatalogs: catalogadapter.LiveCatalogs, AccountModels: chat.AccountModels,
			Installed:      func(string) bool { return clitools.DevinInstalled(cliEnv()) },
			PublicCatalogs: map[string]bool{"opencode": true},
			Public:         func(ctx context.Context, _ string) ([]map[string]any, error) { return upstream.OpenCodeFreeModels(ctx) },
			Caps:           catalogadapter.CodeBuddyCaps{Next: modelCat}, Levels: modelcatalog.ThinkingLevels},
		Connections: &management.ConnectionService{Repo: a.conns, Resolver: resolver, Clock: clk, ProxyPools: a.pools},
		CLITools: &clitools.Service{Env: cliEnv(), Files: configfs.Files{}, DefaultKey: firstActiveKey(a.keys, clk), OMPCredential: sqlite.UpsertOMPCredential,
			Levels: func(model string) []string {
				prov, id := splitModel(a.cat, model)
				return modelcatalog.ThinkingLevels(prov, id, catalogadapter.CodeBuddyCaps{Next: modelCat}.Caps(prov, id))
			},
			Context: func(model string) int {
				prov, id := splitModel(a.cat, model)
				switch n := (catalogadapter.CodeBuddyCaps{Next: modelCat}).Caps(prov, id)["contextWindow"].(type) {
				case float64:
					return int(n)
				case int64:
					return int(n)
				case int:
					return n
				}
				return 0
			}},
		Toolbox: tools,
		Odysseus: &odysseus.Service{Local: localOdysseus(cfg.DataDir), Remote: odysseusadapter.New(), Clock: clk, DefaultKey: firstActiveKey(a.keys, clk),
			Store: odysseusadapter.FileStore{Path: filepath.Join(cfg.DataDir, "odysseus-session"), Secret: jwtSecret}},
		ProxyPools: &management.ProxyPoolService{Deployer: &relaydeploy.Deployer{}, Repo: a.pools, Connections: a.conns, Settings: a.settings,
			Tester: upstream.ProxyTester{}, Clock: clk},
		Combos: &management.ComboService{Repo: a.combos, Planner: planner, Sticky: chat.Sticky(), Clock: clk,
			Connections: a.conns, CursorCatalog: &management.CursorCatalog{Headers: upstream.CursorHeadersForCatalog}, NameTaken: injections.NameTaken},
		Aliases:  &management.AliasService{Repo: a.aliases},
		Nodes:    &management.NodeService{Repo: a.nodes, Catalog: a.cat, Connections: a.conns, Prefs: prefs, Settings: a.settings, Images: &sqlite.ProviderImageRepo{DB: a.db}},
		Keys:     &management.KeyService{Repo: a.keys, Format: keyFormat, MachineID: machineID(cfg), Clock: clk},
		Settings: &management.SettingsService{Repo: a.settings, Planner: planner},
		Usage: &management.UsageService{Repo: a.usage, Pricing: a.pricing, Clock: clk,
			Names: management.UsageNames{Connections: a.conns, Keys: a.keys, Nodes: a.nodes, Catalog: a.cat}},
		OAuth: &oauthflow.Service{Client: oauthClient, Providers: resolver, Connections: a.conns, Clock: clk,
			NewID: management.NewID},
		ModelAdmin: &management.ModelService{Catalog: a.cat, Nodes: a.nodes, Prefs: prefs, Aliases: a.aliases,
			Connections: a.conns, Settings: a.settings, Caps: catalogadapter.CodeBuddyCaps{Next: modelCat}, Levels: modelcatalog.ThinkingLevels, Clock: clk},
		CatalogSync:    modelCat,
		DefaultPrices:  func() any { return modelcatalog.DefaultPrices() },
		Logs:           consoleLogs,
		MCP:            mcpBridge,
		Headroom:       &headroom.Manager{Dir: filepath.Join(cfg.DataDir, "headroom")},
		Backup:         &sqlite.Backup{DB: a.db},
		DatabasePath:   homeRelative(filepath.Join(cfg.DataDir, "router.db")),
		Restore9router: a.restore9router(cfg.DataDir, log),
		Pxpipe:         pxMonitor,
		MITM:           mitmMgr,
		Terminal:       terminals,
		Arena:          &arena.Service{Repo: &sqlite.BattleRepo{DB: a.db}, Bench: &sqlite.BattleRepo{DB: a.db}, Clock: clk, NewID: management.NewID, Canonical: resolver.CanonicalName},
		Injections:     injections,
		MCPToken:       mcpToken(cfg.APIKeySecret),
		LocalPort:      portOf(cfg.Addr),
		TranslatorDir:  filepath.Join(cfg.DataDir, "translator"),
		Catalog:        a.cat,
		AdminToken:     cfg.AdminToken,
		StopWord:       run.Stop,
		PublicURL:      cmp.Or(os.Getenv("PUBLIC_URL"), os.Getenv("BASE_URL"), os.Getenv("NEXT_PUBLIC_BASE_URL")),
		Logger:         log,
	}

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		mitmMgr.Cleanup()
		terminals.CloseAll()
		tunnels.StopAll(shutdownCtx)
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	log.Info("9FlowGo listening", "addr", cfg.Addr, "data", cfg.DataDir, "providers", len(a.cat.List()))
	go tunnels.RunWatchdog(ctx)
	go modelCat.Run(ctx)
	pinger := &autoping.Service{Settings: a.settings, Connections: a.conns, Accounts: chat, Quota: func(ctx context.Context, id string) (map[string]any, error) { return chat.AccountQuota(ctx, id, false) },
		Clock: clk, Logger: log}
	go pinger.Run(ctx)
	go func() { // after the first requests, like the original
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
			mitmMgr.AutoStart(context.WithoutCancel(ctx), firstActiveKey(a.keys, clk))
		}
	}()
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		fail(log, "server", err)
	}
	if err := run.write(cfg.DataDir); err != nil {
		log.Warn("9flow-go uninstall will not find this gateway", "err", err)
	}
	defer run.remove(cfg.DataDir)
	if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fail(log, "server", err)
	}
	<-shutdownDone
	if restart.Load() {
		a.db.Close()
		run.remove(cfg.DataDir) // exec runs no defers
		log.Info("restarting into the updated binary")
		if err := reexec(); err != nil {
			fail(log, "restart", err)
		}
	}
}

// homeRelative shortens a path in the home directory to ~/...
func homeRelative(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "/" {
		if rest, ok := strings.CutPrefix(p, home+string(filepath.Separator)); ok {
			return "~" + string(filepath.Separator) + rest
		}
	}
	return p
}

func inContainer() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

// localTools installs the coding tools. Their folder joins our PATH, last, so
// that the status, Devin's provider and the Terminal page find them at once.
func localTools(dataDir string) httpadapter.Toolbox {
	home, err := os.UserHomeDir()
	if err != nil || inContainer() {
		return nil
	}
	m := toolbox.New(home, filepath.Join(dataDir, "tools"))
	if dirs := filepath.SplitList(os.Getenv("PATH")); !slices.Contains(dirs, m.BinDir) {
		_ = os.Setenv("PATH", strings.Join(append(dirs, m.BinDir), string(os.PathListSeparator)))
	}
	return m
}

// localOdysseus installs and runs Odysseus next to 9FlowGo. In a container it
// would be gone with the container, so there it is left to its own image.
func localOdysseus(dataDir string) odysseus.Local {
	home, err := os.UserHomeDir()
	if err != nil || inContainer() {
		return nil
	}
	l := &odysseusadapter.Local{Home: home, Data: filepath.Join(dataDir, "odysseus")}
	if err := l.Recover(); err != nil {
		slog.Warn("an update of Odysseus was cut off and could not be undone", "error", err)
	}
	return l
}

// cliEnv resolves where CLI tools keep their configs (the server user's home).
func cliEnv() clitools.Env {
	home, _ := os.UserHomeDir()
	return clitools.Env{Home: home, XDGConfigHome: os.Getenv("XDG_CONFIG_HOME"), GOOS: runtime.GOOS,
		AppData: os.Getenv("APPDATA"), LocalAppData: os.Getenv("LOCALAPPDATA"),
		HermesRoot: os.Getenv("HERMES_HOME")}
}

// firstActiveKey returns the first usable gateway API key, written into a CLI
// config when the dashboard did not pick one (never a placeholder key).
func firstActiveKey(keys *sqlite.APIKeyRepo, clk port.Clock) clitools.KeySource {
	return func(ctx context.Context) string {
		ks, err := keys.List(ctx)
		if err != nil {
			return ""
		}
		now := clk.Now()
		for _, k := range ks {
			if k.Active && (k.ExpiresAt == nil || k.ExpiresAt.After(now)) {
				return k.Key
			}
		}
		return ""
	}
}

// portOf returns the TCP port of a listen address (default 20128).
func portOf(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 20128
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		return 20128
	}
	return n
}

// loadJWTSecret returns JWT_SECRET, or a random secret persisted (0600) in
// DATA_DIR/jwt-secret so sessions survive restarts.
func loadJWTSecret(dataDir string) ([]byte, error) {
	if v := os.Getenv("JWT_SECRET"); v != "" {
		if len(v) < 16 {
			return nil, errors.New("JWT_SECRET must be at least 16 characters")
		}
		return []byte(v), nil
	}
	secret, err := savedSecret(dataDir, "jwt-secret")
	return []byte(secret), err
}

// savedSecret returns the secret kept in DATA_DIR/name (0600). The first run
// makes a random one.
func savedSecret(dataDir, name string) (string, error) {
	path := filepath.Join(dataDir, name)
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err // there but unreadable: do not replace it
	}
	if s := strings.TrimSpace(string(b)); len(s) >= 32 {
		return s, nil
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(buf)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", err
	}
	return secret, os.WriteFile(path, []byte(secret), 0o600)
}

// splitModel splits "provider/model" and resolves a provider alias.
func splitModel(cat interface {
	Lookup(string) (catalog.Provider, bool)
}, model string) (provider, id string) {
	provider, id, ok := strings.Cut(model, "/")
	if !ok {
		return "", model
	}
	if p, found := cat.Lookup(provider); found {
		provider = p.ID
	}
	return provider, id
}
