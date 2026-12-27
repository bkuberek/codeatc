package terminal

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestLaunchAndMachineTerminalSSHAgentOptIn(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "env")
	if err := os.WriteFile(file, []byte("SSH_AUTH_SOCK=/tmp/beta.sock\nATCD_PASS_SSH_AGENT=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		h := &Handler{cfg: Config{Home: home, EnvFile: file, Run: func(context.Context, string, ...string) ([]byte, error) { return []byte("/tmp/alpha.sock"), nil }, Environ: func() []string {
			env := []string{"SSH_AUTH_SOCK=/tmp/alpha.sock", "GPG_AGENT_INFO=/tmp/alpha-gpg.sock"}
			if enabled {
				env = append(env, "ATCD_PASS_SSH_AGENT=1")
			}
			return env
		}}}
		vars, err := h.launchEnvironment(t.Context(), protocol.LaunchItem{}, "alpha")
		if err != nil {
			t.Fatal(err)
		}
		if (vars.values["SSH_AUTH_SOCK"] != "") != enabled {
			t.Fatal("launch SSH opt-in violated")
		}
		if vars.values["GPG_AGENT_INFO"] != "" {
			t.Fatal("other agent inherited")
		}
		machine := h.baseEnvironment(t.Context(), true)
		pairs, err := h.readEnvFile()
		if err != nil {
			t.Fatal(err)
		}
		for _, pair := range pairs {
			machine.set(pair[0], pair[1])
		}
		if (machine.values["SSH_AUTH_SOCK"] != "") != enabled {
			t.Fatal("machine terminal SSH opt-in violated")
		}
		if h.baseEnvironment(t.Context(), false).values["SSH_AUTH_SOCK"] != "" {
			t.Fatal("tmux client inherited agent")
		}
	}
}

func TestPaneCommandClearsInheritedSSHAgent(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		vars := newVariables()
		if enabled {
			vars.set("SSH_AUTH_SOCK", "/tmp/beta.sock")
		}
		command := paneCommand(vars, "/bin/sh", []string{"-c", `test "${SSH_AUTH_SOCK-}" = "$1"`, "sh", ""})
		if enabled {
			command[len(command)-1] = "/tmp/beta.sock"
		}
		cmd := exec.CommandContext(t.Context(), command[0], command[1:]...)
		cmd.Env = []string{"HOME=" + t.TempDir(), "SSH_AUTH_SOCK=/tmp/alpha.sock"}
		if err := cmd.Run(); err != nil {
			t.Fatal("pane inherited an unapproved SSH agent or lost its opted-in agent")
		}
	}
}
