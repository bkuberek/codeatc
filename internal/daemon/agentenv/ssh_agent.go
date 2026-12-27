package agentenv

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const PassSSHAgent = "ATCD_PASS_SSH_AGENT"

// SSHAuthSock resolves an agent only when the daemon's own environment opts in.
// macOS refreshes launchd's socket at each use; errors leave forwarding disabled.
func SSHAuthSock(ctx context.Context, own map[string]string, goos string, run func(context.Context, string, ...string) ([]byte, error)) string {
	if own[PassSSHAgent] != "1" {
		return ""
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "darwin" {
		return own["SSH_AUTH_SOCK"]
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).Output()
		}
	}
	out, err := run(ctx, "launchctl", "getenv", "SSH_AUTH_SOCK")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
