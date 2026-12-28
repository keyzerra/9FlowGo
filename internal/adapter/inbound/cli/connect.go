package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/clitools"
)

const connectHelp = `usage: 9flow-go connect <server-url> [options]

Point CLI tools on THIS machine at a 9FlowGo server (local or remote).
No server is started here.

  9flow-go connect http://<server-host>:20128 --tools claude,codex --model cc/claude-sonnet-5-6

Options:
  --tools <list>        comma-separated tool ids or "all" (default: claude)
  --password <pw>       dashboard password (or env ROUTER_PASSWORD; prompted if omitted)
  --admin-token <tok>   use ADMIN_TOKEN instead of the password (or env ADMIN_TOKEN)
  --api-key <key>       use this gateway key, skip login and key creation
  --key-name <name>     name of the key created for this machine (default: cli-<hostname>)
  --model <model>       model written into the tools (provider/model or combo)
  --print-env           also print OpenAI-compatible env vars
  --reset               remove the router settings from the selected tools and exit

Without --api-key a new gateway key is created (the full key is shown only at
creation, so an existing one cannot be reused); older keys with the same name
are listed so they can be revoked from the dashboard.
`

func parseTools(list string) ([]string, error) {
	ids := clitools.IDs()
	if strings.TrimSpace(list) == "" {
		return []string{"claude"}, nil
	}
	if list == "all" {
		return ids, nil
	}
	known := map[string]bool{}
	for _, id := range ids {
		known[id] = true
	}
	var out []string
	for _, t := range strings.Split(list, ",") {
		t = strings.TrimSpace(strings.ToLower(t))
		if t == "" {
			continue
		}
		if !known[t] {
			return nil, fmt.Errorf("unknown tool %q (supported: %s)", t, strings.Join(ids, ", "))
		}
		out = append(out, t)
	}
	return out, nil
}

// toolParams points a tool at the gateway. Claude Code has no model of its own,
// only one for each of its tiers: all of them get the one that was chosen.
func toolParams(id, base, key, model string) clitools.Params {
	p := clitools.Params{BaseURL: base, APIKey: key, Model: model}
	if id == "claude" && model != "" {
		p.ModelMap = map[string]string{"opus": model, "sonnet": model, "haiku": model, "fable": model}
	}
	return p
}

// Connect implements `9flow-go connect`.
func Connect(args []string, svc *clitools.Service, stdout io.Writer) error {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(stdout, connectHelp) }
	host, _ := os.Hostname()
	tools := fs.String("tools", "", "")
	password := fs.String("password", os.Getenv("ROUTER_PASSWORD"), "")
	token := fs.String("admin-token", os.Getenv("ADMIN_TOKEN"), "")
	apiKey := fs.String("api-key", "", "")
	keyName := fs.String("key-name", truncate("cli-"+host, 64), "")
	model := fs.String("model", "", "")
	printEnv := fs.Bool("print-env", false, "")
	reset := fs.Bool("reset", false, "")
	// Allow the URL before or after the flags.
	var server string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		server, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if server == "" && fs.NArg() > 0 {
		server = fs.Arg(0)
	}
	ids, err := parseTools(*tools)
	if err != nil {
		return err
	}
	if *reset {
		for _, id := range ids {
			if _, err := svc.Reset(id); err != nil {
				fmt.Fprintf(stdout, "✗ %s: %v\n", id, err)
				continue
			}
			fmt.Fprintf(stdout, "✓ %s: router settings removed\n", id)
		}
		return nil
	}
	if server == "" {
		fs.Usage()
		return fmt.Errorf("missing server URL")
	}
	c, err := NewClient(server, *token)
	if err != nil {
		return err
	}
	key := strings.TrimSpace(*apiKey)
	if key == "" {
		if err := c.SignIn(NewUI(), *password); err != nil {
			return fmt.Errorf("login: %w", err)
		}
		var existing struct{ Keys []struct{ ID, Name string } }
		_ = c.Do("GET", "/api/keys", nil, &existing)
		var created struct{ Key string }
		if err := c.Do("POST", "/api/keys", map[string]any{"name": *keyName}, &created); err != nil {
			return fmt.Errorf("create API key: %w", err)
		}
		key = created.Key
		fmt.Fprintf(stdout, "API key %q created: %s\n", *keyName, mask(key))
		for _, k := range existing.Keys {
			if k.Name == *keyName {
				fmt.Fprintf(stdout, "  note: an older key with the same name exists (id %s); revoke it in the dashboard if unused\n", k.ID)
			}
		}
	}
	base := c.Base + "/v1"
	ctx := context.Background()
	failed := 0
	for _, id := range ids {
		st, err := svc.Apply(ctx, id, toolParams(id, base, key, *model))
		if err != nil {
			failed++
			fmt.Fprintf(stdout, "✗ %s: %v\n", id, err)
			continue
		}
		fmt.Fprintf(stdout, "✓ %s → %s (%s)\n", st.Name, base, st.ConfigPath)
	}
	if *printEnv {
		fmt.Fprintf(stdout, "\nexport OPENAI_BASE_URL=%s\nexport OPENAI_API_KEY=%s\n", base, key)
		if *model != "" {
			fmt.Fprintf(stdout, "export OPENAI_MODEL=%s\n", *model)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d tool(s) failed", failed)
	}
	return nil
}

const showHelp = `usage: 9flow-go show [tool...] [--tools a,b] [--json]

Show the router settings each CLI tool on THIS machine is using (base URL,
masked key, model). Reads local files only.
`

// Show implements `9flow-go show`.
func Show(args []string, svc *clitools.Service, stdout io.Writer) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(stdout, showHelp) }
	tools := fs.String("tools", "", "")
	asJSON := fs.Bool("json", false, "")
	var names []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		names = append(names, fs.Arg(0))
		args = fs.Args()[1:]
	}
	list := strings.Join(append(names, splitNonEmpty(*tools)...), ",")
	var sts []clitools.Status
	if list == "" || list == "all" {
		sts = svc.All()
	} else {
		ids, err := parseTools(list)
		if err != nil {
			return err
		}
		for _, id := range ids {
			st, _ := svc.Status(id)
			sts = append(sts, st)
		}
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(sts)
	}
	for _, st := range sts {
		state := "not configured"
		if st.Configured {
			state = "configured"
		}
		fmt.Fprintf(stdout, "%-14s %-15s %s\n", st.ID, state, st.ConfigPath)
		if st.Configured {
			fmt.Fprintf(stdout, "  base URL: %s\n", st.BaseURL)
			if st.KeyHint != "" {
				fmt.Fprintf(stdout, "  API key:  %s\n", st.KeyHint)
			}
			if model := firstNonEmpty(st.Model, strings.Join(st.Models, ", ")); model != "" {
				fmt.Fprintf(stdout, "  model:    %s\n", model)
			}
		}
		if st.Error != "" {
			fmt.Fprintf(stdout, "  error:    %s\n", st.Error)
		}
	}
	return nil
}

func splitNonEmpty(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
