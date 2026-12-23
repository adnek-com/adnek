// Command adnek is the adnek server (all roles in one binary) and its admin CLI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/app"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/config"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `adnek - open-source web analytics

Usage:
  adnek serve [--roles=all|collector,worker,api,mcp,web]
  adnek mcp --stdio   (MCP over stdin/stdout for a local AI client; the caller is the API token in ADNEK_TOKEN)
  adnek migrate
  adnek bootstrap --admin-email EMAIL [--name NAME] [--org NAME --site NAME --domain DOMAIN [--timezone TZ] [--currency EUR]] [--with-token]
  adnek bootstrap --org NAME --site NAME --domain DOMAIN [--timezone TZ] [--currency EUR]   (no user: prints a service token)
  adnek token create --org-id N --name NAME [--scopes stats:read,...] [--expires 90d|never] [--service-account NAME] [--role admin] [--site-ids 1,2]
  adnek user create --email EMAIL --org-id N [--role viewer] [--name NAME]
  adnek user reset-password --email EMAIL
  adnek user verify-email --email EMAIL
  adnek user instance-admin --email EMAIL --grant|--revoke
  adnek openapi [--out FILE]
  adnek version | --version
  adnek healthcheck   (GET /readyz on ADNEK_HTTP_ADDR; exit 0 when ready)
  adnek repair-sessions --from YYYY-MM-DD [--to YYYY-MM-DD]   (rebuild visit rows of closed UTC days, recompute their rollups)
  adnek dead-letters [--show] [--replay|--purge]   (queue messages that failed alone; needs ADNEK_NATS_URL)
  adnek audit verify [--org N]   (check the audit log hash chains; prints each head, exit 1 at a break)
  adnek secrets rotate   (re-seal stored secrets with ADNEK_SECRET_KEY; old ones open with ADNEK_SECRET_KEY_PREVIOUS)
  adnek geoip download [--out FILE] [--url URL]   (DB-IP City Lite, CC BY 4.0: this month's file, else last month's)

Configuration is read from ADNEK_* environment variables (see .env.example).

` + clientUsage

// errUsage marks command-line mistakes (exit code 2).
var errUsage = errors.New("usage")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	switch {
	case err == nil:
	case errors.Is(err, errHelpShown):
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(os.Stderr, usage)
	case errors.Is(err, errUsage):
		fmt.Fprintf(os.Stderr, "adnek: %v\n\n%s", err, usage)
		os.Exit(2)
	default:
		fmt.Fprintf(os.Stderr, "adnek: %v\n", err)
		var ec interface{ ExitCode() int }
		if errors.As(err, &ec) {
			os.Exit(ec.ExitCode())
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	// Admin commands (bootstrap, token, user, secrets) act on the database directly: system scope, every org
	// (row-level security). serve scopes each request itself.
	if len(args) == 0 {
		return fmt.Errorf("%w: missing command", errUsage)
	}
	switch cmd, rest := args[0], args[1:]; cmd {
	case "serve":
		return serve(ctx, rest, stderr)
	case "mcp":
		return mcpCmd(ctx, rest, stderr)
	case "migrate":
		return migrate(ctx, rest, stdout, stderr)
	case "bootstrap":
		return bootstrap(authz.System(ctx), rest, stdout, stderr)
	case "token":
		return tokenCreate(authz.System(ctx), rest, stdout, stderr)
	case "user":
		return userCmd(authz.System(ctx), rest, stdout, stderr)
	case "openapi":
		return openapi(rest, stdout, stderr)
	case "version", "--version", "-v":
		_, err := fmt.Fprintln(stdout, version)
		return err
	case "healthcheck":
		return healthcheck(ctx, rest)
	case "login":
		return login(ctx, rest, stdout, stderr)
	case "logout":
		return logout(rest, stdout, stderr)
	case "sites":
		return sitesCmd(ctx, rest, stdout, stderr)
	case "query":
		return queryCmd(ctx, rest, stdout, stderr)
	case "export":
		return exportCmd(ctx, rest, stdout, stderr)
	case "goals":
		return goalsCmd(ctx, rest, stdout, stderr)
	case "annotate":
		return annotateCmd(ctx, rest, stdout, stderr)
	case "realtime":
		return realtimeCmd(ctx, rest, stdout, stderr)
	case "import-logs":
		return importLogsCmd(ctx, rest, stdout, stderr)
	case "repair-sessions":
		return repairSessions(ctx, rest, stdout, stderr)
	case "dead-letters":
		return deadLetters(ctx, rest, stdout, stderr)
	case "secrets":
		return secretsCmd(authz.System(ctx), rest, stdout, stderr)
	case "audit":
		return auditCmd(authz.System(ctx), rest, stdout, stderr)
	case "geoip":
		return geoipCmd(ctx, rest, stdout, stderr)
	case "help", "-h", "--help":
		return flag.ErrHelp
	default:
		return fmt.Errorf("%w: unknown command %q", errUsage, cmd)
	}
}

// parse parses flags and rejects positional arguments.
func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, fs.Arg(0))
	}
	return nil
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("adnek "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func serve(ctx context.Context, args []string, stderr io.Writer) error {
	fs := newFlags("serve", stderr)
	roles := fs.String("roles", "", "comma-separated roles, overrides ADNEK_ROLES")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *roles != "" {
		if err := os.Setenv("ADNEK_ROLES", *roles); err != nil {
			return err
		}
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return app.Run(ctx, cfg, version)
}

// mcpCmd serves MCP over stdio (user-management §7.10): database access from the ADNEK_* configuration, the caller from
// ADNEK_TOKEN (a personal or service token), never an implicit admin.
func mcpCmd(ctx context.Context, args []string, stderr io.Writer) error {
	fs := newFlags("mcp", stderr)
	stdio := fs.Bool("stdio", false, "serve MCP on stdin/stdout")
	if err := parse(fs, args); err != nil {
		return err
	}
	if !*stdio {
		return fmt.Errorf("%w: adnek mcp needs --stdio (over HTTP, adnek serve answers /mcp)", errUsage)
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return app.RunMCPStdio(ctx, cfg, version, os.Getenv("ADNEK_TOKEN"))
}

func migrate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if err := parse(newFlags("migrate", stderr), args); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := app.Migrate(ctx, cfg); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "migrations applied")
	return err
}

func openapi(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("openapi", stderr)
	out := fs.String("out", "", "write to FILE instead of stdout")
	if err := parse(fs, args); err != nil {
		return err
	}
	spec, err := api.OpenAPISpec(version)
	if err != nil {
		return err
	}
	spec = append(spec, '\n')
	if *out == "" {
		_, err = stdout.Write(spec)
		return err
	}
	// The spec is a public, committed file: normal repo permissions.
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil { //nolint:gosec // see above
		return err
	}
	return os.WriteFile(*out, spec, 0o644) //nolint:gosec // see above
}
