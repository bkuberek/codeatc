package setuptest

import (
	"context"
	"os/exec"
	"time"
)

// killTmux ends the tmux server of a socket of the sandbox, if one runs.
func killTmux(socket string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "tmux", "-S", socket, "kill-server").Run()
}
