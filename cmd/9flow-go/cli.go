package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/keyzerra/9FlowGo/internal/adapter/inbound/cli"
	"github.com/keyzerra/9FlowGo/internal/adapter/inbound/tray"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/configfs"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/sqlite"
	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/toolbox"
	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

// runCLI dispatches the client-side subcommands (no database needed except
// for tray, which runs the gateway). No command at all is the start menu.
func runCLI(cfg config, log *slog.Logger, cmd string, args []string) error {
	svc := &clitools.Service{Env: cliEnv(), Files: configfs.Files{}, OMPCredential: sqlite.UpsertOMPCredential}
	local := localURL(cfg.Addr)
	switch cmd {
	case "connect":
		return cli.Connect(args, svc, os.Stdout)
	case "show":
		return cli.Show(args, svc, os.Stdout)
	case "xai":
		if len(args) == 0 || args[0] != "video" {
			return fmt.Errorf("usage: 9flow-go xai video --prompt \"...\" (try: 9flow-go xai video --help)")
		}
		return cli.XAIVideo(args[1:], os.Stdout)
	case "menu":
		fs := flag.NewFlagSet("menu", flag.ContinueOnError)
		fs.Usage = func() {
			fmt.Print("usage: 9flow-go menu [options]\n\nThe terminal menus of a running 9FlowGo.\n\nOptions:\n")
			fs.SetOutput(os.Stdout)
			fs.PrintDefaults()
		}
		server := fs.String("server", local, "9FlowGo URL")
		password := fs.String("password", os.Getenv("ROUTER_PASSWORD"), "dashboard password (prompted if empty)")
		token := fs.String("admin-token", cfg.AdminToken, "ADMIN_TOKEN instead of the password")
		if err := fs.Parse(args); err != nil {
			return err
		}
		c, err := cli.NewClient(*server, *token)
		if err != nil {
			return err
		}
		ui := cli.NewUI()
		if err := c.SignIn(ui, *password); errors.Is(err, cli.ErrBack) {
			return nil
		} else if err != nil {
			return fmt.Errorf("%s: %w", c.Base, err)
		}
		var uninstall func() (bool, error)
		if r, ok := readRunFile(cfg.DataDir); ok && localURL(r.Addr) == c.Base {
			uninstall = func() (bool, error) {
				u, err := newUninstaller(cfg, ui, svc)
				if err != nil {
					return false, err
				}
				err = u.run()
				return u.gone, err
			}
		}
		err = cli.Menu(ui, c, svc, terminalTools(cfg.DataDir), "exit", tray.OpenBrowser, uninstall)
		var gone *cli.Gone
		if errors.As(err, &gone) {
			return gone.Err
		}
		return err
	case "tools":
		box := terminalTools(cfg.DataDir)
		if box == nil {
			return errors.New("tools cannot be installed in a container: they would be gone with it")
		}
		if len(args) > 0 || !cli.Interactive() {
			return cli.Tools(args, box, svc, os.Stdin, os.Stdout, cli.Interactive())
		}
		ui := cli.NewUI()
		stop := make(chan os.Signal, 1) // Ctrl+C during an installation
		signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		go func() {
			<-stop
			ui.Restore()
			fmt.Println()
			os.Exit(130)
		}()
		return cli.ToolsMenu(ui, box, svc, "exit")
	case "doctor":
		return runDoctor(cfg, svc, args)
	case "uninstall":
		return runUninstall(cfg, svc, args)
	case "":
		return launch(cfg, svc)
	case "tray":
		if !tray.Supported {
			return tray.Run("", nil)
		}
		if moved, err := leaveOwnWindow(); moved || err != nil {
			return err
		}
		signal.Ignore(syscall.SIGHUP) // closing the terminal does not end the tray
		return tray.Run(local, func(ctx context.Context) { serveCtx(ctx, cfg, log) })
	case "autostart":
		a, err := tray.NewAutostart()
		if err != nil {
			return err
		}
		sub := "status"
		if len(args) > 0 {
			sub = args[0]
		}
		switch sub {
		case "enable":
			if err := a.Enable(); err != nil {
				return err
			}
			fmt.Println("autostart enabled:", a.Path())
		case "disable":
			if err := a.Disable(); err != nil {
				return err
			}
			fmt.Println("autostart disabled")
		case "status":
			fmt.Printf("autostart enabled: %v (%s)\n", a.Enabled(), a.Path())
		default:
			return fmt.Errorf("usage: 9flow-go autostart enable|disable|status")
		}
	}
	return nil
}

// terminalTools installs the coding tools from the terminal, into the same
// place as the dashboard does.
func terminalTools(dataDir string) *toolbox.Manager {
	m, _ := localTools(dataDir).(*toolbox.Manager)
	return m
}
