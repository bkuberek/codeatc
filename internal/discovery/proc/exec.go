package proc

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"time"

	"github.com/bkuberek/codeatc/internal/toolpath"
)

// ChildTimeout bounds every child process discovery runs (session-discovery.md, "Resource limits"). `ps` and
// `lsof` take seconds on a loaded laptop with many sessions, so the limit is generous; a read that still
// overruns it is skipped for a cycle and tried again later.
const ChildTimeout = 10 * time.Second

// Runner runs one child process and returns its standard output. A child that exits with a status
// other than 0 returns its output and an *exec.ExitError, because lsof exits 1 when it finds nothing.
type Runner func(ctx context.Context, env []string, name string, args ...string) ([]byte, error)

// ExecRunner runs a program with the time limit of ChildTimeout and the given environment added to this
// process's own.
func ExecRunner(parent context.Context, env []string, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, ChildTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, toolpath.Resolve(name), args...)
	cmd.Env = append(cmd.Environ(), env...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		if parent.Err() != nil {
			return nil, parent.Err()
		}
		return nil, fmt.Errorf("%s did not answer within %s", name, ChildTimeout)
	}
	return stdout.Bytes(), err
}
