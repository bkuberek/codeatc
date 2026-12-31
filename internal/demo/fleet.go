package demo

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/browse"
	"github.com/bkuberek/codeatc/internal/daemon/clone"
	"github.com/bkuberek/codeatc/internal/daemon/delivery"
	"github.com/bkuberek/codeatc/internal/daemon/login"
	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/demo/actor"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/version"
)

// host is one invented machine as the demo runs it (demo.md, "Machines"): its home, its atcd state directory and
// socket, its managed tmux server, and an atcd running in the demo's process.
type host struct {
	m       Machine
	home    string
	paths   daemon.Paths
	socket  string    // the tmux socket name
	tmuxDir string    // the TMUX_TMPDIR of its server
	boot    time.Time // when the machine started, by its uptime at the demo's start
	id      string
	source  *source
	done    chan error
}

// tmuxSocketPath is the path of the host's managed tmux server.
func (h *host) tmuxSocketPath() string {
	return filepath.Join(h.tmuxDir, fmt.Sprintf("tmux-%d", os.Getuid()), h.socket)
}

// newHost lays out a machine's directories under the demo's root. start is when the demo started, from which the
// machine's uptime counts.
func newHost(root string, m Machine, start time.Time) (*host, error) {
	h := &host{
		m: m, home: filepath.Join(root, m.Name), boot: start.Add(-time.Duration(m.UptimeDays) * 24 * time.Hour), socket: "atc-demo-" + m.Name, tmuxDir: filepath.Join(root, "tmux"),
		done: make(chan error, 1),
	}
	h.paths = daemon.PathsIn(filepath.Join(h.home, ".local", "state", "atcd"))
	for _, dir := range []string{h.home, filepath.Join(h.home, ".config", "atcd"), filepath.Join(h.home, ".claude"), filepath.Join(h.home, ".codex"), h.tmuxDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	return h, h.paths.EnsureDir()
}

// writeEnvFile writes the variables every session of the machine gets (terminal.md, "Environment", step 4): where
// its actor finds the director and the machine's atcd.
func (h *host) writeEnvFile(director string) error {
	lines := []string{
		actor.EnvDirector + "=" + director,
		actor.EnvSocket + "=" + h.paths.Socket,
		actor.EnvMachine + "=" + h.m.Name,
		"CODEX_HOME=" + filepath.Join(h.home, ".codex"),
		// git in a session or a launch reaches no network: the checkouts' origins are local.
		"GIT_ALLOW_PROTOCOL=file", "GIT_SSH_COMMAND=false", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Demo Agent", "GIT_AUTHOR_EMAIL=agent@example.com", "GIT_COMMITTER_NAME=Demo Agent", "GIT_COMMITTER_EMAIL=agent@example.com",
	}
	return os.WriteFile(filepath.Join(h.home, ".config", "atcd", "env"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

// join enrolls the machine with a join string, under its invented system and architecture.
func (h *host) join(ctx context.Context, joinString string) error {
	result, err := daemon.Join(ctx, daemon.JoinOptions{
		JoinString: joinString, Name: h.m.Name, Paths: h.paths, Version: demoVersion, OS: h.m.OS, Arch: h.m.Arch,
	})
	if err != nil {
		return fmt.Errorf("join %s: %w", h.m.Name, err)
	}
	h.id = result.MachineID
	return nil
}

// demoVersion is the atcd version the demo's machines report: the console's own, so that no machine shows "update available".
var demoVersion = version.Version

// tools are what the demo's machines run: the actors under their own names, tmux and git from the host.
type tools struct {
	bin  string // the demo's bin directory, which holds the actors
	tmux string
	git  string
}

// prober finds the actors for the provider CLIs, and tmux and git where the host has them. It runs the actors to
// ask their versions, as atcd does the real CLIs.
func (t tools) prober() *daemon.Prober {
	dirs := []string{t.bin, filepath.Dir(t.tmux), filepath.Dir(t.git)}
	return &daemon.Prober{
		Dirs:  dirs,
		Names: map[string]string{protocol.ProviderClaude: actor.NameClaude, protocol.ProviderCodex: actor.NameCodex},
	}
}

// run starts the machine's atcd in the demo's process, with the demo's discovery and sampler, and every other part
// as `atcd run` builds it, over the machine's home and its own tmux server.
func (h *host) run(ctx context.Context, t tools, d *director, log *slog.Logger) {
	log = log.With("machine", h.m.Name)
	prober := t.prober()
	h.source = newSource(h.m.Name, t.tmux, h.tmuxSocketPath(), d)
	environ := func() []string {
		return []string{
			"HOME=" + h.home, "USER=dev", "LOGNAME=dev", "SHELL=" + filepath.Join(t.bin, actor.NameShell),
			"TMPDIR=" + filepath.Join(h.home, ".cache", "tmp"), "LANG=en_US.UTF-8",
		}
	}
	_ = os.MkdirAll(filepath.Join(h.home, ".cache", "tmp"), 0o700)
	term := terminal.New(terminal.Config{
		Logger: log, SocketName: h.socket, TmuxTmpDir: h.tmuxDir, Discovery: h.source, Prober: prober, Home: h.home,
		Environ: environ,
	})
	workEnv := &work.Env{
		BdPath:  func() (string, bool) { return filepath.Join(t.bin, actor.NameBd), true },
		Environ: environ(),
	}
	lookup := func(name string) (string, bool) {
		if name == protocol.ProviderCodex {
			name = actor.NameCodex
		}
		return prober.Lookup(name)
	}
	cfg := daemon.Config{
		Paths: h.paths, OTLPAddr: "off", Source: h.source, Logger: log, Home: h.home, Version: demoVersion,
		Sampler: sampler{m: h.m, home: h.home, boot: h.boot, working: func() int { return d.working(h.m.Name) }},
		Prober:  prober,
		Facts:   &daemon.Facts{Hostname: h.m.Name, OS: h.m.OS, OSVersion: h.m.OSVersion, Arch: h.m.Arch},
		Handler: daemon.Handlers{term, work.New(work.Config{Logger: log, Home: h.home, Env: workEnv}), browse.New(browse.Config{Logger: log, Home: h.home}),
			login.New(login.Config{Logger: log, Home: h.home, Prober: prober}), clone.New(clone.Config{Logger: log, Home: h.home})},
		Delivery: delivery.New(delivery.Config{Home: h.home, Lookup: lookup, Logger: log}),
		Dial: func(id daemon.Identity, credential string) (link.Link, error) {
			client, err := link.New(link.ServerLink{URL: id.ConsoleURL, CASHA256: id.CASHA256})
			if err != nil {
				return nil, err
			}
			return client.WithIdentity(id.MachineID, credential), nil
		},
	}
	go func() { h.done <- daemon.Run(ctx, cfg) }()
}

// stopTmux ends the machine's tmux server, and with it every actor of the machine.
func (h *host) stopTmux(tmuxBin string) {
	cmd := exec.Command(tmuxBin, "-S", h.tmuxSocketPath(), "kill-server")
	cmd.Env = append(os.Environ(), "TMUX_TMPDIR="+h.tmuxDir)
	_ = cmd.Run()
}

// fleet is every host of the demo.
type fleet struct {
	hosts []*host
}

func (f *fleet) byName(name string) *host {
	for _, h := range f.hosts {
		if h.m.Name == name {
			return h
		}
	}
	return nil
}
