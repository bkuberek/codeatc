package daemon

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/toolpath"
)

const (
	// toolTimeout is how long atcd waits for `<tool> --version` and for a sign-in check (terminal.md, "Launch
	// flow"; worker-protocol.md, "Heartbeat").
	toolTimeout = 10 * time.Second
	// toolOutputLimit bounds what atcd reads of a tool's output, which it only parses and never logs.
	toolOutputLimit = 16 << 10
)

// ToolDirs returns the directories where atcd looks for tmux, git and the provider CLIs: its own PATH first, then
// the mise shims and the usual tool directories (toolpath.Fallbacks). A service manager starts atcd with a bare
// PATH, which finds neither tmux (in /opt/homebrew/bin on macOS) nor the mise shims.
func ToolDirs(home string) []string { return toolpath.Dirs(os.Getenv("PATH"), home) }

// RunResult is what a tool printed and how it ended.
type RunResult struct {
	// Output is at most toolOutputLimit bytes of standard output and standard error together.
	Output []byte
	// ExitCode is the tool's exit status.
	ExitCode int
}

// RunFunc runs a tool with a limit of time. A tool that cannot be started or that overruns the limit is an
// error; one that ends with a status is not.
type RunFunc func(ctx context.Context, path string, args ...string) (RunResult, error)

// Prober finds tmux and the provider CLIs on the machine and asks them what they are.
type Prober struct {
	// Dirs is where it looks for a tool.
	Dirs []string
	// Timeout limits each command. The default is 10 seconds.
	Timeout time.Duration
	// Run runs a command. The default starts a process.
	Run RunFunc
	// Names maps a tool to the executable that stands for it, such as claude to atc-demo-claude. A tool with no
	// entry is found under its own name. Only the demo sets it (demo.md, "Agent actors"), so that its fake agents
	// never carry the names session discovery looks for.
	Names map[string]string
	// Env is the environment of a sign-in check, before PATH is set to Dirs: the agents' policy (agentenv), so the
	// check reads the credential root the agents use. An error (a refused env file) runs nothing, and the sign-in is
	// unknown. Nil is atcd's own environment (tests). Version and tmux checks always run in atcd's own.
	Env func(context.Context) ([]string, error)

	found toolpath.Cache
}

// EnvRefused says the agents' environment cannot be built: atcd refuses the env file. A prober with no Env of its
// own has nothing to refuse.
func (p *Prober) EnvRefused(ctx context.Context) bool {
	if p.Env == nil {
		return false
	}
	_, err := p.Env(ctx)
	return err != nil
}

// NewProber returns a prober of this machine's tools, which runs them in the agents' environment.
func NewProber(home string) *Prober {
	return &Prober{Dirs: ToolDirs(home), Timeout: toolTimeout, Env: agentenv.New(home).Environment}
}

func (p *Prober) run(ctx context.Context, path string, args ...string) (RunResult, error) {
	return p.runIn(ctx, false, path, args...)
}

// runIn runs a tool, in the agents' environment when agent is set: the sign-in check, which must read the
// credential root the agents use. A version or tmux check runs in atcd's own.
func (p *Prober) runIn(ctx context.Context, agent bool, path string, args ...string) (RunResult, error) {
	timeout := p.Timeout
	if timeout == 0 {
		timeout = toolTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if p.Run != nil {
		return p.Run(ctx, path, args...)
	}
	env := os.Environ()
	if agent && p.Env != nil {
		var err error
		if env, err = p.Env(ctx); err != nil {
			return RunResult{}, err
		}
	}
	return execRun(ctx, path, p.Dirs, env, args...)
}

// execRun starts a tool in env, with the tool directories as its PATH and no standard input.
func execRun(ctx context.Context, path string, dirs, env []string, args ...string) (RunResult, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = agentenv.With(env, "PATH", strings.Join(dirs, string(os.PathListSeparator)))
	// A tool that leaves a child holding its pipes must not hold atcd.
	cmd.WaitDelay = 2 * time.Second
	var out limitedBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return RunResult{Output: out.Bytes()}, nil
	case errors.As(err, &exit) && ctx.Err() == nil:
		return RunResult{Output: out.Bytes(), ExitCode: exit.ExitCode()}, nil
	case ctx.Err() != nil:
		return RunResult{}, ctx.Err()
	}
	return RunResult{}, err
}

// limitedBuffer keeps the first toolOutputLimit bytes written to it and discards the rest.
type limitedBuffer struct{ buf bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := toolOutputLimit - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (b *limitedBuffer) Bytes() []byte { return b.buf.Bytes() }

// Lookup returns the path of an executable of the tool directories. It remembers where it found a tool and
// looks again when that path stops working.
func (p *Prober) Lookup(name string) (string, bool) {
	if alias, ok := p.Names[name]; ok {
		name = alias
	}
	return p.found.Find(p.Dirs, name)
}

var versionPattern = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?(?:[-+][0-9A-Za-z.\-]+)?[a-z]?`)

// parseVersion returns the first version number of a tool's output: "2.1.300 (Claude Code)" is 2.1.300, and
// "codex-cli 0.80.0" is 0.80.0.
func parseVersion(output []byte) string { return versionPattern.FindString(string(output)) }

// Tmux finds tmux and its version.
func (p *Prober) Tmux(ctx context.Context) protocol.TmuxInfo {
	path, ok := p.Lookup("tmux")
	if !ok {
		return protocol.TmuxInfo{}
	}
	info := protocol.TmuxInfo{Present: true, Path: path}
	if result, err := p.run(ctx, path, "-V"); err == nil && result.ExitCode == 0 {
		// "tmux 3.8", "tmux 3.3a", "tmux next-3.5"
		info.Version = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(result.Output)), "tmux"))
	}
	return info
}

// signInCommands are the subcommands that tell whether a provider CLI is signed in (terminal.md, "Launch flow").
var signInCommands = map[string][]string{
	protocol.ProviderClaude: {"auth", "status"},
	protocol.ProviderCodex:  {"login", "status"},
}

// Provider finds a provider CLI, its version and whether it is signed in. Only the status is read: exit status 0
// is signed_in, any other status is signed_out, and a missing subcommand or a timeout is unknown. The output of
// the command is never kept, because it may name an account.
func (p *Prober) Provider(ctx context.Context, provider string) protocol.ProviderInfo {
	info := protocol.ProviderInfo{Provider: provider, SignIn: protocol.SignedUnknown}
	path, ok := p.Lookup(provider)
	if !ok {
		return info
	}
	info.Present, info.Path = true, path
	if result, err := p.run(ctx, path, "--version"); err == nil && result.ExitCode == 0 {
		info.Version = parseVersion(result.Output)
	}
	if args, ok := signInCommands[provider]; ok {
		info.SignIn = signIn(p.runIn(ctx, true, path, args...))
	}
	return info
}

// unknownCommand matches what a CLI prints when it has no such subcommand.
var unknownCommand = regexp.MustCompile(`(?i)unknown (sub)?command|unrecognized (sub)?command|invalid choice|no such command|unexpected argument|not a (valid )?command`)

func signIn(result RunResult, err error) string {
	switch {
	case err != nil:
		return protocol.SignedUnknown
	case result.ExitCode == 0:
		return protocol.SignedIn
	case unknownCommand.Match(result.Output):
		return protocol.SignedUnknown
	}
	return protocol.SignedOut
}
