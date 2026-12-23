package terminal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/toolpath"
)

// helperLimit bounds a helper process (ps, lsof, launchctl).
const helperLimit = 10 * time.Second

// RunFunc starts a helper process and returns its standard output. A process that ends with a status returns its
// output and an *exec.ExitError, as exec does.
type RunFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

func execRun(parent context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, helperLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, toolpath.Resolve(name), args...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		if parent.Err() != nil {
			return nil, parent.Err()
		}
		return nil, fmt.Errorf("%s did not answer within %s", name, helperLimit)
	}
	return stdout.Bytes(), err
}

// exitStatus says whether err is a process that ran and ended with a status, which for lsof and ps means
// "nothing matched" and not a failure to run.
func exitStatus(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit)
}

// stderrLimit is how much of a command's standard error a failure reports (terminal.md, "Worktrees").
const stderrLimit = 2 << 10

// scrub keeps a Git or tmux message from carrying a credential: the user and password of a URL are dropped, and
// the text is cut to stderrLimit bytes at a character boundary.
func scrub(text string) string {
	text = strings.TrimSpace(text)
	var out strings.Builder
	for len(text) > 0 {
		at := strings.Index(text, "://")
		if at < 0 {
			out.WriteString(text)
			break
		}
		out.WriteString(text[:at+3])
		text = text[at+3:]
		end := strings.IndexAny(text, " \t\r\n/")
		if end < 0 {
			end = len(text)
		}
		host := text[:end]
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
		out.WriteString(host)
		text = text[end:]
	}
	return truncate(out.String(), stderrLimit)
}

// truncate cuts text to at most limit bytes without splitting a character.
func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !isRuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// tailBytes keeps the last limit bytes of text, starting at a line or a character boundary.
func tailBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := len(text) - limit
	for cut < len(text) && !isRuneStart(text[cut]) {
		cut++
	}
	if nl := strings.IndexByte(text[cut:], '\n'); nl >= 0 && nl < 256 {
		cut += nl + 1
	}
	return text[cut:]
}
