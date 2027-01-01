package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/compat"

	"github.com/bkuberek/codeatc/deploy"
	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/access"
	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/setup"
	"github.com/bkuberek/codeatc/internal/store"
)

// The kinds of `atc-tower setup` (deployment.md, "Setup and teardown").
const (
	setupLocal   = "local"
	setupConsole = "console"
)

const (
	// readyWithin is how long setup waits for the console's /healthz (step 6).
	readyWithin = 30 * time.Second
	// lockWait is how long setup waits for a console it stopped to let go of the SQLite file's lock (step 4).
	lockWait = 15 * time.Second
	// consoleSweep is how often the running console marks machines whose heartbeat is older than
	// protocol.MachineStaleAfter unreachable.
	consoleSweep = 5 * time.Second
	// envJoin is atcd's variable of the join string, which setup passes to `atcd setup` instead of an argument that
	// other processes can read.
	envJoin = "ATCD_JOIN"
)

// selfPath is the path atc-tower was started as, which its unit runs. Tests replace it.
var selfPath = func() (string, error) { return setup.Executable(os.Args[0]) }

// newHost is the machine setup and teardown install on. Tests replace it to choose the service manager.
var newHost = setup.NewHost

// livenessWindow is how long a running console takes to mark unreachable a machine whose atcd stopped: the stale
// interval and two of its sweeps. Tests shorten it.
var livenessWindow = protocol.MachineStaleAfter + 2*consoleSweep

// setupOptions are the flags of `atc-tower setup`.
type setupOptions struct {
	kind                                       string
	listen, dataDir, databaseURL, timeZone     string
	baseURL, accessName, ownerLogin            string
	proxyIdentityHeader, proxyTrustedAddresses string
	machine                                    string
	newToken                                   bool
	// given are the flags on the command line, by name.
	given map[string]bool
}

// said is a command line that ParseFlags answered itself (a help, or a flag it refused): the command ends with
// its status and says nothing more.
type said struct{ code int }

func (s *said) Error() string { return fmt.Sprintf("exit status %d", s.code) }

// setupSynopsis is the usage line of `atc-tower setup`.
const setupSynopsis = "atc-tower setup local [flags] | atc-tower setup console [flags]"

// parseSetup reads the command line of `atc-tower setup local|console`. Its errors exit with status 2; -h prints
// the usage and the flags and exits 0.
func parseSetup(args []string, stdout, stderr io.Writer) (setupOptions, error) {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "-help" || args[0] == "--help" || args[0] == "help") {
		_, _ = fmt.Fprintf(stdout, "usage: %s\n\nRun `atc-tower setup local -h` or `atc-tower setup console -h` for the flags of each.\n", setupSynopsis)
		return setupOptions{}, &said{code: setup.ExitOK}
	}
	if len(args) == 0 || (args[0] != setupLocal && args[0] != setupConsole) {
		return setupOptions{}, setup.Usagef("setup is `setup local` or `setup console`")
	}
	o := setupOptions{kind: args[0], given: map[string]bool{}}
	fs := flag.NewFlagSet("atc-tower setup "+o.kind, flag.ContinueOnError)
	fs.StringVar(&o.listen, "listen", console.DefaultListen, "the loopback address the console listens on")
	fs.StringVar(&o.dataDir, "data-dir", "", "the directory of the console's files")
	fs.StringVar(&o.databaseURL, "database-url", "", "a Postgres URL, or sqlite:///absolute/path")
	fs.StringVar(&o.timeZone, "time-zone", "", "the console's time zone, an IANA name")
	fs.StringVar(&o.machine, "machine", "", "the name of this machine (local) or of the first machine (console)")
	fs.BoolVar(&o.newToken, "new-token", false, "make a new owner token")
	if o.kind == setupConsole {
		fs.StringVar(&o.baseURL, "base-url", "", "the console's public address (default: taken from each request)")
		fs.StringVar(&o.accessName, "access", access.NameTailscale, "tailscale, local, or proxy-header")
		fs.StringVar(&o.proxyIdentityHeader, "proxy-identity-header", "", "the authenticated identity header")
		fs.StringVar(&o.proxyTrustedAddresses, "proxy-trusted-addresses", "", "comma-separated trusted loopback proxy IPs")
		fs.StringVar(&o.ownerLogin, "owner-login", "", "the owner's login")
	}
	if code, done := setup.ParseFlags(fs, "atc-tower setup "+o.kind+" [flags]", args[1:], stdout, stderr); done {
		return o, &said{code: code}
	}
	if fs.NArg() > 0 {
		return o, setup.Usagef("setup %s takes flags only, not %q", o.kind, fs.Arg(0))
	}
	fs.Visit(func(f *flag.Flag) { o.given[f.Name] = true })
	if o.timeZone != "" {
		if _, err := time.LoadLocation(o.timeZone); err != nil || o.timeZone == "Local" {
			return o, setup.Usagef("--time-zone is not an IANA zone name, such as Europe/Berlin")
		}
	}
	if o.machine == "" {
		host, err := os.Hostname()
		if err != nil {
			return o, setup.Failf("read the host name: %v", err)
		}
		o.machine = protocol.MachineNameOfHost(host)
		if !protocol.ValidMachineName(o.machine) {
			return o, setup.Usagef("the host name gives no machine name (a lowercase letter, then up to 31 letters, digits or hyphens): give one with --machine")
		}
	} else if !protocol.ValidMachineName(o.machine) {
		return o, setup.Usagef("--machine %q is no machine name: a lowercase letter, then up to 31 letters, digits or hyphens", o.machine)
	}
	if protocol.ReservedMachineName(o.machine) {
		return o, setup.Usagef("--machine %q: %s", o.machine, protocol.ReservedMachineNameMessage)
	}
	if o.dataDir != "" {
		abs, err := filepath.Abs(o.dataDir)
		if err != nil {
			return o, setup.Usagef("--data-dir is not a usable path")
		}
		o.dataDir = abs
	}
	return o, nil
}

// setupCommand is `atc-tower setup local|console`.
func setupCommand(ctx context.Context, args []string, stdout, stderr io.Writer, migrate func() error) int {
	o, err := parseSetup(args, stdout, stderr)
	var answered *said
	if errors.As(err, &answered) {
		return answered.code
	}
	if err == nil {
		if migrate() != nil {
			return setup.ExitFailure
		}
		err = runSetup(ctx, o, stdout, stderr)
	}
	if err != nil {
		var quiet *labdFailed
		if !errors.As(err, &quiet) {
			fmt.Fprintf(stderr, "atc-tower: setup: %v\n", err)
		}
		return setup.Code(err)
	}
	return setup.ExitOK
}

// labdFailed is an `atcd setup` that failed and said why itself.
type labdFailed struct{ status int }

func (e *labdFailed) Error() string { return fmt.Sprintf("atcd setup exited with status %d", e.status) }

// installer is one run of setup.
type installer struct {
	o              setupOptions
	host           *setup.Host
	stdout, stderr io.Writer
	self, atcd     string
	tools          map[string]string
	env            *setup.EnvFile
	secrets        *setup.EnvFile
	cfg            console.Config
	// token is the owner token this run made, shown once; empty when the existing files had a valid digest.
	token string
	// joinString is the join string this run made, for atcd or for the first machine.
	joinString string
}

// replaceOld stops and removes the service's unit that the setup of its old name wrote (deployment.md, "Old service
// units"), and says so; a hand-installed one stays, with a warning.
func replaceOld(ctx context.Context, host *setup.Host, s deploy.Service, stdout, stderr io.Writer) error {
	said, warning, err := host.ReplaceOld(ctx, s)
	switch {
	case err != nil:
		return err
	case warning:
		fmt.Fprintf(stderr, "atc-tower: warning: %s\n", said)
	case said != "":
		fmt.Fprintln(stdout, said)
	}
	return nil
}

// runSetup runs the steps of deployment.md, "atc-tower setup local", in order, each failure ending it.
func runSetup(ctx context.Context, o setupOptions, stdout, stderr io.Writer) (err error) {
	host, err := newHost()
	if err != nil {
		return err
	}
	in := &installer{o: o, host: host, stdout: stdout, stderr: stderr}
	// Every flag and the environment they make are checked before anything is written.
	if err := in.composeEnv(); err != nil {
		return err
	}
	tokenSaved := false
	// A token this run made is printed even when a later step fails, because its digest is written in step 3 and
	// a run that finishes the work makes no new one.
	defer func() {
		if in.token != "" && err != nil && tokenSaved {
			in.printToken()
		}
	}()
	if err := in.findTools(); err != nil {
		return err
	}
	if err := in.findBinaries(); err != nil {
		return err
	}
	if err := in.checkUnits(); err != nil {
		return err
	}
	// The console's unit from before the rename goes first: its console holds the SQLite file's lock.
	if err := replaceOld(ctx, host, deploy.Console, stdout, stderr); err != nil {
		return err
	}
	envNew := !in.env.Exists()
	secretsChanged, err := in.secrets.SaveForService(in.env.Path())
	if err != nil {
		return err
	}
	tokenSaved = true
	envChanged, err := in.env.Save()
	if err != nil {
		return err
	}
	labdJoins := false
	if o.kind == setupLocal {
		if labdJoins, err = labdMustJoin(); err != nil {
			return err
		}
	}
	if labdJoins || envNew {
		if err := in.prepareDatabase(ctx, labdJoins); err != nil {
			return err
		}
	}
	outcome, err := host.Install(ctx, setup.Unit{
		Service: deploy.Console, Binary: in.self, EnvFile: in.env.Path(),
		Path: setup.ServicePath(host.Home, in.tools["tmux"], in.tools["claude"], in.tools["codex"], in.self, in.atcd),
	}, envChanged || secretsChanged)
	if err != nil {
		return err
	}
	if err := in.waitReady(ctx); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s at %s\n", outcome.Says("the console"), in.address())
	if o.kind == setupLocal {
		if err := in.setupLabd(ctx); err != nil {
			return err
		}
	}
	in.report()
	return nil
}

// managedKeys are the variables of the console's env file that setup owns (deployment.md, Files).
var managedKeys = []string{
	console.EnvMode, console.EnvListen, console.EnvDataDir, console.EnvSecretsFile, console.EnvBaseURL, console.EnvAccess, console.EnvOwnerLogin,
	console.EnvProxyIdentityHeader, console.EnvProxyTrustedAddresses,
}

// composeEnv is step 3 without the write: it reads the env file, puts the flags over its values, fills in the
// defaults, makes the owner token when needed, and checks the result with the console's own rules.
func (in *installer) composeEnv() error {
	env, err := setup.ReadEnvFile(in.host.ConsoleEnvFile(), deploy.Console.Marker(), deploy.Console.Writer)
	if err != nil {
		return err
	}
	in.env = env
	old := env.Values()
	secretsPath := old[console.EnvSecretsFile]
	if secretsPath == "" {
		secretsPath = console.DefaultSecretsFile(in.host.Home)
	}
	if !filepath.IsAbs(secretsPath) {
		return setup.Usagef("%s must be an absolute path", console.EnvSecretsFile)
	}
	if _, err := os.Lstat(secretsPath); err == nil {
		if _, err := console.ReadSecretsFile(secretsPath); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return setup.Failf("inspect secrets file: %v", err)
	}
	secrets, err := setup.ReadEnvFile(secretsPath, deploy.Console.Marker(), deploy.Console.Writer)
	if err != nil {
		return err
	}
	in.secrets = secrets
	for key, value := range secrets.Values() {
		old[key] = value
	}
	values := map[string]string{console.EnvSecretsFile: secretsPath}
	pick := func(key, flagName, flagValue, fallback string) {
		switch {
		case in.o.given[flagName]:
			values[key] = flagValue
		case old[key] != "":
			values[key] = old[key]
		case fallback != "":
			values[key] = fallback
		}
	}
	values[console.EnvMode] = console.ModeLocal
	if in.o.kind == setupConsole {
		values[console.EnvMode] = console.ModeFleet
		pick(console.EnvBaseURL, "base-url", in.o.baseURL, "")
		pick(console.EnvAccess, "access", in.o.accessName, access.NameTailscale)
		pick(console.EnvOwnerLogin, "owner-login", in.o.ownerLogin, "")
		pick(console.EnvProxyIdentityHeader, "proxy-identity-header", in.o.proxyIdentityHeader, "")
		pick(console.EnvProxyTrustedAddresses, "proxy-trusted-addresses", in.o.proxyTrustedAddresses, "")
	}
	pick(console.EnvListen, "listen", in.o.listen, console.DefaultListen)
	pick(console.EnvDataDir, "data-dir", in.o.dataDir, filepath.Join(in.host.Home, ".local", "share", "atc-tower"))
	pick(console.EnvDatabaseURL, "database-url", in.o.databaseURL, "")

	hash := strings.ToLower(old[console.EnvOwnerTokenHash])
	if raw, err := hex.DecodeString(hash); err != nil || len(raw) != 32 || in.o.newToken {
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return setup.Failf("make the owner token: %v", err)
		}
		in.token = hex.EncodeToString(secret)
		hash = protocol.Digest(in.token)
	}
	values[console.EnvOwnerTokenHash] = hash

	// The console reads the whole file, so the check sees the owner's own lines too; of setup's environment it sees
	// only HOME and USER, which a service manager gives the console as well.
	merged := map[string]string{}
	for key, value := range old {
		merged[key] = value
	}
	for key, value := range values {
		merged[key] = value
	}
	cfg, err := console.LoadConfig(func(name string) string {
		if value, ok := merged[name]; ok {
			return value
		}
		if name == "HOME" || name == "USER" {
			return in.host.Getenv(name)
		}
		return ""
	})
	if err != nil {
		return setup.Usagef("the console would refuse this environment: %v", strings.TrimPrefix(err.Error(), console.ErrConfig.Error()+": "))
	}
	for _, warning := range cfg.Warnings {
		fmt.Fprintf(in.stderr, "atc-tower: setup: warning: %s\n", warning)
	}
	in.cfg = cfg
	for _, key := range []string{console.EnvDatabaseURL, console.EnvOwnerTokenHash} {
		if value, ok := values[key]; ok {
			if err := secrets.Set(key, value); err != nil {
				return err
			}
		} else {
			secrets.Unset(key)
		}
		env.Unset(key)
	}
	for _, key := range managedKeys {
		if value, ok := values[key]; ok {
			if err := env.Set(key, value); err != nil {
				return err
			}
		}
	}
	return nil
}

// findTools is step 1: tmux and one agent CLI at least, for a local install; a fleet's console runs neither.
func (in *installer) findTools() error {
	in.tools = in.host.FindTools(setup.AgentTools...)
	if in.o.kind != setupLocal {
		return nil
	}
	if in.tools["tmux"] == "" {
		return setup.Failf("tmux was not found on PATH or in the usual tool directories: install it, then run setup again")
	}
	switch {
	case in.tools["claude"] == "" && in.tools["codex"] == "":
		return setup.Failf("neither claude (Claude Code) nor codex (Codex) was found on PATH or in the usual tool directories: install one, then run setup again")
	case in.tools["claude"] == "":
		fmt.Fprintln(in.stderr, "atc-tower: setup: warning: claude (Claude Code) was not found; Codex sessions only")
	case in.tools["codex"] == "":
		fmt.Fprintln(in.stderr, "atc-tower: setup: warning: codex (Codex) was not found; Claude Code sessions only")
	}
	return nil
}

// findBinaries is step 2.
func (in *installer) findBinaries() error {
	self, err := selfPath()
	if err != nil {
		return err
	}
	in.self = self
	if in.o.kind == setupLocal {
		if in.atcd, err = setup.Beside(self, "atcd"); err != nil {
			return err
		}
	}
	return nil
}

// checkUnits refuses to go on when a unit or env file this run would write is not setup's, before anything is
// written.
func (in *installer) checkUnits() error {
	if err := in.host.CheckUnit(deploy.Console); err != nil {
		return err
	}
	if in.o.kind != setupLocal {
		return nil
	}
	if err := in.host.CheckUnit(deploy.Atcd); err != nil {
		return err
	}
	return setup.CheckOwned(in.host.LabdServiceEnv(), deploy.Atcd.Marker(), deploy.Atcd.Writer)
}

// labdMustJoin says whether atcd's state directory holds neither its identity nor its credential.
func labdMustJoin() (bool, error) {
	dir, err := localapi.StateDir()
	if err != nil {
		return false, setup.Failf("%v", err)
	}
	for _, name := range []string{localapi.IdentityFile, localapi.CredentialFile} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return false, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, setup.Failf("check %s: %v", filepath.Join(dir, name), err)
		}
	}
	return true, nil
}

// prepareDatabase is step 4: it migrates the database, settles the time zone, and makes the join token this run
// needs.
func (in *installer) prepareDatabase(ctx context.Context, labdJoins bool) error {
	if labdJoins {
		if err := in.awaitNameFree(ctx); err != nil {
			return err
		}
	}
	st, err := in.openDatabase(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return setup.Failf("migrate the database: %v", err)
	}
	if err := in.settleTimeZone(ctx, st); err != nil {
		return err
	}
	if labdJoins {
		if err := in.revokeEarlier(ctx, st); err != nil {
			return err
		}
	}
	needsToken := labdJoins
	if in.o.kind == setupConsole && in.cfg.BaseURL == "" {
		// No address to put in a join string: the Machines page makes one, with the address the browser uses.
		needsToken = false
	} else if in.o.kind == setupConsole {
		machines, err := st.ListMachines(ctx, true)
		if err != nil {
			return setup.Failf("read the machines: %v", err)
		}
		grants, err := st.ListOpenJoinGrants(ctx)
		if err != nil {
			return setup.Failf("read the join tokens: %v", err)
		}
		needsToken = len(machines) == 0 && len(grants) == 0
	}
	if !needsToken {
		return nil
	}
	id, secret := st.NewID(), protocol.NewSecret()
	joinString, err := protocol.JoinString{ConsoleURL: in.cfg.BaseURL, Token: protocol.JoinToken(id, secret)}.Encode()
	if err != nil {
		return setup.Failf("make the join string: %v", err)
	}
	_, err = st.CreateJoinGrant(ctx, store.JoinGrant{
		ID: id, SecretDigest: protocol.Digest(secret), MachineName: in.o.machine, CreatedBy: in.cfg.OwnerLogin,
		ExpiresAt: time.Now().UnixMilli() + protocol.DefaultJoinTokenLifetimeMs,
	})
	if err != nil {
		return setup.Failf("make a join token for %s: %v", in.o.machine, err)
	}
	in.joinString = joinString
	return nil
}

// awaitNameFree refuses a join whose name a live machine holds: one whose atcd is connected to the console. Live is
// the store's reachable, which only a running console keeps current: a heartbeat sets it, and the console clears it
// once the machine missed protocol.MachineStaleAfter. So while the console runs, setup reads the machine without the
// SQLite file's lock and gives a reachable one the console's own window to be marked unreachable; a machine still
// reachable after it is live, and setup exits as atcd join does. With the console stopped no atcd is connected, so
// no machine is live.
func (in *installer) awaitNameFree(ctx context.Context) error {
	running, err := in.host.Manager().Running(ctx, deploy.Console)
	if err != nil || !running {
		return err
	}
	var opts []store.Option
	if store.IsSQLiteURL(in.cfg.DatabaseURL) {
		opts = append(opts, store.WithoutFileLock(), store.WithMaxConns(1))
	}
	peek, err := store.Open(ctx, in.cfg.DatabaseURL, opts...)
	if err != nil {
		return setup.Failf("open the database: %v", err)
	}
	defer peek.Close()
	waiting := false
	for deadline := time.Now().Add(livenessWindow); ; {
		m, err := peek.GetLiveMachineByName(ctx, in.o.machine)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil
		case err != nil:
			return setup.Failf("read the machine %s: %v", in.o.machine, err)
		case !m.Reachable:
			return nil
		case time.Now().After(deadline):
			return &setup.Error{Code: setup.ExitUsage, Err: errors.New(protocol.NameTaken(in.o.machine))}
		case !waiting:
			waiting = true
			fmt.Fprintf(in.stdout, "waiting up to %s for the console to see whether an atcd still runs for %s\n", livenessWindow, in.o.machine)
		}
		if err := sleep(ctx, time.Second); err != nil {
			return err
		}
	}
}

// revokeEarlier revokes the machine that holds this machine's name, which awaitNameFree found not live, as the
// owner's revoke route does, so that atcd joins again under the same name.
func (in *installer) revokeEarlier(ctx context.Context, st *store.Store) error {
	m, err := st.GetLiveMachineByName(ctx, in.o.machine)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return setup.Failf("read the machine %s: %v", in.o.machine, err)
	}
	if err := st.RevokeMachine(ctx, m.ID, in.cfg.OwnerLogin); err != nil {
		return setup.Failf("revoke the earlier machine %s: %v", in.o.machine, err)
	}
	fmt.Fprintf(in.stdout, "revoked the earlier machine %s (%s): no atcd runs for it\n", m.Name, m.ID)
	return nil
}

// openDatabase opens the database of the env file. A SQLite file whose lock the console's own service holds is
// let go by stopping the service, which step 5 starts again.
func (in *installer) openDatabase(ctx context.Context) (*store.Store, error) {
	st, err := store.Open(ctx, in.cfg.DatabaseURL)
	if err == nil || !errors.Is(err, store.ErrDatabaseInUse) {
		if err != nil {
			return nil, setup.Failf("open the database: %v", err)
		}
		return st, nil
	}
	path, _ := store.SQLitePath(in.cfg.DatabaseURL)
	manager := in.host.Manager()
	running, err := manager.Running(ctx, deploy.Console)
	if err != nil {
		return nil, err
	}
	if !running {
		return nil, setup.Failf("another process uses %s", path)
	}
	fmt.Fprintln(in.stdout, "stopping the console to prepare its database")
	if err := manager.Stop(ctx, deploy.Console); err != nil {
		return nil, err
	}
	for deadline := time.Now().Add(lockWait); ; {
		st, err := store.Open(ctx, in.cfg.DatabaseURL)
		switch {
		case err == nil:
			return st, nil
		case !errors.Is(err, store.ErrDatabaseInUse):
			return nil, setup.Failf("open the database: %v", err)
		case time.Now().After(deadline):
			return nil, setup.Failf("another process uses %s", path)
		}
		if err := sleep(ctx, 250*time.Millisecond); err != nil {
			return nil, err
		}
	}
}

// settleTimeZone stores the time zone when none is: --time-zone, else the console's default (America/New_York for a
// database with daily rollups from a release before phase A, else the machine's zone, else UTC). A stored zone is
// never changed.
func (in *installer) settleTimeZone(ctx context.Context, st *store.Store) error {
	if _, err := st.LoadSettings(ctx, in.cfg.Mode == console.ModeLocal); err != nil {
		return setup.Failf("read the settings: %v", err)
	}
	settings, err := st.GetSettings(ctx)
	if err != nil {
		return setup.Failf("read the settings: %v", err)
	}
	if settings.TimeZone != "" {
		if in.o.timeZone != "" && in.o.timeZone != settings.TimeZone {
			fmt.Fprintf(in.stderr, "atc-tower: setup: warning: the time zone is %s already, so --time-zone %s is ignored: change it in Settings\n",
				settings.TimeZone, in.o.timeZone)
		}
		return nil
	}
	if in.o.timeZone != "" {
		zone, err := st.SettleTimeZone(ctx, in.o.timeZone)
		if err != nil {
			return setup.Failf("store the time zone: %v", err)
		}
		fmt.Fprintf(in.stdout, "the console's time zone is %s\n", zone)
		return nil
	}
	zone, _, counted, err := st.SettleTimeZoneByDefault(ctx, console.DefaultZone(console.MachineZone()))
	switch {
	case err != nil:
		return setup.Failf("store the time zone: %v", err)
	case counted:
		fmt.Fprintf(in.stdout, "the console's time zone is %s, the zone its earlier release counted days in\n", zone)
	default:
		fmt.Fprintf(in.stdout, "the console's time zone is %s; change it in Settings before the first night if it is wrong\n", zone)
	}
	return nil
}

// waitReady is step 6: GET /healthz at the listen address, with the base URL's host in Host, which the local
// provider's Host check requires, until it answers 200.
func (in *installer) waitReady(ctx context.Context) error {
	// With no base URL (tailscale access, which has no Host check) the listen address is the Host.
	host := in.cfg.Listen
	if in.cfg.BaseURL != "" {
		base, err := url.Parse(in.cfg.BaseURL)
		if err != nil {
			return setup.Failf("read the base URL: %v", err)
		}
		host = base.Host
	}
	client := &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: time.Second, LocalAddr: proxyProbeSource(in.cfg)}).DialContext},
	}
	defer client.CloseIdleConnections()
	for deadline := time.Now().Add(readyWithin); ; {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+in.cfg.Listen+"/healthz", nil)
		if err != nil {
			return setup.Failf("ask the console: %v", err)
		}
		req.Host = host
		if resp, err := client.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return setup.Failf("the console did not answer at %s within %s: its log is in %s", in.cfg.Listen, readyWithin, in.host.LogHint(deploy.Console))
		}
		if err := sleep(ctx, 250*time.Millisecond); err != nil {
			return err
		}
	}
}

// setupLabd is step 7: `atcd setup --name <machine>`, with the join string in ATCD_JOIN, not in the arguments, which
// other processes can read. Its exit status is setup's.
func (in *installer) setupLabd(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, in.atcd, "setup", "--name", in.o.machine)
	cmd.Stdout, cmd.Stderr = in.stdout, in.stderr
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, envJoin+"=") && !strings.HasPrefix(entry, compat.OldName(envJoin)+"=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	if in.joinString != "" {
		cmd.Env = append(cmd.Env, envJoin+"="+in.joinString)
	}
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return &setup.Error{Code: exit.ExitCode(), Err: &labdFailed{status: exit.ExitCode()}}
	}
	if err != nil {
		return setup.Failf("run %s setup: %v", in.atcd, err)
	}
	return nil
}

func (in *installer) printToken() {
	fmt.Fprintf(in.stdout, "\nThe owner token, shown this once (`atc-tower setup %s --new-token` makes a new one):\n\n    %s\n\n", in.o.kind, in.token)
}

// address is where the owner signs in: the base URL, or, without one, the https address tailscale serve publishes.
func (in *installer) address() string {
	if in.cfg.BaseURL != "" {
		return in.cfg.BaseURL
	}
	return "the https:// address tailscale serve publishes for this machine (the console takes it from each request)"
}

// report is step 8.
func (in *installer) report() {
	if in.token != "" {
		in.printToken()
	}
	fmt.Fprintf(in.stdout, "Sign in at %s\n", in.address())
	if in.o.kind == setupConsole {
		if in.cfg.Access == access.NameTailscale {
			fmt.Fprintf(in.stdout, "Publish it on the tailnet with this command, as root (setup never runs it):\n\n    tailscale serve --bg --https=443 http://%s\n\n", in.cfg.Listen)
		}
		if in.joinString != "" {
			fmt.Fprintf(in.stdout, "On the first machine, %s, run:\n\n    atcd setup %s\n\n", in.o.machine, in.joinString)
		} else if in.cfg.BaseURL == "" {
			fmt.Fprintf(in.stdout, "Sign in, make a join string for %s in the Machines page, then run `atcd setup <join-string>` there.\n", in.o.machine)
		} else {
			fmt.Fprintln(in.stdout, "Make a join string for each machine in the console's Machines page, then run `atcd setup <join-string>` there.")
		}
	}
	if !in.host.Linger() {
		fmt.Fprintln(in.stdout, "User services stop when you log out: run `loginctl enable-linger` to keep them running.")
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// teardownCommand is `atc-tower teardown [--purge]` (deployment.md, Teardown).
func teardownCommand(ctx context.Context, args []string, stdout, stderr io.Writer, migrate func() error) int {
	fs := flag.NewFlagSet("atc-tower teardown", flag.ContinueOnError)
	purge := fs.Bool("purge", false, "also remove the env file and the console's files")
	if code, done := setup.ParseFlags(fs, "atc-tower teardown [--purge]", args, stdout, stderr); done {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "atc-tower: teardown takes only --purge")
		return setup.ExitUsage
	}
	if migrate() != nil {
		return setup.ExitFailure
	}
	host, err := newHost()
	if err != nil {
		fmt.Fprintf(stderr, "atc-tower: teardown: %v\n", err)
		return setup.Code(err)
	}
	report := setup.NewReport(stdout, stderr, "atc-tower: teardown")
	envPath := host.ConsoleEnvFile()
	values := map[string]string{}
	if exists, owned, err := setup.Owned(envPath, deploy.Console.Marker()); report.Check(err) && exists && owned {
		env, err := setup.ReadEnvFile(envPath, deploy.Console.Marker(), deploy.Console.Writer)
		if report.Check(err) {
			values = env.Values()
		}
	}

	removed, err := host.Uninstall(ctx, deploy.Console)
	if !report.CheckUninstall(err) {
		return report.Finish("")
	}
	if removed {
		report.Did("stopped the console and removed %s", host.UnitPath(deploy.Console))
	}
	if said, warning, err := host.ReplaceOld(ctx, deploy.Console); report.Check(err) && said != "" && !warning {
		report.Did("%s", said)
	}
	if values[console.EnvMode] == console.ModeLocal {
		report.Check(teardownLabd(ctx, *purge, stdout, stderr))
	}
	if *purge {
		secretsPath := values[console.EnvSecretsFile]
		if secretsPath == "" {
			secretsPath = console.DefaultSecretsFile(host.Home)
		}
		if secretValues, err := console.ReadSecretsFile(secretsPath); err == nil {
			for key, value := range secretValues {
				values[key] = value
			}
		}
		report.RemoveOwned(secretsPath, deploy.Console)
		report.RemoveOwned(envPath, deploy.Console)
		if report.Foreign() {
			report.Did("kept the console's data: the service of the unit left in place may use it")
		} else {
			purgeData(host, values, report)
		}
		if log := host.LogFile(deploy.Console); log != "" {
			report.Remove(log)
		}
		report.RemoveDir(filepath.Dir(envPath))
	}
	return report.Finish("the console's service is not installed and nothing was purged: nothing to do")
}

// teardownLabd runs `atcd teardown` with the same flag, after `setup local`.
func teardownLabd(ctx context.Context, purge bool, stdout, stderr io.Writer) error {
	self, err := selfPath()
	if err != nil {
		return err
	}
	atcd, err := setup.Beside(self, "atcd")
	if err != nil {
		return err
	}
	args := []string{"teardown"}
	if purge {
		args = append(args, "--purge")
	}
	cmd := exec.CommandContext(ctx, atcd, args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		return setup.Failf("atcd teardown: %v", err)
	}
	return nil
}

// purgeData removes the console's files from its data directory, and the SQLite database the env file names, one
// by one. A Postgres database is never dropped.
func purgeData(host *setup.Host, values map[string]string, report *setup.Report) {
	dataDir := values[console.EnvDataDir]
	if !filepath.IsAbs(dataDir) {
		dataDir = filepath.Join(host.Home, ".local", "share", "atc-tower")
	}
	var files []string
	if databaseURL := values[console.EnvDatabaseURL]; databaseURL != "" {
		if path, ok := store.SQLitePath(databaseURL); ok {
			files = append(files, path)
		}
	} else {
		// The default file, and the one from before the rename to CodeATC (deployment.md, "Old directories").
		files = []string{filepath.Join(dataDir, console.SQLiteFile), filepath.Join(dataDir, console.OldSQLiteFile)}
	}
	for _, path := range files {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal", ".lock"} {
			report.Remove(path + suffix)
		}
	}
	if len(files) > 0 {
		dir := filepath.Join(filepath.Dir(files[0]), "backups")
		// Never traverse a linked backup directory or remove another source's history.
		info, err := os.Lstat(dir)
		switch {
		case os.IsNotExist(err):
		case !report.Check(err):
		case info.Mode()&os.ModeSymlink != 0:
			report.Did("kept %s, which is a symlink", dir)
		default:
			entries, err := os.ReadDir(dir)
			if report.Check(err) {
				for _, entry := range entries {
					if !entry.IsDir() && store.SQLiteBackupNameMatches(files[0], entry.Name()) {
						report.Remove(filepath.Join(dir, entry.Name()))
					} else {
						report.Did("kept %s, which is outside this database backup namespace", filepath.Join(dir, entry.Name()))
					}
				}
				report.RemoveDir(dir)
			}
		}
	} else {
		report.Did("kept the Postgres database: teardown never drops one")
	}
	report.RemoveTree(filepath.Join(dataDir, "attachments"), 1)
	report.Remove(filepath.Join(dataDir, "notification-keys.json"))
	report.RemoveDir(dataDir)
	for _, d := range []compat.Dir{compat.ConsoleDataDir(host.Home), compat.ConsoleConfigDir(host.Home)} {
		report.Check(d.RemoveLink())
	}
}
