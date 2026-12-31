package terminal_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// envArgvSecret is an invented value of the env file that no command line may carry.
const envArgvSecret = "q6-fake-secret-value-not-a-real-token"

// argvRig is an unbound rig whose tmux is a wrapper that records the argv of every tmux client atcd runs, then runs
// the real tmux. It returns the rig and the log's path.
func argvRig(t *testing.T) (*rig, string) {
	t.Helper()
	r := newRig(t, func(o *rigOptions) { o.noTmux = true; o.noBind = true })
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	argvLog := filepath.Join(r.state, "tmux-argv.log")
	wrapper := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + argvLog + "'\nexec '" + realTmux + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(r.bin, "tmux"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	r.writeEnv(map[string]string{"ATC_Q6_SERVICE_TOKEN": envArgvSecret})
	return r, argvLog
}

// assertOffCommandLines fails when the secret is on a recorded tmux client's command line, or on the command line
// of a pane's process, which the tmux server starts with the arguments the client gave it.
func assertOffCommandLines(t *testing.T, r *rig, argvLog string) {
	t.Helper()
	raw, err := os.ReadFile(argvLog)
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		t.Fatal("no tmux client was recorded: the test proves nothing")
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, envArgvSecret) {
			t.Errorf("a tmux client ran with the env file's secret on its command line:\n%s", line)
		}
	}
	for _, line := range strings.Split(r.tmuxOut("list-panes", "-a", "-F", "#{pane_start_command}"), "\n") {
		if strings.Contains(line, envArgvSecret) {
			t.Errorf("a pane started with the env file's secret on its command line:\n%s", line)
		}
	}
}

// q6: a secret of ~/.config/atcd/env (mode 0600, because it holds secrets) must not be put on a process's command
// line, where any local user reads it in ps or /proc/<pid>/cmdline. The tmux binary atcd runs is a wrapper that
// records the argv it was started with, then runs the real tmux.
func TestQ6EnvFileSecretsStayOffTheCommandLine(t *testing.T) {
	r, argvLog := argvRig(t)
	if err := r.handler.Bind(r.ctx, r.host); err != nil {
		t.Fatal(err)
	}

	rp := r.newRepo("demo")
	item := r.launchItem(rp)
	r.applyLaunch(item)
	decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	if rec := r.record(); rec.Env["ATC_Q6_SERVICE_TOKEN"] != envArgvSecret {
		t.Fatalf("the session did not get the variable: the test proves nothing")
	}
	assertOffCommandLines(t, r, argvLog)
	assertNoPaneEnvFiles(t, r)
}

// A machine terminal gets the env file's variables, and none of them reaches a command line either.
func TestMachineTerminalEnvFileSecretsStayOffTheCommandLine(t *testing.T) {
	r, argvLog := argvRig(t)
	r, _ = bindShellRig(t, r, `echo "token-$ATC_Q6_SERVICE_TOKEN-$SSH_AUTH_SOCK-end"`)
	item := shellItem()
	r.apply(protocol.DesiredState{Terminals: []protocol.TerminalItem{item}})
	opened := decode[protocol.TerminalOpened](t, r.waitEvent(protocol.EventTerminalOpened, 1))
	name, _, _ := strings.Cut(opened.TmuxTarget, ":")
	waitFor(t, "the login shell's line", func() bool { return r.screenHas(name, "token-"+envArgvSecret+"--end") })
	assertOffCommandLines(t, r, argvLog)
	assertNoPaneEnvFiles(t, r)
}

// assertNoPaneEnvFiles fails when a pane's private environment file is left after its process read it.
func assertNoPaneEnvFiles(t *testing.T, r *rig) {
	t.Helper()
	dir := filepath.Join(r.state, "pane-env")
	waitFor(t, "the pane's environment file to be removed", func() bool {
		entries, err := os.ReadDir(dir)
		return err == nil && len(entries) == 0
	})
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("the pane environment directory is missing or not private: %v", err)
	}
}
