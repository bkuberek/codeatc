// Command atc-tower is the CodeATC server.
//
//	atc-tower serve                      run the console; configuration comes from the environment and a secrets file
//	atc-tower setup local|console ...    install and start the console's user service (and atcd's, for local)
//	atc-tower teardown [--purge]         stop and remove them
//	atc-tower db copy --from SOURCE --to DEST
//	atc-tower demo [--listen ADDR] [--dir DIR] [--seed N] [--zone ZONE] [--keep]
//	atc-tower version                    print the version
//
// serve takes no flags (deployment.md, "Commands and defaults"): the service unit runs exactly
// "atc-tower serve" with the environment its wrapper loads. The exit status is 0 after a requested stop, 2 when
// the command line or the environment is wrong, and 1 for every other fatal error.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/bkuberek/codeatc/internal/compat"
	"github.com/bkuberek/codeatc/internal/processguard"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/checkouts"
	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/files"
	"github.com/bkuberek/codeatc/internal/console/logins"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/metrics"
	"github.com/bkuberek/codeatc/internal/console/notifications"
	"github.com/bkuberek/codeatc/internal/console/requests"
	"github.com/bkuberek/codeatc/internal/console/schedules"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/console/webui"
	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/demo/actor"
	"github.com/bkuberek/codeatc/internal/setup"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/version"
)

// The exit statuses of the process.
const (
	exitOK    = 0
	exitFatal = 1
	exitUsage = 2
)

const usage = `usage: atc-tower serve | version | db copy --from SOURCE --to DEST
       atc-tower demo [--listen ADDR] [--dir DIR] [--seed N] [--zone ZONE] [--keep] [--verbose]
       atc-tower setup local [--listen ADDR] [--data-dir DIR] [--database-url URL] [--time-zone ZONE]
                               [--machine NAME] [--new-token]
       atc-tower setup console [--base-url URL] [--access tailscale|local|proxy-header] [--owner-login LOGIN] [--listen ADDR]
                               [--data-dir DIR] [--database-url URL] [--time-zone ZONE] [--machine NAME]
                               [--new-token]
       atc-tower teardown [--purge]

setup local installs the console and atcd on this machine as user services (systemd on Linux, launchd on macOS):
it writes ~/.config/atc-tower/secrets with a new owner token's digest, prepares the database, starts the console,
runs atcd setup, and prints the owner token once and the address to sign in at. Run again, it repairs what is
missing and changes nothing that works; --new-token makes a new owner token. setup console installs the console
half of a fleet and, with --base-url, prints a join string for the first machine (--machine, the short host name
by default); without it, the console takes its address from each request and the Machines page makes join strings.
teardown stops and removes the services; --purge also removes the env files and the console's and atcd's files,
and never drops a Postgres database.

demo runs a product demo (docs/specs/demo.md): a console on a throwaway SQLite database at
http://codeatc.localhost:18741, six invented machines and fake agents acting out a scripted story, all under one
directory (default atc-demo in the temporary directory) that it removes when it stops. It prints the owner token.

db copy copies the console's database to another backend, or to another database of the same backend, with the
console stopped. Each end is a postgres:// URL or sqlite:///absolute/path, given as secrets (ATC_TOWER_DATABASE_URL
in the secrets file), env:NAME (the variable NAME), - (the first line of standard input), or the URL itself when it
holds no password. A URL with a password is refused, because every user of the machine can read the command line.
--from and --to name different ends. The destination must hold no row.
Copy notification-keys.json separately with mode 0600 to restore encrypted notification credentials.

serve reads nonsecret settings from the environment and secrets directly from a private file:
  ATC_TOWER_SECRETS_FILE     regular file owned by the console user, mode 0600
                                (default ~/.config/atc-tower/secrets)
  The file holds KEY='value' lines for the database URL and owner-token hash below.
  Environment secrets are supported for one release with a startup warning.
  ATC_TOWER_MODE              fleet or local; picks the defaults below (default fleet)
  ATC_TOWER_DATABASE_URL      a postgres:// URL, or sqlite:///absolute/path (default: SQLite in
                                atc-tower.db of ATC_TOWER_DATA_DIR)
  ATC_TOWER_OWNER_TOKEN_HASH  SHA-256 of the owner token, in hexadecimal (required)
  ATC_TOWER_ACCESS            tailscale, local, or proxy-header: who may use the console (default tailscale in
                                fleet mode, local in local mode)
  ATC_TOWER_PROXY_IDENTITY_HEADER    proxy-header: authenticated X- header name
  ATC_TOWER_PROXY_TRUSTED_ADDRESSES  proxy-header: comma-separated trusted loopback IPs
  ATC_TOWER_OWNER_LOGIN       the owner's login: required with tailscale and proxy-header
                                access; the OS user by default with local access
  ATC_TOWER_BASE_URL          the console's public URL (optional): unset with tailscale access, each
                                request's Host and X-Forwarded-Proto give it; with local access
                                http://` + console.DefaultLocalHost + `: and the listen port; proxy-header needs explicit HTTPS
  ATC_TOWER_LISTEN            loopback address to listen on (default ` + console.DefaultListen + `)
  ATC_TOWER_DATA_DIR          the directory of the console's files (default ~/.local/share/atc-tower)
  ATC_TOWER_TIME_ZONE         an IANA zone stored on the first start only (optional; default: the
                                machine's zone, or America/New_York for a database with daily
                                rollups from before phase A); later, change it in Settings
`

func main() {
	// The demo's fake agents are links to this binary under names of their own (demo.md, "Agent actors").
	if actor.Is(os.Args[0]) {
		os.Exit(actor.Main(os.Args[0], os.Args[1:]))
	}
	if err := processguard.Harden(); err != nil {
		fmt.Fprintf(os.Stderr, "atc-tower: %v\n", err)
		os.Exit(exitFatal)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run is main with its inputs passed in, so that a test can run every path of it. The options adjust the console
// the way a test needs and the process never passes any.
func run(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer, opts ...console.Option) int {
	getenv = compat.Wrap(getenv, stderr, "atc-tower")
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	// The old directories move only once a command has read its command line and starts its work: never for a
	// version, a help, or a command line that is refused (deployment.md, "Old directories").
	migrate := func() error {
		if err := moveOldDirs(getenv, stderr); err != nil {
			fmt.Fprintf(stderr, "atc-tower: %v\n", err)
			return err
		}
		return nil
	}
	switch args[0] {
	case "version", "-version", "--version":
		fmt.Fprintln(stdout, version.String("atc-tower"))
		return exitOK
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	case "db":
		return dbCommand(ctx, args[1:], getenv, stdin, stdout, stderr, migrate)
	case "demo":
		return demoCommand(ctx, args[1:], stdout, stderr)
	case "setup":
		return setupCommand(ctx, args[1:], stdout, stderr, migrate)
	case "teardown":
		return teardownCommand(ctx, args[1:], stdout, stderr, migrate)
	case "serve":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "atc-tower: serve takes no arguments: it reads its configuration from the environment")
			return exitUsage
		}
		return serve(ctx, getenv, stderr, opts, migrate)
	}
	fmt.Fprintf(stderr, "atc-tower: unknown command %q\n\n%s", args[0], usage)
	return exitUsage
}

// moveOldDirs moves the console's directories from before the rename to CodeATC to their new paths, leaving a link
// at each old one (deployment.md, "Old directories"): its configuration directory, and its data directory unless
// ATC_TOWER_DATA_DIR names another. Without HOME there is nothing to move.
func moveOldDirs(getenv func(string) string, stderr io.Writer) error {
	home := getenv("HOME")
	if home == "" {
		return nil
	}
	dirs := []compat.Dir{compat.ConsoleConfigDir(home)}
	if getenv(console.EnvDataDir) == "" {
		dirs = append(dirs, compat.ConsoleDataDir(home))
	}
	return compat.MoveAll(func(msg string) { fmt.Fprintf(stderr, "atc-tower: %s\n", msg) }, dirs...)
}

// serve runs the console until ctx ends. Its errors are written to stderr and never hold a secret: the
// configuration errors name the variable and not its value.
func serve(ctx context.Context, getenv func(string) string, stderr io.Writer, opts []console.Option, migrate func() error) int {
	if _, err := console.LoadStartupConfig(getenv); err != nil {
		fmt.Fprintf(stderr, "atc-tower: %v\n", err)
		return exitUsage
	}
	if migrate() != nil {
		return exitFatal
	}
	// Read again after the move: the default SQLite file is found in the data directory, which may have just moved.
	cfg, err := console.LoadStartupConfig(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "atc-tower: %v\n", err)
		return exitUsage
	}
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	// The features that add routes to the console: usage (metrics.md), the terminal relay with the owner's
	// launch, stop and worktree routes (terminal.md), messaging (messaging.md), coordinators (coordinators.md),
	// which launch and stop through the terminal module, and the web UI, which takes the home page (console-api.md,
	// "Web UI"). Owner requests (owner-requests.md) keep their files through messaging. Schedules (schedules.md) act
	// through the terminal, messaging and coordinators modules.
	term := terminal.New()
	msgs := messaging.New()
	clones := checkouts.New()
	workModule := work.New()
	coord := coordinators.New(term, coordinators.WithClones(clones), coordinators.WithWork(workModule))
	modules := console.WithModules(notifications.New(), metrics.New(), term, msgs, coord, requests.New(msgs), schedules.New(msgs, term, coord), workModule, files.New(), logins.New(), clones, webui.New())
	err = console.Serve(ctx, cfg, append([]console.Option{console.WithLogger(logger), modules}, opts...)...)
	switch {
	case err == nil, ctx.Err() != nil && errors.Is(err, ctx.Err()):
		return exitOK
	case errors.Is(err, console.ErrConfig):
		fmt.Fprintf(stderr, "atc-tower: %v\n", err)
		return exitUsage
	}
	fmt.Fprintf(stderr, "atc-tower: %v\n", err)
	return exitFatal
}

// dbCommand runs `atc-tower db copy --from SOURCE --to DEST` (deployment.md, "The other commands"). Each end names
// where its URL comes from, so that no password has to be on the command line, and it never prints a URL.
func dbCommand(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer, migrate func() error) int {
	fs := flag.NewFlagSet("atc-tower db copy", flag.ContinueOnError)
	from := fs.String("from", "", "the source: secrets, env:NAME, - (the first line of standard input), or a URL without a password")
	to := fs.String("to", "", "the destination: secrets, env:NAME, - (the first line of standard input), or a URL without a password")
	const synopsis = "atc-tower db copy --from SOURCE --to DEST"
	if len(args) > 0 && (args[0] == "-h" || args[0] == "-help" || args[0] == "--help") {
		fmt.Fprint(stdout, setup.FlagUsage(fs, synopsis))
		return exitOK
	}
	if len(args) == 0 || args[0] != "copy" {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if code, done := setup.ParseFlags(fs, synopsis, args[1:], stdout, stderr); done {
		return code
	}
	if fs.NArg() > 0 || *from == "" || *to == "" {
		fmt.Fprintln(stderr, "atc-tower: db copy needs --from SOURCE and --to DEST, and nothing else")
		return exitUsage
	}
	if *from == dbFromStdin && *to == dbFromStdin {
		fmt.Fprintln(stderr, "atc-tower: db copy: only one of --from and --to can read standard input")
		return exitUsage
	}
	if *from == *to {
		fmt.Fprintln(stderr, "atc-tower: db copy: --from and --to name the same database")
		return exitUsage
	}
	ends := []*dbEnd{{flag: "--from", value: *from}, {flag: "--to", value: *to}}
	for _, end := range ends {
		if err := end.resolve(getenv, stdin); err != nil {
			fmt.Fprintf(stderr, "atc-tower: db copy: %v\n", err)
			return exitUsage
		}
	}
	if migrate() != nil {
		return exitFatal
	}
	// The secrets file is read after the move, which may have just brought it from the old configuration directory.
	for _, end := range ends {
		if err := end.resolveSecrets(getenv); err != nil {
			fmt.Fprintf(stderr, "atc-tower: db copy: %v\n", err)
			return exitUsage
		}
	}
	src, err := store.Open(ctx, ends[0].url)
	if err != nil {
		fmt.Fprintf(stderr, "atc-tower: db copy: the source: %v\n", err)
		return exitFatal
	}
	defer src.Close()
	dst, err := store.Open(ctx, ends[1].url)
	if err != nil {
		fmt.Fprintf(stderr, "atc-tower: db copy: the destination: %v\n", err)
		return exitFatal
	}
	defer dst.Close()
	counts, err := store.Copy(ctx, src, dst)
	if err != nil {
		fmt.Fprintf(stderr, "atc-tower: db copy: %v; nothing was copied\n", err)
		return exitFatal
	}
	var total int64
	for _, table := range slices.Sorted(maps.Keys(counts)) {
		fmt.Fprintf(stdout, "%-24s %d\n", table, counts[table])
		total += counts[table]
	}
	fmt.Fprintf(stdout, "copied %d rows from %s to %s\n", total, src.Backend(), dst.Backend())
	return exitOK
}
