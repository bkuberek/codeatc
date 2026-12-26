// Package demo is `atc-tower demo` (demo.md): a real console on a throwaway SQLite database and a loopback port,
// six invented machines, each a real atcd in this process with its own state directory, socket and tmux server, and
// fake agents that act out a scripted story in real tmux panes. Everything it writes is under one directory, which it
// removes when it stops; nothing reads or writes the person's home, configuration, tmux servers or agents.
package demo

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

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
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Defaults of the demo (demo.md, "Command").
const (
	DefaultListen = "127.0.0.1:18741"
	DefaultZone   = "UTC"
	// MinPort is the lowest port the demo listens on, so that it never takes the port of a console in use.
	MinPort = 18000
	// marker is the file that says a directory is a demo's, which the demo may empty.
	marker = ".atc-demo"
	// InfoFile is the file in the demo's directory that tells a recorder where the console is.
	InfoFile = "demo.json"
)

// Options configure a demo.
type Options struct {
	// Dir is the demo's directory. The default is atc-demo in the system's temporary directory.
	Dir string
	// Listen is the console's loopback address, at MinPort or above.
	Listen string
	// Seed makes the invented history; the same seed makes the same history.
	Seed uint64
	// Zone is the console's time zone.
	Zone string
	// Keep leaves the directory in place when the demo stops.
	Keep bool
	// Executable is the binary the actors are links to: the running one by default.
	Executable string
	// Logger is where the demo logs.
	Logger *slog.Logger
	// Ready is called once the demo runs, with where to reach it.
	Ready func(Info)
	// Progress is called as the demo starts, with the step it now waits for, so that a caller that gives up can say
	// where the demo stood.
	Progress func(step string)
}

// Info is how to reach a running demo, which it also writes to InfoFile.
type Info struct {
	URL      string `json:"url"`
	Token    string `json:"token"`
	Dir      string `json:"dir"`
	Director string `json:"director"`
	Started  int64  `json:"started_at"`
}

// Run runs the demo until ctx ends, then stops everything it started and removes its directory unless Keep.
func Run(ctx context.Context, opts Options) (err error) {
	opts, err = opts.withDefaults()
	if err != nil {
		return err
	}
	log := opts.Logger
	step := func(s string) {
		log.Info("demo: " + s)
		if opts.Progress != nil {
			opts.Progress(s)
		}
	}
	step("preparing the directory")
	root, err := prepareDir(opts.Dir)
	if err != nil {
		return err
	}
	defer func() {
		if !opts.Keep {
			if rmErr := os.RemoveAll(root); rmErr != nil && err == nil {
				err = rmErr
			}
		}
	}()
	t, err := isolate(root, opts.Executable)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	now := time.Now()
	token, digest, err := ownerToken()
	if err != nil {
		return err
	}
	port := opts.Listen[strings.LastIndex(opts.Listen, ":")+1:]
	base := "http://" + console.DefaultLocalHost + ":" + port

	// The console, in this process, with the demo's module beside the console's own.
	env := map[string]string{
		console.EnvMode: console.ModeLocal, console.EnvOwnerTokenHash: digest, console.EnvOwnerLogin: ownerLogin,
		console.EnvListen: opts.Listen, console.EnvDataDir: filepath.Join(root, "console"), console.EnvTimeZone: opts.Zone,
	}
	cfg, err := console.LoadConfig(func(k string) string { return env[k] })
	if err != nil {
		return fmt.Errorf("the demo's console: %w", err)
	}
	step("starting the console")
	hook := &storeHook{ready: make(chan *store.Store, 1)}
	served := make(chan error, 1)
	go func() {
		term := terminal.New()
		msgs := messaging.New()
		clones := checkouts.New()
		coord := coordinators.New(term, coordinators.WithClones(clones))
		modules := console.WithModules(notifications.New(), metrics.New(), term, msgs, coord, requests.New(msgs), schedules.New(msgs, term, coord),
			work.New(), files.New(), logins.New(), clones, webui.New(), hook)
		served <- console.Serve(ctx, cfg, console.WithLogger(log.With("part", "console")), modules)
	}()
	var st *store.Store
	select {
	case st = <-hook.ready:
	case err := <-served:
		return fmt.Errorf("the demo's console did not start: %w", err)
	}
	owner, err := newOwnerClient(ctx, base, opts.Listen, token)
	if err != nil {
		return err
	}

	// The director, and the machines: each joins, then runs an atcd of its own.
	d := newDirector(ctx, log.With("part", "director"))
	d.owner = owner
	d.story.owner = owner
	directorSock := filepath.Join(root, "director.sock")
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := d.serve(ctx, directorSock); err != nil {
			log.Error("demo: the director stopped", "error", err)
		}
	}()
	step("joining the machines")
	f := &fleet{}
	for _, m := range Fleet {
		h, err := newHost(root, m, now)
		if err != nil {
			return err
		}
		if err := h.writeEnvFile(directorSock); err != nil {
			return err
		}
		var created protocol.JoinTokenCreated
		if err := owner.call(ctx, http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: m.Name}, &created); err != nil {
			return err
		}
		if err := h.join(ctx, created.JoinString); err != nil {
			return err
		}
		f.hosts = append(f.hosts, h)
	}
	defer func() {
		for _, h := range f.hosts {
			h.stopTmux(t.tmux)
		}
	}()
	step("making the repositories and folders")
	if err := seedDisk(ctx, root, f, t.git, now); err != nil {
		return err
	}
	step("writing the projects and settings")
	if err := seedConfig(ctx, st, f, d, opts.Zone, now); err != nil {
		return err
	}
	step("writing the usage history")
	if err := seedHistory(ctx, st, f, opts.Seed, now); err != nil {
		return err
	}
	step("starting the atcds")
	daemons, stopDaemons := context.WithCancel(context.WithoutCancel(ctx))
	for _, h := range sortedHosts(f) {
		h.run(daemons, t, d, log.With("part", "atcd"))
	}
	defer func() {
		stopDaemons()
		for _, h := range f.hosts {
			select {
			case err := <-h.done:
				if err != nil && !errors.Is(err, context.Canceled) {
					log.Warn("demo: an atcd stopped with an error", "machine", h.m.Name, "error", err)
				}
			case <-time.After(15 * time.Second):
				log.Warn("demo: an atcd did not stop", "machine", h.m.Name)
			}
		}
	}()
	step("waiting for the machines to connect")
	names := make([]string, 0, len(f.hosts))
	for _, h := range f.hosts {
		names = append(names, h.m.Name)
	}
	if err := waitMachines(ctx, owner, names); err != nil {
		return err
	}
	step("making the schedules")
	if err := seedSchedules(ctx, owner, d); err != nil {
		log.Warn("demo: a schedule was not made", "error", err)
	}
	if err := launchSessions(ctx, owner, d, f, step); err != nil {
		return err
	}

	step("setting the fleet feature fixtures")
	if err := seedFeatures(ctx, owner, d, f, t, now); err != nil {
		return err
	}

	info := Info{URL: base, Token: token, Dir: root, Director: directorSock, Started: now.UnixMilli()}
	raw, _ := json.MarshalIndent(info, "", "  ")
	if err := os.WriteFile(filepath.Join(root, InfoFile), raw, 0o600); err != nil {
		return err
	}
	if opts.Ready != nil {
		opts.Ready(info)
	}
	select {
	case <-ctx.Done():
	case err := <-served:
		if err != nil && !errors.Is(err, context.Canceled) {
			return fmt.Errorf("the demo's console stopped: %w", err)
		}
	}
	cancel()
	wg.Wait()
	return nil
}

func (o Options) withDefaults() (Options, error) {
	if o.Dir == "" {
		o.Dir = filepath.Join(os.TempDir(), "atc-demo")
	}
	if !filepath.IsAbs(o.Dir) {
		abs, err := filepath.Abs(o.Dir)
		if err != nil {
			return o, err
		}
		o.Dir = abs
	}
	if o.Listen == "" {
		o.Listen = DefaultListen
	}
	host, port, err := net.SplitHostPort(o.Listen)
	n, perr := strconv.Atoi(port)
	switch {
	case err != nil || perr != nil:
		return o, fmt.Errorf("--listen %q is no host:port", o.Listen)
	case host != "127.0.0.1" && host != "localhost" && host != "::1":
		return o, errors.New("the demo listens on loopback only")
	case n < MinPort || n > 65535:
		return o, fmt.Errorf("the demo's port is %d or above, so it never takes a console's", MinPort)
	}
	if o.Zone == "" {
		o.Zone = DefaultZone
	}
	if o.Seed == 0 {
		o.Seed = 1
	}
	if o.Executable == "" {
		exe, err := os.Executable()
		if err != nil {
			return o, err
		}
		o.Executable = exe
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return o, nil
}

// prepareDir makes the demo's directory, or empties one an earlier demo left. It refuses a directory that holds
// anything and is not a demo's, and one inside the home directory, so that nothing of the person's is removed.
func prepareDir(dir string) (string, error) {
	dir = filepath.Clean(dir)
	if home, err := os.UserHomeDir(); err == nil && home != "" && (dir == home || strings.HasPrefix(dir, home+string(filepath.Separator))) {
		if tmp := filepath.Clean(os.TempDir()); !strings.HasPrefix(dir, tmp+string(filepath.Separator)) {
			return "", fmt.Errorf("the demo's directory %s is inside the home directory: give one under %s", dir, os.TempDir())
		}
	}
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return "", err
	case len(entries) > 0:
		if _, err := os.Stat(filepath.Join(dir, marker)); err != nil {
			return "", fmt.Errorf("%s holds files and is not a demo's directory: give an empty or a new one", dir)
		}
		if err := os.RemoveAll(dir); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, marker), []byte("A CodeATC demo's directory: atc-tower demo empties it.\n"), 0o600); err != nil {
		return "", err
	}
	return dir, nil
}

// isolate points this process at the demo's directory (demo.md, "Isolation"): its home, its XDG directories and
// its tmux directory, and a PATH that starts with the actors. It drops every variable of CodeATC, Lab Console and
// tmux it inherited, so that nothing reaches a console, an atcd or a tmux server of the person's.
func isolate(root, exe string) (tools, error) {
	t := tools{bin: filepath.Join(root, "bin")}
	var err error
	if t.tmux, err = exec.LookPath("tmux"); err != nil {
		return t, errors.New("the demo needs tmux on the PATH")
	}
	if t.git, err = exec.LookPath("git"); err != nil {
		return t, errors.New("the demo needs git on the PATH")
	}
	if err := os.MkdirAll(t.bin, 0o700); err != nil {
		return t, err
	}
	for _, name := range actor.Names {
		link := filepath.Join(t.bin, name)
		_ = os.Remove(link)
		if err := os.Symlink(exe, link); err != nil {
			return t, err
		}
	}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "ATC_") || strings.HasPrefix(name, "ATCD_") || strings.HasPrefix(name, "LAB_") ||
			strings.HasPrefix(name, "LABD_") || name == "TMUX" || name == "TMUX_PANE" || name == "CODEX_HOME" {
			_ = os.Unsetenv(name)
		}
	}
	dirs := map[string]string{
		"HOME": "home", "XDG_CONFIG_HOME": "home/.config", "XDG_DATA_HOME": "home/.local/share",
		"XDG_STATE_HOME": "home/.local/state", "XDG_CACHE_HOME": "home/.cache", "XDG_RUNTIME_DIR": "run",
		"TMUX_TMPDIR": "tmux", "TMPDIR": "tmp",
	}
	for name, rel := range dirs {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(path, 0o700); err != nil {
			return t, err
		}
		if err := os.Setenv(name, path); err != nil {
			return t, err
		}
	}
	path := strings.Join([]string{t.bin, filepath.Dir(t.tmux), filepath.Dir(t.git), "/usr/bin", "/bin"}, string(os.PathListSeparator))
	return t, os.Setenv("PATH", path)
}

// ownerToken makes the demo's owner token and its digest. The token is printed for the person and written to the
// demo's directory: it opens only this throwaway console.
func ownerToken() (token, digest string, err error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token = "atc-demo-" + hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(sum[:]), nil
}

// storeHook is the demo's console module: it registers no route, and hands the console's store to the demo, which
// seeds it as the owner's settings would.
type storeHook struct{ ready chan *store.Store }

func (h *storeHook) Register(r *console.Routes) error {
	h.ready <- r.Store()
	return nil
}

// waitMachines waits until every machine is connected, and names those that are not when it gives up.
func waitMachines(ctx context.Context, owner *ownerClient, want []string) error {
	deadline := time.Now().Add(60 * time.Second)
	for {
		var list struct {
			Machines []struct {
				Name      string `json:"name"`
				Reachable bool   `json:"reachable"`
			} `json:"machines"`
		}
		err := owner.call(ctx, http.MethodGet, "/v1/machines", nil, &list)
		var missing []string
		if err == nil {
			reachable := map[string]bool{}
			for _, m := range list.Machines {
				reachable[m.Name] = m.Reachable
			}
			for _, name := range want {
				if !reachable[name] {
					missing = append(missing, name)
				}
			}
			if len(missing) == 0 {
				return nil
			}
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("the demo's machines did not connect within a minute: %w", err)
			}
			return fmt.Errorf("the demo's machines did not connect within a minute: %s did not", strings.Join(missing, ", "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// launchSessions starts the scenario's sessions through the owner's routes: each project's coordinator, then the
// other sessions, each attached to its project's coordinator.
func launchSessions(ctx context.Context, owner *ownerClient, d *director, f *fleet, step func(string)) error {
	coordinators := map[string]string{}
	for _, s := range Sessions {
		if s.Part != PartCoordinator {
			continue
		}
		step("launching the " + s.Project + " coordinator")
		var out struct {
			Launch struct {
				LaneID string `json:"lane_id"`
			} `json:"launch"`
			LaneID string `json:"lane_id"`
		}
		path := "/v1/projects/" + d.projectID(s.Project) + "/coordinator"
		if err := owner.call(ctx, http.MethodPost, path, map[string]any{}, &out); err != nil {
			return fmt.Errorf("the %s coordinator: %w", s.Project, err)
		}
		lane := out.LaneID
		if lane == "" {
			lane = out.Launch.LaneID
		}
		if lane == "" {
			return fmt.Errorf("the %s coordinator's launch named no lane", s.Project)
		}
		coordinators[s.Project] = lane
		d.assign(lane, s)
	}
	for _, s := range Sessions {
		if s.Part == PartCoordinator {
			continue
		}
		step("launching the session " + s.Key)
		body := map[string]any{
			"machine": f.byName(s.Machine).id, "project": d.projectID(s.Project), "provider": s.Provider, "model": s.Model,
			"mode": protocol.ModeWorktree, "override": true, "name": sessionName(s),
		}
		switch s.Part {
		case PartWorker:
			body["role"] = protocol.RoleWorker
			body["issue_ref"] = s.Issue
			if lane := coordinators[s.Project]; lane != "" {
				body["coordinator_lane_id"] = lane
			}
			body["prompt"] = "Work on " + s.Issue + ". Keep atc_progress current and open a PR when the tests pass."
		case PartPlanner:
			body["role"] = "planner"
			body["mode"] = protocol.ModeCheckout
		case PartOwner:
			body["mode"] = protocol.ModeCheckout
		}
		var out struct {
			LaneID string `json:"lane_id"`
			Launch struct {
				LaneID string `json:"lane_id"`
			} `json:"launch"`
		}
		if err := owner.call(ctx, http.MethodPost, "/v1/launches", body, &out); err != nil {
			return fmt.Errorf("the session %s: %w", s.Key, err)
		}
		lane := out.LaneID
		if lane == "" {
			lane = out.Launch.LaneID
		}
		if lane != "" {
			d.assign(lane, s)
		}
	}
	return nil
}

// sessionName is the name a session is launched under, which Claude Code shows and a Codex session keeps as its
// title (terminal.md, "Launch command").
func sessionName(s Session) string {
	title := ""
	for _, p := range Projects {
		for _, it := range p.Items {
			if p.Slug == s.Project && it.ID == s.Issue {
				title = it.Title
			}
		}
	}
	switch {
	case title != "":
		return title
	case s.Part == PartPlanner:
		return "Plan " + projectName(s.Project)
	case s.Script == "owner-explore":
		return "Why the sync queue stalls"
	case s.Script == "owner-idle":
		return "Photo sync protocol sketch"
	}
	return "Meridian offline cache"
}

// seedSchedules makes the scenario's schedules through the owner's route.
func seedSchedules(ctx context.Context, owner *ownerClient, d *director) error {
	schedules := []map[string]any{
		{"name": "harbor-nightly-cycle", "cron": "0 2 * * 1-5", "action": map[string]any{"kind": "coordinator", "project": d.projectID("harbor")}},
		{"name": "standup-summary", "cron": "30 8 * * 1-5", "action": map[string]any{"kind": "send", "to": "coordinator:harbor", "body": "Post a standup summary to the owner: merged, in review, blocked."}},
		{"name": "tidewater-backfill-check", "cron": "15 */6 * * *", "action": map[string]any{"kind": "send", "to": "coordinator:tidewater", "body": "Check the backfill's progress and report anything stuck."}},
		{"name": "lumen-weekly-review", "cron": "0 16 * * 5", "action": map[string]any{"kind": "send", "to": "coordinator:lumen", "body": "Summarize the week's merged components for the changelog."}},
		{"name": "quill-release-dry-run", "at": time.Now().Add(26 * time.Hour).Truncate(time.Hour).UTC().Format(time.RFC3339), "action": map[string]any{"kind": "send", "to": "coordinator:quill", "body": "Run the 0.13 release dry run and report the diff of the generated site."}},
	}
	var errs []error
	for _, s := range schedules {
		if err := owner.call(ctx, http.MethodPost, "/v1/schedules", s, nil); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
